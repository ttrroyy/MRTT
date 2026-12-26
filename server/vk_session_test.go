package main

import (
	"context"
	"encoding/base64"
	"fmt"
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

// An account with the VK session takes its token on this VPS (act=web_token with the cookies),
// never the token taken on the admin's device, and takes a new one once VK refuses the cached one.
func TestVKSessionAccountTakesItsOwnToken(t *testing.T) {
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
		`{"transport":"vk","token":"device-ip-token","device_id":"owner-device","cookies":"remixsid=session-1; remixlang=0"}`,
	)); err != nil {
		t.Fatal(err)
	}
	if store.importAccount("bad", strings.NewReader(
		`{"transport":"vk","token":"t","device_id":"d","cookies":"remixsid=x\r\nX-Evil: 1"}`)) == nil {
		t.Fatal("cookies with a line break accepted")
	}
	var issued, rejectFirst atomic.Int32
	rejectFirst.Store(1)
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		switch {
		case r.URL.Path == "/web_token":
			if r.Header.Get("Cookie") != "remixsid=session-1; remixlang=0" || r.Form.Get("app_id") != "6287487" {
				t.Error("web_token without the session")
			}
			fmt.Fprintf(w, `{"type":"okay","data":{"access_token":"vps-token-%d"}}`, issued.Add(1))
		case r.URL.Path == "/token":
			token := r.Form.Get("access_token")
			if token == "device-ip-token" {
				t.Error("the token of the admin's device was used")
			}
			if token == "vps-token-1" && rejectFirst.Load() == 1 {
				io.WriteString(w, `{"error":{"error_code":5,"error_msg":"User authorization failed: access_token was given to another ip address"}}`)
				return
			}
			io.WriteString(w, `{"response":{"token":"signed-vk-call-token"}}`)
		default:
			switch r.Form.Get("method") {
			case "auth.anonymLogin":
				io.WriteString(w, `{"session_key":"vk-call-session"}`)
			case "vchat.startConversation":
				io.WriteString(w, `{"id":"0e99a16f-d56b-403e-ad5e-a5387514bc58"}`)
			case "vchat.getConversationParams":
				io.WriteString(w, `{"turn_server":{"url":"turn:relay.example.test:3478","username":"vk-relay","password":"temporary"}}`)
			default:
				w.WriteHeader(http.StatusBadRequest)
			}
		}
	}))
	defer fake.Close()
	p := newAccountBindingProvider(store)
	p.vkAPI, p.calls = fake.URL+"/token", fake.URL+"/calls"
	p.vkTokens.login = func(string) string { return fake.URL + "/web_token" }
	grant := bindingGrant{Provider: "vk", Account: "vk-owner", Peer: "vpn.example.test:56000", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	if lease, err := p.lease(context.Background(), grant); err != nil || lease.Username != "vk-relay" {
		t.Fatalf("lease with the session failed: %v", err)
	}
	if issued.Load() != 2 {
		t.Fatalf("took %d tokens, want a fresh one after VK refused the first", issued.Load())
	}
	rejectFirst.Store(0)
	if _, err := p.lease(context.Background(), grant); err != nil || issued.Load() != 2 {
		t.Fatalf("the session token is not reused: %v, %d", err, issued.Load())
	}
}

