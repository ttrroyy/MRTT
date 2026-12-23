package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testAccountStore(t *testing.T) (*maxAccountStore, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(dir, "key")
	if err := os.WriteFile(key, []byte(base64.StdEncoding.EncodeToString(make([]byte, 32))), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := openMAXAccountStore(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "grants.json")
	if err := os.WriteFile(path, []byte(`{"grants":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	return store, path
}

// A config with two accounts keeps working while one of them is refused, and
// stops asking the refused one first.
func TestConfigUsesNextAccountWhenOneFails(t *testing.T) {
	store, path := testAccountStore(t)
	for _, id := range []string{"broken", "good"} {
		if err := store.importAccount(id, strings.NewReader(`{"transport":"vk","token":"`+id+`","device_id":"d"}`)); err != nil {
			t.Fatal(err)
		}
	}
	var refused atomic.Int32
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.URL.Path == "/token" {
			if r.Form.Get("access_token") == "broken" {
				refused.Add(1)
				io.WriteString(w, `{"error":{"error_code":5,"error_msg":"User authorization failed"}}`)
				return
			}
			io.WriteString(w, `{"response":{"token":"signed-vk-call-token"}}`)
			return
		}
		switch r.Form.Get("method") {
		case "auth.anonymLogin":
			io.WriteString(w, `{"session_key":"vk-call-session"}`)
		case "vchat.startConversation":
			io.WriteString(w, `{"id":"0e99a16f-d56b-403e-ad5e-a5387514bc58"}`)
		default:
			io.WriteString(w, `{"turn_server":{"url":"turn:relay.example.test:3478","username":"vk-relay","password":"temporary"}}`)
		}
	}))
	defer fake.Close()
	provider := newAccountBindingProvider(store)
	provider.vkAPI, provider.calls = fake.URL+"/token", fake.URL+"/calls"

	const peer = "vpn.test:56000"
	previousDB := db
	t.Cleanup(func() { db = previousDB })
	db = &Database{Passwords: map[string]*PasswordEntry{"pw": {}}}
	// The joined form is what a client that knows one string per provider sends back.
	issued, err := store.issueBindings(path, strings.NewReader(`{"accounts":["broken,good"],"peer":"`+peer+`","days":1,"password":"pw"}`))
	if err != nil || len(issued) != 1 {
		t.Fatalf("issue: %v %v", issued, err)
	}
	listed, err := listConfigBindings(path, strings.NewReader(`{"passwords":["pw"]}`))
	if err != nil || listed[0]["vk"] != "broken,good" {
		t.Fatalf("listed %v, %v", listed, err)
	}
	handler := turnBindingHandler(path, provider)
	lease := func() int {
		body, _ := json.Marshal(map[string]any{"provider": "vk", "peer": peer})
		req := httptest.NewRequest(http.MethodPost, "/api/turn-binding", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+issued["vk"])
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res.Code
	}
	for i := range 3 {
		if code := lease(); code != http.StatusOK {
			t.Fatalf("lease %d: HTTP %d", i, code)
		}
	}
	if refused.Load() != 1 {
		t.Fatalf("the refused account was asked %d times, want once", refused.Load())
	}
	if err := store.removeAccount(path, "good"); err != nil {
		t.Fatal(err)
	}
	if code := lease(); code != http.StatusBadGateway {
		t.Fatalf("only the refused account is left: HTTP %d", code)
	}
	if err := store.removeAccount(path, "broken"); err != nil {
		t.Fatal(err)
	}
	if code := lease(); code != http.StatusForbidden {
		t.Fatalf("no accounts are left: HTTP %d", code)
	}
}

func TestAccountOrderSpreadsSlotsAndPostponesFailures(t *testing.T) {
	var c accountCooldowns
	now := time.Now()
	ids := []string{"a", "b", "c"}
	if got := c.order("vk", ids, 4, now); !slices.Equal(got, []string{"b", "c", "a"}) {
		t.Fatalf("slot 4: %v", got)
	}
	c.note("vk:b", true, now)
	if got := c.order("vk", ids, 4, now); !slices.Equal(got, []string{"c", "a", "b"}) {
		t.Fatalf("after a failure: %v", got)
	}
	if got := c.order("max", ids, 1, now); got[0] != "b" {
		t.Fatalf("another provider is affected: %v", got)
	}
	if got := c.order("vk", ids, 4, now.Add(accountCooldown)); got[0] != "b" {
		t.Fatalf("the account is not tried again: %v", got)
	}
}
