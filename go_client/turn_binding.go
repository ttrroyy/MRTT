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
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type turnBinding struct {
	provider string
	endpoint string
	grant    string
	peer     string
	client   *http.Client
	// dns, when the config has a DNS tunnel, carries every binding request:
	// on whitelisted networks the VPS is never reachable over HTTPS directly.
	dns *dnsTunnel

	reqSlot chan struct{}

	cacheMu    sync.RWMutex
	cachedUser string
	cachedPass string
	cachedURLs []string
	cachedExp  time.Time
}

var activeTurnBinding *turnBinding

func loadTurnBinding(peer string, networkDNS []string) (*turnBinding, error) {
	provider := os.Getenv("MRTT_BINDING_PROVIDER")
	endpoint := os.Getenv("MRTT_BINDING_URL")
	grant := os.Getenv("MRTT_BINDING_GRANT")
	os.Unsetenv("MRTT_BINDING_GRANT")
	if provider == "" && endpoint == "" && grant == "" {
		return nil, nil
	}
	parsed, err := url.Parse(endpoint)
	secret, decodeErr := base64.RawURLEncoding.Strict().DecodeString(grant)
	if (provider != "vk" && provider != "max") || err != nil ||
		parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil ||
		parsed.Path != "/api/turn-binding" || parsed.RawQuery != "" || parsed.Fragment != "" ||
		decodeErr != nil || len(secret) != 32 || peer == "" {
		return nil, errors.New("неверная конфигурация серверной привязки TURN")
	}
	client := &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if pin := os.Getenv("MRTT_BINDING_PIN"); pin != "" {
		digest, err := base64.StdEncoding.Strict().DecodeString(strings.TrimPrefix(pin, "sha256/"))
		if !strings.HasPrefix(pin, "sha256/") || err != nil || len(digest) != sha256.Size {
			return nil, errors.New("неверный отпечаток сервера привязки")
		}
		// App-managed deployments pin the certificate DER; key pins are also supported.
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.TLSClientConfig = &tls.Config{
			MinVersion: tls.VersionTLS12, InsecureSkipVerify: true,
			VerifyConnection: func(state tls.ConnectionState) error {
				if len(state.PeerCertificates) == 0 {
					return errors.New("сервер не предъявил сертификат")
				}
				cert := state.PeerCertificates[0]
				now := time.Now()
				key := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
				certificate := sha256.Sum256(cert.Raw)
				matches := subtle.ConstantTimeCompare(digest, certificate[:]) | subtle.ConstantTimeCompare(digest, key[:])
				if now.Before(cert.NotBefore) || now.After(cert.NotAfter) || matches != 1 {
					return errors.New("сертификат сервера привязки не совпадает с профилем")
				}
				return nil
			},
		}
		client.Transport = transport
	}
	dns, err := loadDNSTunnel(networkDNS)
	if err != nil {
		return nil, err
	}
	if dns != nil {
		if os.Getenv("MRTT_BINDING_PIN") == "" {
			// Without the pinned certificate nothing proves the DNS path ends at our server.
			return nil, errors.New("для MDTT в профиле нет отпечатка сертификата сервера")
		}
		client.Timeout = 90 * time.Second // the first request also waits for the DNS session
	}
	return &turnBinding{
		provider: provider,
		endpoint: endpoint,
		grant:    grant,
		peer:     peer,
		client:   client,
		dns:      dns,
		reqSlot:  make(chan struct{}, 1),
	}, nil
}

func (b *turnBinding) invalidate() {
	if b == nil {
		return
	}
	b.cacheMu.Lock()
	b.cachedUser = ""
	b.cachedPass = ""
	b.cachedURLs = nil
	b.cachedExp = time.Time{}
	b.cacheMu.Unlock()
}

func (b *turnBinding) cachedCredentials() (string, string, []string, bool) {
	b.cacheMu.RLock()
	defer b.cacheMu.RUnlock()
	if b.cachedUser != "" && len(b.cachedURLs) > 0 && time.Now().Before(b.cachedExp) {
		return b.cachedUser, b.cachedPass, cloneStringSlice(b.cachedURLs), true
	}
	return "", "", nil, false
}

// warmUp raises the DNS tunnel ahead of time, so its setup is not counted as
// latency by whatever measures the first request.
func (b *turnBinding) warmUp(ctx context.Context) error {
	if b == nil || b.dns == nil {
		return nil
	}
	_, err := b.dns.start(ctx)
	return err
}

