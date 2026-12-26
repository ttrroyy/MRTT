package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestTurnBindingPassesOnlyAssignedAccountAndRevokes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "registry.json")
	socket := filepath.Join(dir, "adapter.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	accountCalls := make(chan map[string]string, 2)
	adapter := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]string
		if r.URL.Path != "/lease" || json.NewDecoder(r.Body).Decode(&request) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		accountCalls <- request
		if request["provider"] == "max" {
			// Extra fields from the adapter are never serialized back to the client.
			w.Write([]byte(`{"session":"private-account-token","username":"relay","password":"temporary","urls":["turn:example.test:3478"],"expires_at":` +
				strconv.FormatInt(now+120, 10) + `}`))
			return
		}
		json.NewEncoder(w).Encode(bindingLease{Username: "relay", Password: "temporary", URLs: []string{"turn:example.test:3478"}, ExpiresAt: now + 120})
	})}
	go adapter.Serve(listener)
	t.Cleanup(func() { adapter.Close(); listener.Close() })

	secret := bytes.Repeat([]byte{7}, 32)
	digest := sha256.Sum256(secret)
	grantID := hex.EncodeToString(digest[:])
	registry := bindingRegistry{
		Sockets: map[string]string{"max": socket, "vk": socket},
		Grants:  map[string]bindingGrant{grantID: {Provider: "max", Account: "assigned-account", Peer: "vpn.test:56000", ExpiresAt: now + 300}},
	}
	save := func() {
		t.Helper()
		body, err := json.Marshal(registry)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	save()
	handler := turnBindingHandler(path, nil)
	call := func(provider, peer string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"provider": provider, "peer": peer, "account": "other-account"})
		req := httptest.NewRequest(http.MethodPost, "/api/turn-binding", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+base64.RawURLEncoding.EncodeToString(secret))
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}
	for _, invalid := range [][2]string{{"vk", "vpn.test:56000"}, {"max", "another.test:56000"}} {
		if res := call(invalid[0], invalid[1]); res.Code != http.StatusForbidden {
			t.Fatalf("mismatched provider or peer: %d", res.Code)
		}
	}
	if res := call("max", "vpn.test:56000"); res.Code != http.StatusOK ||
		strings.Contains(res.Body.String(), "private-account-token") {
		t.Fatalf("unexpected lease response: %d", res.Code)
	}
	if request := <-accountCalls; request["account"] != "assigned-account" {
		t.Fatalf("unexpected account: %s", request["account"])
	}
	report := func(device string) *httptest.ResponseRecorder {
		payload, _ := json.Marshal(map[string]any{
			"provider": "max", "peer": "vpn.test:56000",
			"worker_device": device, "worker_demand": 100, "worker_budget_only": true,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/turn-binding", bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+base64.RawURLEncoding.EncodeToString(secret))
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}
	for _, step := range []struct {
		device string
		want   int
	}{{"a", 100}, {"b", 100}, {"a", 100}} {
		res := report(step.device)
		var budget bindingLease
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &budget) != nil || budget.FairWorkers != step.want ||
			budget.Username != "" || len(accountCalls) != 0 {
			t.Fatalf("expected a budget of %d without a TURN lease, code=%d budget=%d", step.want, res.Code, budget.FairWorkers)
		}
	}
	delete(registry.Grants, grantID)
	save()
	if res := call("max", "vpn.test:56000"); res.Code != http.StatusForbidden {
		t.Fatalf("revoked grant: %d", res.Code)
	}
	if res := report("a"); res.Code != http.StatusForbidden {
		t.Fatalf("revoked grant requested a worker budget: %d", res.Code)
	}
}