// After the account signs in again, its new session is used at once, not after the cached token expires.
func TestVKSessionTokenFollowsTheNewSession(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"type":"okay","data":{"access_token":"token-of-%s"}}`, r.Header.Get("Cookie"))
	}))
	defer fake.Close()
	p := newAccountBindingProvider(nil)
	p.vkTokens.login = func(string) string { return fake.URL }
	for _, cookies := range []string{"old", "old", "new", "new"} {
		if token, _, err := p.vkSessionToken(context.Background(), "owner", cookies, false); err != nil || token != "token-of-"+cookies {
			t.Fatalf("session %s got %q, %v", cookies, token, err)
		}
	}
}

// VK renews the session's cookies in its answers: both ways of taking a lease store them, and a new sign-in of the
// owner is not overwritten.
func TestVKSessionCookiesAreRenewed(t *testing.T) {
	for _, session := range []string{"", "client-session"} {
		t.Run("call session "+session, func(t *testing.T) {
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
			bind := func(cookies string) {
				t.Helper()
				if err := store.importAccount("owner", strings.NewReader(
					`{"transport":"vk","token":"t","device_id":"d","cookies":"`+cookies+`"}`)); err != nil {
					t.Fatal(err)
				}
			}
			bind("remixsid=1")
			var sent atomic.Value
			fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				r.ParseForm()
				switch {
				case r.URL.Path == "/web_token":
					sent.Store(r.Header.Get("Cookie"))
					w.Header().Add("Set-Cookie", r.Header.Get("Cookie")+"0; Path=/; Max-Age=1000")
					io.WriteString(w, `{"data":{"access_token":"web-token"}}`)
				case r.URL.Path == "/token":
					io.WriteString(w, `{"response":{"token":"call-token"}}`)
				case r.Form.Get("method") == "auth.anonymLogin":
					io.WriteString(w, `{"session_key":"key"}`)
				case r.Form.Get("method") == "vchat.startConversation":
					io.WriteString(w, `{"id":"0e99a16f-d56b-403e-ad5e-a5387514bc58"}`)
				default:
					io.WriteString(w, `{"turn_server":{"url":"turn:relay.example.test:3478","username":"u","password":"p"}}`)
				}
			}))
			defer fake.Close()
			p := newAccountBindingProvider(store)
			p.vkAPI, p.calls = fake.URL+"/token", fake.URL+"/calls"
			p.vkTokens.login = func(string) string { return fake.URL + "/web_token" }
			grant := bindingGrant{Provider: "vk", Account: "owner", Peer: "vpn.example.test:56000",
				ExpiresAt: time.Now().Add(time.Hour).Unix(), callSession: session}
			lease := func(want string) {
				t.Helper()
				if _, err := p.lease(context.Background(), grant); err != nil {
					t.Fatal(err)
				}
				if saved, err := store.load("owner"); err != nil || saved.Cookies != want {
					t.Fatalf("stored %q, want %q (%v)", saved.Cookies, want, err)
				}
			}
			expire := func() {
				cached := p.vkTokens.tokens["owner"]
				cached.at = time.Time{}
				p.vkTokens.tokens["owner"] = cached
			}
			lease("remixsid=10")
			lease("remixsid=10") // the kept token, no new exchange
			expire()
			lease("remixsid=100")
			if sent.Load() != "remixsid=10" {
				t.Fatalf("the renewal went out with %q", sent.Load())
			}
			// A save that did not happen is made up for by the next lease.
			account, _ := store.load("owner")
			account.Cookies = "remixsid=10"
			if err := store.save("owner", account); err != nil {
				t.Fatal(err)
			}
			lease("remixsid=100")
			// The owner's new sign-in wins over the renewed old session.
			bind("remixsid=7")
			lease("remixsid=70")
			// Two renewals ran side by side: whichever of their states the record holds, the newest replaces it.
			expire()
			lease("remixsid=700")
			for _, state := range []string{"remixsid=7", "remixsid=70", "remixsid=700"} {
				bind(state)
				if err := p.renewCookies("owner"); err != nil {
					t.Fatal(err)
				}
				if saved, err := store.load("owner"); err != nil || saved.Cookies != "remixsid=700" {
					t.Fatalf("a record with %q became %q (%v)", state, saved.Cookies, err)
				}
			}
			// A late save of the old session leaves a new sign-in alone.
			bind("remixsid=5")
			if err := p.renewCookies("owner"); err != nil {
				t.Fatal(err)
			}
			if saved, err := store.load("owner"); err != nil || saved.Cookies != "remixsid=5" {
				t.Fatalf("the new sign-in became %q (%v)", saved.Cookies, err)
			}
			// The owner's change waits for a lease that holds the account.
			held, err := store.lock("owner")
			if err != nil {
				t.Fatal(err)
			}
			time.AfterFunc(200*time.Millisecond, func() { held.Close() })
			bind("remixsid=6")
		})
	}
}
