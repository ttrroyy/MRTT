// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"regexp"
	"time"
)

const warpRegistrationURL = "https://api.devices.cloudflare.com/v0a4471/reg"

var warpDeviceID = regexp.MustCompile(`^[a-zA-Z0-9-]{1,128}$`)
var warpClient = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}}

type warpRegistration struct {
	ID    string `json:"id"`
	Token string `json:"token"`
}

func warpRequest(method string, device warpRegistration, input any, output any) error {
	address := warpRegistrationURL
	if device.ID != "" {
		if !warpDeviceID.MatchString(device.ID) || device.Token == "" {
			return errors.New("invalid WARP registration")
		}
		address += "/" + device.ID
	}
	var body []byte
	if input != nil {
		var err error
		body, err = json.Marshal(input)
		if err != nil {
			return err
		}
	}
	request, err := http.NewRequest(method, address, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", "WARP for Android")
	request.Header.Set("CF-Client-Version", "a-6.35-4471")
	if device.Token != "" {
		request.Header.Set("Authorization", "Bearer "+device.Token)
	}
	response, err := warpClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if method == http.MethodDelete && response.StatusCode == http.StatusNotFound {
		return nil
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("Cloudflare WARP: HTTP %d", response.StatusCode)
	}
	if output == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(output)
}

func registerWarpMasque() (map[string]any, error) {
	initialKey, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	publicKey, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, err
	}
	privateKey, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	encoding := base64.StdEncoding
	registration := warpRegistration{}
	err = warpRequest(http.MethodPost, warpRegistration{}, map[string]string{
		"key": encoding.EncodeToString(initialKey.PublicKey().Bytes()), "key_type": "curve25519", "tunnel_type": "wireguard",
		"install_id": "", "fcm_token": "", "model": "PC", "locale": "en_US", "os_version": "10",
		"tos": time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
	}, &registration)
	if err != nil {
		return nil, err
	}
	if !warpDeviceID.MatchString(registration.ID) || registration.Token == "" {
		return nil, errors.New("Cloudflare не вернул данные регистрации WARP")
	}
	keep := false
	defer func() {
		if !keep {
			_ = warpRequest(http.MethodDelete, registration, nil, nil)
		}
	}()
	var result struct {
		Config struct {
			Peers []struct {
				PublicKey string `json:"public_key"`
			} `json:"peers"`
			Interface struct {
				Addresses struct {
					V4 string `json:"v4"`
					V6 string `json:"v6"`
				} `json:"addresses"`
			} `json:"interface"`
		} `json:"config"`
	}
	err = warpRequest(http.MethodPatch, registration, map[string]string{
		"key": encoding.EncodeToString(publicKey), "key_type": "secp256r1", "tunnel_type": "masque", "name": "MRTT",
	}, &result)
	if err != nil {
		return nil, err
	}
	addresses := make([]string, 0, 2)
	for _, value := range []string{result.Config.Interface.Addresses.V4, result.Config.Interface.Addresses.V6} {
		if address, err := netip.ParseAddr(value); err == nil && address.Zone() == "" {
			addresses = append(addresses, netip.PrefixFrom(address, address.BitLen()).String())
		}
	}
	if len(addresses) == 0 || len(result.Config.Peers) == 0 || result.Config.Peers[0].PublicKey == "" {
		return nil, errors.New("Cloudflare не вернул адреса и ключ WARP MASQUE")
	}
	keep = true
	return map[string]any{
		"registration": registration,
		"outbound": map[string]any{
			"protocol": "masque", "settings": map[string]any{"address": "162.159.198.2", "port": 443},
			"streamSettings": map[string]any{
				"network": "masque", "security": "tls",
				"tlsSettings": map[string]any{"serverName": "consumer-masque.cloudflareclient.com", "alpn": []string{"h2"}},
				"masqueSettings": map[string]any{"warp": map[string]any{
					"privateKey": encoding.EncodeToString(privateKey), "publicKey": result.Config.Peers[0].PublicKey,
					"address": addresses,
				}},
			},
		},
	}, nil
}

func runWarpMasque(action string) error {
	switch action {
	case "register":
		result, err := registerWarpMasque()
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(result)
	case "delete":
		var device warpRegistration
		if err := json.NewDecoder(io.LimitReader(os.Stdin, 4096)).Decode(&device); err != nil {
			return err
		}
		if device.ID == "" || device.Token == "" {
			return errors.New("invalid WARP registration")
		}
		return warpRequest(http.MethodDelete, device, nil, nil)
	default:
		return errors.New("invalid WARP operation")
	}
}
