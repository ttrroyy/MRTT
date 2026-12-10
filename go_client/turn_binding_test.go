package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBindingSharesStartupLeaseButFreshRequestReportsVKStage(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) > 1 {
			w.Header().Set("MRTT-VK-Stage", "token-ip")
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"username": "u", "password": "p", "urls": []string{"turn:relay.example:3478?transport=udp"},
			"expires_at": time.Now().Add(time.Minute).Unix(),
		})
	}))
	defer server.Close()
	binding := &turnBinding{provider: "vk", endpoint: server.URL, client: server.Client(), requestSlot: make(chan struct{}, 1)}
	for range 2 {
		_, _, urls, err := binding.credentials(context.Background())
		if err != nil || len(urls) != 1 || urls[0] != "turn:relay.example:3478?transport=udp" {
			t.Fatalf("unexpected lease: %v, %v", urls, err)
		}
	}
	if calls.Load() != 1 {
		t.Fatal("startup groups made duplicate binding requests")
	}
	for range 2 {
		_, _, _, err := binding.requestCredentials(context.Background(), true)
		if err == nil || !strings.Contains(err.Error(), "другому IP") {
			t.Fatalf("expected the VK failure stage from a fresh request, got %v", err)
		}
	}
	if calls.Load() != 2 {
		t.Fatal("groups repeated a recently failed binding refresh")
	}
}

func TestBindingKeepsVKCallLeasesApartAndReusesLegacyLease(t *testing.T) {
	testBindingCallLeases(t, "vk", "vk_call_slots")
}

func TestBindingKeepsMAXGroupLeasesApartAndReusesLegacyLease(t *testing.T) {
	testBindingCallLeases(t, "max", "max_lease_slots")
}

func testBindingCallLeases(t *testing.T, provider, capability string) {
	t.Helper()
	for _, supported := range []bool{false, true} {
		var requests atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			var request bindingWorkerRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			reply := map[string]any{
				"username": "first-call", "password": "test", "urls": []string{"turn:relay.example.test:3478"},
				"expires_at": time.Now().Add(time.Minute).Unix(),
			}
			if supported {
				reply[capability] = maxVKCallSlots
				if request.CallSlot == 1 {
					reply["username"] = "second-call"
				}
			}
			json.NewEncoder(w).Encode(reply)
		}))
		binding := &turnBinding{provider: provider, endpoint: server.URL, client: server.Client()}
		wantUser, wantRequests := "first-call", int32(1)
		if supported {
			wantUser, wantRequests = "second-call", 2
		}
		for _, slot := range []int{0, 1, 1} {
			user, _, _, err := binding.requestCallCredentials(context.Background(), false, slot)
			expected := "first-call"
			if slot == 1 {
				expected = wantUser
			}
			if err != nil || user != expected {
				t.Fatalf("slot %d returned %q, want %q (%v)", slot, user, expected, err)
			}
		}
		server.Close()
		if requests.Load() != wantRequests {
			t.Fatalf("supported=%t requests=%d, want %d", supported, requests.Load(), wantRequests)
		}
	}
}

func TestMDTTProfileRequiresTunnelBinary(t *testing.T) {
	t.Setenv("MRTT_BINDING_DNS_DOMAIN", "mdtt.example.com")
	t.Setenv("MRTT_BINDING_DNS_KEY", "0123456789abcdef0123456789abcdef")
	t.Setenv("MRTT_DNS_TUNNEL_BIN", "")
	if cfg, err := loadDNSTunnel(nil); cfg != nil || err == nil {
		t.Fatalf("loadDNSTunnel = %v, %v; want a configuration error", cfg, err)
	}
}

func TestBindingCoalescesBusyRepliesAndResumes(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"username": "u", "password": "p", "urls": []string{"turn:relay.example:3478"},
			"expires_at": time.Now().Add(time.Minute).Unix(),
		})
	}))
	defer server.Close()
	b := &turnBinding{provider: "max", endpoint: server.URL, client: server.Client(), requestSlot: make(chan struct{}, 1)}
	for range 10 {
		if _, _, _, err := b.credentials(context.Background()); !errors.Is(err, errBindingBusy) {
			t.Fatalf("expected temporary admission error: %v", err)
		}
	}
	if calls.Load() != 1 {
		t.Fatal("groups retried independently during a shared cooldown")
	}
	b.leases[0].busyUntil = time.Time{}
	if user, _, _, err := b.credentials(context.Background()); err != nil || user != "u" || calls.Load() != 2 {
		t.Fatalf("group did not resume after cooldown: %v", err)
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
