package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type subscriptionAdmission struct {
	// Endpoint is empty on the VPS that manages the device list.
	Endpoint string `json:"endpoint,omitempty"`
	Pin      string `json:"pin,omitempty"`
	Token    string `json:"token"`
}

func (a *subscriptionAdmission) valid() bool {
	if a == nil {
		return true
	}
	token, err := hex.DecodeString(a.Token)
	if err != nil || len(token) != 32 {
		return false
	}
	if a.Endpoint == "" {
		return a.Pin == ""
	}
	host, port, err := net.SplitHostPort(a.Endpoint)
	number, portErr := strconv.Atoi(port)
	pin, pinErr := base64.StdEncoding.DecodeString(strings.TrimPrefix(a.Pin, "sha256/"))
	return err == nil && host != "" && portErr == nil && number > 0 && number <= 65535 &&
		pinErr == nil && len(pin) == 32 && strings.HasPrefix(a.Pin, "sha256/")
}

func admitSubscriptionDevice(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var request struct {
		ID     string `json:"id"`
		Device string `json:"device"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 512)).Decode(&request) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	digest, decodeErr := hex.DecodeString(request.Device)
	if decodeErr != nil || len(digest) != 32 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	dbMutex.Lock()
	defer dbMutex.Unlock()
	sub, found := db.Subscriptions[request.ID]
	if !found || sub.Admission == nil || sub.Admission.Endpoint != "" ||
		subtle.ConstantTimeCompare([]byte(token), []byte(sub.Admission.Token)) != 1 {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if !sub.Enabled || sub.ExpiresAt != nil && *sub.ExpiresAt > 0 && *sub.ExpiresAt <= time.Now().Unix() {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	devices := subscriptionDevices(db, sub.ID)
	if _, exists := devices[request.Device]; exists {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if sub.MaxDevices > 0 && len(devices) >= sub.MaxDevices {
		w.WriteHeader(http.StatusConflict)
		return
	}
	next := *db
	next.Subscriptions = maps.Clone(db.Subscriptions)
	sub.Admitted = append(append([]string(nil), sub.Admitted...), request.Device)
	next.Subscriptions[sub.ID] = sub
	if !saveManageChangeLocked(w, &next) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func remoteSubscriptionAdmission(ctx context.Context, password, wireDevice string) string {
	dbMutex.Lock()
	entry := db.Passwords[password]
	if entry == nil || entry.SubscriptionID == "" || accessExpiredLocked(entry) || accessDisabledLocked(entry) {
		dbMutex.Unlock()
		return ""
	}
	sub := db.Subscriptions[entry.SubscriptionID]
	key := rawDeviceKeyLocked(wireDevice, password, false, entry)
	if sub.Admission == nil || sub.Admission.Endpoint == "" || passwordEntryHasDevice(entry, key) ||
		!accessAllowsDeviceLocked(password, entry, key, wireDevice) {
		dbMutex.Unlock()
		return ""
	}
	dbMutex.Unlock()

	request, _ := json.Marshal(map[string]string{"id": sub.ID, "device": subscriptionDeviceID(sub.ID, wireDevice)})
	address := url.URL{Scheme: "https", Host: sub.Admission.Endpoint, Path: "/admin/subscriptions/admit"}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address.String(), bytes.NewReader(request))
	if err != nil {
		return "NOCONF"
	}
	req.Header.Set("Authorization", "Bearer "+sub.Admission.Token)
	req.Header.Set("Content-Type", "application/json")
	expected, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(sub.Admission.Pin, "sha256/"))
	transport := &http.Transport{
		DisableKeepAlives: true,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
			// MRTT uses a self-signed certificate approved by the administrator.
			InsecureSkipVerify: true,
			VerifyConnection: func(state tls.ConnectionState) error {
				if len(state.PeerCertificates) == 0 {
					return errors.New("missing subscription certificate")
				}
				hash := sha256.Sum256(state.PeerCertificates[0].Raw)
				if subtle.ConstantTimeCompare(expected, hash[:]) != 1 {
					return errors.New("subscription certificate pin mismatch")
				}
				return nil
			},
		},
	}
	client := &http.Client{Timeout: 4 * time.Second, Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return "NOCONF"
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 512))
	switch res.StatusCode {
	case http.StatusNoContent:
		return ""
	case http.StatusConflict:
		return "DENIED:device_limit"
	case http.StatusForbidden:
		return "DENIED:deactivated"
	default:
		return "NOCONF"
	}
}
