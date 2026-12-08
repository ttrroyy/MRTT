package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProfileIndexFollowsCommittedAccessChanges(t *testing.T) {
	oldDB, oldPath := db, dbFile
	t.Cleanup(func() { db, dbFile = oldDB, oldPath })
	db = &Database{Passwords: map[string]*PasswordEntry{"old": {}}}
	dbFile = filepath.Join(t.TempDir(), "passwords.json")
	verify := func(password, nonce string, validProof, fresh bool) bool {
		t.Helper()
		if fresh {
			profileChallenges.Lock()
			profileChallenges.items[nonce] = time.Now().Add(time.Minute)
			profileChallenges.Unlock()
		}
		mac := hmac.New(sha256.New, []byte(password))
		mac.Write([]byte("status\ndevice\n" + nonce))
		proof := mac.Sum(nil)
		if !validProof {
			proof[0] ^= 0xff
		}
		body := url.Values{"key_id": {profileKeyID(password)}, "nonce": {nonce}, "device_id": {"device"}, "proof": {hex.EncodeToString(proof)}}
		req := httptest.NewRequest("POST", "/profile/status", strings.NewReader(body.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		_, _, ok := authenticateProfileRequest(req, "status")
		return ok
	}
	if !verify("old", "test-old", true, true) || verify("old", "test-old", true, false) {
		t.Fatal("expected the initial access record to authorize exactly one request")
	}
	dbMutex.Lock()
	err := persistPasswordChangeLocked("old", nil, nil)
	if err == nil {
		err = persistPasswordChangeLocked("new", &PasswordEntry{}, nil)
	}
	dbMutex.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if verify("old", "test-removed", true, true) || !verify("new", "test-new", true, true) {
		t.Fatal("profile index did not follow replacement of a password")
	}
	if verify("new", "test-bad-proof", false, true) || verify("new", "test-bad-proof", true, false) {
		t.Fatal("a failed attempt must consume its challenge")
	}
}
