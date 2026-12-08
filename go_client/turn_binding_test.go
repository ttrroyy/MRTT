package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestMDTTProfileRequiresTunnelBinary(t *testing.T) {
	t.Setenv("MRTT_BINDING_DNS_DOMAIN", "mdtt.example.com")
	t.Setenv("MRTT_BINDING_DNS_KEY", "0123456789abcdef0123456789abcdef")
	t.Setenv("MRTT_DNS_TUNNEL_BIN", "")
	if cfg, err := loadDNSTunnel(nil); cfg != nil || err == nil {
		t.Fatalf("loadDNSTunnel = %v, %v; want a configuration error", cfg, err)
	}
}

func TestBindingUsesPinnedCertificate(t *testing.T) {
	grant := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/turn-binding" || r.Header.Get("Authorization") != "Bearer "+grant {
			t.Error("invalid binding request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"username": "u", "password": "p", "urls": []string{"turn:127.0.0.1:3478"}, "expires_at": time.Now().Add(time.Minute).Unix()})
	}))
	defer server.Close()
	for _, input := range [][]byte{server.Certificate().Raw, server.Certificate().RawSubjectPublicKeyInfo, []byte("wrong pin")} {
		correct := string(input) != "wrong pin"
		pin := sha256.Sum256(input)
		t.Setenv("MRTT_BINDING_PROVIDER", "max")
		t.Setenv("MRTT_BINDING_URL", server.URL+"/api/turn-binding")
		t.Setenv("MRTT_BINDING_GRANT", grant)
		t.Setenv("MRTT_BINDING_PIN", "sha256/"+base64.StdEncoding.EncodeToString(pin[:]))
		binding, err := loadTurnBinding("example.test:56000", nil)
		if err != nil {
			t.Fatal(err)
		}
		_, _, _, err = binding.credentials(context.Background())
		if correct != (err == nil) {
			t.Fatalf("unexpected result with matching=%v: %v", correct, err)
		}
	}
}
