package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestVKBindingUsesAuthenticatedCalls(t *testing.T) {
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
	if err := store.importAccount("vk-owner", strings.NewReader(
		`{"transport":"vk","token":"owner-vk-token","device_id":"owner-device"}`,
	)); err != nil {
		t.Fatal(err)
	}
	var starts atomic.Int32
	var expired atomic.Bool
	const firstCall = "0e99a16f-d56b-403e-ad5e-a5387514bc58"
	const renewedCall = "0e99a16f-d56b-403e-ad5e-a5387514bc59"
	const secondSlot = "0e99a16f-d56b-403e-ad5e-a5387514bc60"
	const firstSession = "0e99a16f-d56b-403e-ad5e-a5387514bc61"
	const secondSession = "0e99a16f-d56b-403e-ad5e-a5387514bc62"
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.URL.Path == "/token" {
			if r.Form.Get("access_token") != "owner-vk-token" {
				t.Error("wrong VK account")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			io.WriteString(w, `{"response":{"token":"signed-vk-call-token"}}`)
			return
		}
		switch r.Form.Get("method") {
		case "auth.anonymLogin":
			var data map[string]any
			if json.Unmarshal([]byte(r.Form.Get("session_data")), &data) != nil ||
				data["auth_token"] != "signed-vk-call-token" || data["device_id"] != "owner-device" {
				t.Error("missing authorized VK account context")
			}
			io.WriteString(w, `{"session_key":"vk-call-session"}`)
		case "vchat.startConversation":
			id := firstCall
			switch starts.Add(1) {
			case 2:
				id = renewedCall
			case 3:
				id = secondSlot
			case 4:
				id = firstSession
			case 5:
				id = secondSession
			}
			json.NewEncoder(w).Encode(map[string]string{"id": id})
		case "vchat.getConversationParams":
			if expired.Load() && r.Form.Get("conversationId") == firstCall {
				io.WriteString(w, `{"error_code":951}`)
				return
			}
			id := r.Form.Get("conversationId")
			if (id != firstCall && id != renewedCall && id != secondSlot && id != firstSession && id != secondSession) ||
				r.Form.Get("session_key") != "vk-call-session" {
				t.Error("incorrect VK Calls context")
			}
			io.WriteString(w, `{"turn_server":{"url":"turn:relay.example.test:3478","username":"vk-relay","password":"temporary"}}`)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer fake.Close()
	p := newAccountBindingProvider(store)
	p.vkAPI, p.calls = fake.URL+"/token", fake.URL+"/calls"
	grant := bindingGrant{Provider: "vk", Account: "vk-owner", Peer: "vpn.example.test:56000", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	for range 2 {
		lease, err := p.lease(context.Background(), grant)
		if err != nil || lease.Username != "vk-relay" || !validBindingLease(lease, grant) {
			t.Fatalf("VK lease failed: %v", err)
		}
	}
	if starts.Load() != 1 {
		t.Fatalf("VK started %d conversations, want one", starts.Load())
	}
	expired.Store(true)
	if _, err := p.lease(context.Background(), grant); err != nil {
		t.Fatalf("renewal failed: %v", err)
	}
	updated, err := store.load(grant.Account)
	if err != nil || updated.ConversationID != renewedCall || starts.Load() != 2 {
		t.Fatal("renewed call not saved under same account")
	}
	grant.callSlot = 1
	for range 2 {
		if _, err := p.lease(context.Background(), grant); err != nil {
			t.Fatalf("second VK call failed: %v", err)
		}
	}
	updated, err = store.load(grant.Account)
	if err != nil || updated.ConversationID != renewedCall || updated.callState(1).ID != secondSlot || starts.Load() != 3 {
		t.Fatal("second slot did not persist and reuse its own call")
	}
	grant.callSlot = 0
	for _, session := range []string{"session-a", "session-a", "session-b", "session-b"} {
		grant.callSession = session
		if _, err := p.lease(context.Background(), grant); err != nil {
			t.Fatalf("VK session-scoped call failed: %v", err)
		}
	}
	updated, err = store.load(grant.Account)
	if err != nil || updated.ConversationID != renewedCall || starts.Load() != 5 {
		t.Fatal("each new session must have its own call without overwriting the persistent account")
	}
	grant.callSession = ""
	grant.Provider = "max"
	if _, err := p.lease(context.Background(), grant); err == nil {
		t.Fatal("MAX accepted a VK account")
	}
	for _, invalid := range []string{"http://ok.ru/fb.do", "https://ok.ru.example.test/fb.do", "https://ok.ru@else.test/fb.do"} {
		if _, err := verifiedVKCallsEndpoint(invalid); err == nil {
			t.Fatal("accepted invalid VK Calls address")
		}
	}
}