func (b *turnBinding) credentials(ctx context.Context) (string, string, []string, error) {
	if u, p, urls, ok := b.cachedCredentials(); ok {
		return u, p, urls, nil
	}
	if b.reqSlot != nil {
		select {
		case b.reqSlot <- struct{}{}:
			defer func() { <-b.reqSlot }()
		case <-ctx.Done():
			return "", "", nil, ctx.Err()
		}
	}
	if u, p, urls, ok := b.cachedCredentials(); ok {
		return u, p, urls, nil
	}
	endpoint := b.endpoint
	if b.dns != nil {
		viaDNS, err := b.dns.start(ctx)
		if err != nil {
			return "", "", nil, err
		}
		endpoint = viaDNS
	}
	payload, _ := json.Marshal(map[string]string{"provider": b.provider, "peer": b.peer})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return "", "", nil, errors.New("неверный адрес сервера привязки TURN")
	}
	req.Header.Set("Authorization", "Bearer "+b.grant)
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.client.Do(req)
	if err != nil {
		if b.dns != nil {
			return "", "", nil, errors.New("сервер не выдал TURN через MDTT или не прошёл проверку TLS")
		}
		return "", "", nil, errors.New("сервер привязки TURN недоступен или не прошёл проверку TLS")
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return "", "", nil, errors.New("на сервере к этому конфигу не привязан аккаунт " + strings.ToUpper(b.provider) +
			": выберите его в настройках конфига на экране сервера")
	case http.StatusConflict:
		if b.provider == "max" {
			return "", "", nil, errors.New("MAX отклонил сессию привязки: владелец сервера должен заново привязать аккаунт")
		}
		return "", "", nil, errors.New("сессия серверной привязки недоступна")
	case http.StatusBadGateway:
		if b.provider == "max" {
			switch resp.Header.Get("MRTT-MAX-Stage") {
			case "socket":
				return "", "", nil, errors.New("MAX: выход с VPS к WebSocket MAX недоступен")
			case "init":
				return "", "", nil, errors.New("MAX: не ответил на инициализацию сессии (INIT)")
			case "login":
				return "", "", nil, errors.New("MAX: не удалось восстановить сессию (LOGIN)")
			case "call-token":
				return "", "", nil, errors.New("MAX: не выдал токен звонка (158)")
			case "calls-login":
				return "", "", nil, errors.New("MAX: токен звонка получен, но вход в Calls не удался")
			case "authorization":
				return "", "", nil, errors.New("MAX: сервер не смог авторизовать сессию звонков")
			case "call":
				return "", "", nil, errors.New("MAX: сервер не смог создать звонок в привязанной группе")
			case "call-missing":
				return "", "", nil, errors.New("MAX: звонок недоступен, сервер не смог восстановить его")
			case "turn":
				return "", "", nil, errors.New("MAX: сервер не получил пригодные параметры TURN")
			}
		}
		return "", "", nil, errors.New("сервер привязки сейчас не выдаёт TURN-доступ")
	default:
		return "", "", nil, errors.New("сервер привязки сейчас не выдаёт TURN-доступ")
	}
	var result struct {
		Username  string   `json:"username"`
		Password  string   `json:"password"`
		URLs      []string `json:"urls"`
		ExpiresAt int64    `json:"expires_at"`
		Workers   int64    `json:"workers"`
		DNSDomain string   `json:"dns_domain"`
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<10+1))
	if err != nil || len(raw) > 16<<10 || json.Unmarshal(raw, &result) != nil {
		return "", "", nil, errors.New("неверный ответ сервера привязки TURN")
	}
	now := time.Now().Unix()
	urls := turnURLsToAddresses(result.URLs)
	if len(result.Username) == 0 || len(result.Username) > 512 || len(result.Password) == 0 ||
		len(result.Password) > 512 || len(urls) == 0 || len(urls) > 8 ||
		result.ExpiresAt <= now+10 || result.ExpiresAt > now+600 {
		return "", "", nil, errors.New("сервер выдал неполный или просроченный TURN-доступ")
	}
	if result.Workers > 0 {
		bindingWorkerLimit.Store(result.Workers)
	}
	if b.dns != nil {
		b.dns.follow(result.DNSDomain)
	}
	b.cacheMu.Lock()
	b.cachedUser = result.Username
	b.cachedPass = result.Password
	b.cachedURLs = cloneStringSlice(urls)
	b.cachedExp = time.Unix(result.ExpiresAt, 0).Add(-10 * time.Second)
	b.cacheMu.Unlock()
	return result.Username, result.Password, urls, nil
}

// bindingWorkerLimit is the server's ceiling for this config's account; workers
// above it are not started (the server would refuse their sessions anyway).
var bindingWorkerLimit atomic.Int64

// withinWorkerLimit keeps the worker IDs (numbered from 1) the server allows.
func withinWorkerLimit(ids []int) []int {
	limit := int(bindingWorkerLimit.Load())
	if limit <= 0 {
		return ids
	}
	kept := make([]int, 0, len(ids))
	for _, id := range ids {
		if id <= limit {
			kept = append(kept, id)
		}
	}
	return kept
}
