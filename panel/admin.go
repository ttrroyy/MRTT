// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Client of mrtt-server's own HTTPS API, the one the app uses.

type adminPassword struct {
	Password          string   `json:"password"`
	Label             string   `json:"label"`
	MaxDevices        int      `json:"max_devices"`
	DeviceIDs         []string `json:"device_ids"`
	ExpiresAt         int64    `json:"expires_at"`
	Deactivated       bool     `json:"is_deactivated"`
	DownBytes         int64    `json:"down_bytes"`
	UpBytes           int64    `json:"up_bytes"`
	ActiveDevices     int      `json:"active_devices"`
	SubscriptionSlots []string `json:"subscription_slots"`
	DiagKey           string   `json:"diag_key"`
	Source            string   `json:"source"` // subscription members only
}

// configID addresses a config in URLs, where its password must not appear.
func configID(password string) string { return digestHex(password)[:16] }

var errAdminCredentials = errors.New("admin credentials rejected")

func pinnedClient(pin string) (*http.Client, error) {
	expected, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(pin, "sha256/"))
	if err != nil || len(expected) != 32 {
		return nil, errAdminCredentials
	}
	return &http.Client{
		Timeout:       20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext:       (&net.Dialer{Timeout: 8 * time.Second}).DialContext,
			// The certificate is self-signed: it is checked against the saved fingerprint.
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true,
				VerifyConnection: func(state tls.ConnectionState) error {
					if len(state.PeerCertificates) == 0 {
						return errAdminCredentials
					}
					actual := sha256.Sum256(state.PeerCertificates[0].Raw)
					if subtle.ConstantTimeCompare(actual[:], expected) != 1 {
						return errAdminCredentials
					}
					return nil
				}},
		},
	}, nil
}

// admin calls the server's API. After a reinstall from another device the token
// or the certificate may differ from the saved ones: they are read from the VPS
// again, once.
func (p *panel) admin(ctx context.Context, server managedServer, method, path string, body, result any) error {
	if !server.installed() {
		return failure(409, "not_installed", "MRTT на этом сервере ещё не установлен")
	}
	err := p.adminOnce(ctx, server, method, path, body, result)
	if !errors.Is(err, errAdminCredentials) {
		return err
	}
	updated, refreshErr := p.connect(ctx, server.ID)
	if refreshErr != nil {
		return refreshErr
	}
	err = p.adminOnce(ctx, updated, method, path, body, result)
	if errors.Is(err, errAdminCredentials) {
		return failure(502, "server_auth", "Сервер не принял ключ API. Переустановите MRTT на нём")
	}
	return err
}

func (p *panel) adminOnce(ctx context.Context, server managedServer, method, path string, body, result any) error {
	client, err := pinnedClient(server.CertPin)
	if err != nil {
		return err
	}
	host := hostOf(server.Host)
	if server.Local {
		host = "127.0.0.1"
	}
	var payload io.Reader
	contentType := "application/json"
	switch value := body.(type) {
	case nil:
	case url.Values:
		payload, contentType = strings.NewReader(value.Encode()), "application/x-www-form-urlencoded"
	default:
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, "https://"+net.JoinHostPort(host, strconv.Itoa(server.APIPort))+path, payload)
	if err != nil {
		return failure(400, "bad_host", "Некорректный адрес сервера")
	}
	request.Header.Set("Authorization", "Bearer "+server.AdminToken)
	if payload != nil {
		request.Header.Set("Content-Type", contentType)
	}
	response, err := client.Do(request)
	if err != nil {
		if errors.Is(err, errAdminCredentials) {
			return errAdminCredentials
		}
		return failure(502, "server_unreachable", "API сервера не отвечает. Проверьте, что MRTT запущен и TCP-порт "+
			strconv.Itoa(server.APIPort)+" открыт")
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 16<<20))
	if err != nil {
		return failure(502, "server_unreachable", "Ответ API сервера оборвался")
	}
	if response.StatusCode == http.StatusUnauthorized {
		return errAdminCredentials
	}
	if response.StatusCode != http.StatusOK {
		var reply struct {
			Error string `json:"error"`
		}
		json.Unmarshal(data, &reply)
		if reply.Error == "" {
			if response.StatusCode == http.StatusNotFound {
				return failure(409, "server_outdated", "Обновите MRTT на сервере: эта функция появилась в новой версии")
			}
			reply.Error = "HTTP " + strconv.Itoa(response.StatusCode)
		}
		status := response.StatusCode
		if status >= 500 {
			status = http.StatusBadGateway
		}
		return failure(status, "server_error", reply.Error)
	}
	if result == nil {
		return nil
	}
	if json.Unmarshal(data, result) != nil {
		return failure(502, "server_error", "Сервер вернул некорректный ответ")
	}
	return nil
}

func (p *panel) passwords(ctx context.Context, server managedServer) ([]adminPassword, error) {
	var reply struct {
		Passwords []adminPassword `json:"passwords"`
	}
	err := p.admin(ctx, server, http.MethodGet, "/admin/passwords", nil, &reply)
	return reply.Passwords, err
}

func (p *panel) password(ctx context.Context, server managedServer, id string) (adminPassword, error) {
	entries, err := p.passwords(ctx, server)
	if err != nil {
		return adminPassword{}, err
	}
	for _, entry := range entries {
		if configID(entry.Password) == id {
			return entry, nil
		}
	}
	return adminPassword{}, failure(404, "config_not_found", "Конфиг не найден")
}

func (p *panel) createPassword(ctx context.Context, server managedServer, label string, days, maxDevices int) (adminPassword, error) {
	var entry adminPassword
	form := url.Values{"vk_hash": {""}, "days": {strconv.Itoa(days)}, "max_devices": {strconv.Itoa(maxDevices)}}
	if label != "" {
		form.Set("label", label)
	}
	err := p.admin(ctx, server, http.MethodPost, "/admin/passwords", form, &entry)
	return entry, err
}

func (p *panel) deletePassword(ctx context.Context, server managedServer, password string) error {
	return p.admin(ctx, server, http.MethodPost, "/admin/passwords/delete", url.Values{"password": {password}}, nil)
}