func TestWorkerBudgetSurvivesSaturatedLeaseQueue(t *testing.T) {
	dir := t.TempDir()
	path, socket := filepath.Join(dir, "registry.json"), filepath.Join(dir, "adapter.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	arrived, release := make(chan struct{}, 16), make(chan struct{})
	adapter := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		arrived <- struct{}{}
		<-release
		w.WriteHeader(http.StatusBadGateway)
	})}
	go adapter.Serve(listener)
	t.Cleanup(func() { close(release); _ = adapter.Close(); _ = listener.Close() })
	registry := bindingRegistry{Sockets: map[string]string{"max": socket}, Grants: make(map[string]bindingGrant)}
	secrets := make([]string, 4)
	for id := range secrets {
		secret := bytes.Repeat([]byte{byte(id + 1)}, sha256.Size)
		digest := sha256.Sum256(secret)
		secrets[id] = base64.RawURLEncoding.EncodeToString(secret)
		registry.Grants[hex.EncodeToString(digest[:])] = bindingGrant{
			Provider: "max", Account: "owner-" + strconv.Itoa(id), Peer: "vpn.test:56000",
			ExpiresAt: time.Now().Add(time.Minute).Unix(),
		}
	}
	if err := writeBindingRegistry(path, registry); err != nil {
		t.Fatal(err)
	}
	handle := turnBindingHandler(path, nil)
	call := func(secret, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/turn-binding", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+secret)
		reply := httptest.NewRecorder()
		handle.ServeHTTP(reply, req)
		return reply
	}
	for _, secret := range secrets {
		for range 4 {
			go call(secret, `{"provider":"max","peer":"vpn.test:56000"}`)
		}
	}
	deadline := time.After(5 * time.Second)
	for range 16 {
		select {
		case <-arrived:
		case <-deadline:
			t.Fatal("provider queue did not fill")
		}
	}
	if res := call(secrets[0], `{"provider":"max","peer":"vpn.test:56000"}`); res.Code != http.StatusTooManyRequests {
		t.Fatalf("account queue exceeded its configured limit: %d", res.Code)
	}
	// A place that frees up in time goes to the waiting request.
	waiting := make(chan int, 1)
	go func() { waiting <- call(secrets[0], `{"provider":"max","peer":"vpn.test:56000"}`).Code }()
	time.Sleep(200 * time.Millisecond)
	for range 16 {
		release <- struct{}{}
	}
	select {
	case <-arrived:
	case code := <-waiting:
		t.Fatalf("a waiting request was refused: %d", code)
	case <-time.After(5 * time.Second):
		t.Fatal("a waiting request never reached the provider")
	}
	if res := call(secrets[0], `{"provider":"max","peer":"vpn.test:56000","worker_device":"a","worker_demand":10,"worker_budget_only":true}`); res.Code != http.StatusOK {
		t.Fatalf("budget heartbeat blocked by provider queue: %d", res.Code)
	}
}

// One account of the config refuses, the other one is taken for a moment: the
// request waits for it instead of passing the refusal on.
func TestLeaseWaitsForBusyAccountAfterRefusal(t *testing.T) {
	dir := t.TempDir()
	path, socket := filepath.Join(dir, "registry.json"), filepath.Join(dir, "adapter.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	arrived, release := make(chan struct{}, 16), make(chan struct{})
	adapter := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]string
		if json.NewDecoder(r.Body).Decode(&request) != nil || request["account"] == "broken" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		arrived <- struct{}{}
		<-release
		json.NewEncoder(w).Encode(bindingLease{Username: "relay", Password: "temporary",
			URLs: []string{"turn:example.test:3478"}, ExpiresAt: time.Now().Unix() + 60})
	})}
	go adapter.Serve(listener)
	t.Cleanup(func() { _ = adapter.Close(); _ = listener.Close() })
	registry := bindingRegistry{Sockets: map[string]string{"max": socket}, Grants: make(map[string]bindingGrant)}
	secrets := make([]string, 2)
	for id, accounts := range [][]string{{"taken"}, {"broken", "taken"}} {
		secret := bytes.Repeat([]byte{byte(id + 1)}, sha256.Size)
		digest := sha256.Sum256(secret)
		secrets[id] = base64.RawURLEncoding.EncodeToString(secret)
		registry.Grants[hex.EncodeToString(digest[:])] = bindingGrant{
			Provider: "max", Account: accounts[0], Accounts: accounts, Peer: "vpn.test:56000",
			ExpiresAt: time.Now().Add(5 * time.Minute).Unix(),
		}
	}
	if err := writeBindingRegistry(path, registry); err != nil {
		t.Fatal(err)
	}
	handle := turnBindingHandler(path, nil)
	call := func(secret string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/turn-binding", strings.NewReader(`{"provider":"max","peer":"vpn.test:56000"}`))
		req.Header.Set("Authorization", "Bearer "+secret)
		reply := httptest.NewRecorder()
		handle.ServeHTTP(reply, req)
		return reply.Code
	}
	for range leasesPerAccount {
		go call(secrets[0])
	}
	for range leasesPerAccount {
		<-arrived
	}
	code := make(chan int, 1)
	go func() { code <- call(secrets[1]) }()
	time.Sleep(200 * time.Millisecond)
	close(release)
	if got := <-code; got != http.StatusOK {
		t.Fatalf("a free account was not waited for: %d", got)
	}
}
