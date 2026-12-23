package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIssueProfileWithBothProviders(t *testing.T) {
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
	if err := store.importAccount("vk1", strings.NewReader(`{"transport":"vk","token":"vk-secret","device_id":"vk-device"}`)); err != nil {
		t.Fatal(err)
	}
	if err := store.importAccount("max1", strings.NewReader(`{"transport":"web","token":"max-secret","device_id":"max-device","group_id":"-100","user_agent":{"deviceType":"WEB"}}`)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "grants.json")
	if err := os.WriteFile(path, []byte(`{"grants":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	secrets, err := store.issueBindings(path, strings.NewReader(`{"accounts":["vk1","max1"],"peer":"example.test:56000","days":30,"password":"client-password"}`))
	if err != nil || len(secrets) != 2 {
		t.Fatalf("issue failed: %v", err)
	}
	registry, err := readBindingRegistry(path)
	if err != nil || len(registry.Grants) != 2 {
		t.Fatalf("invalid registry: %v", err)
	}
	for provider, id := range map[string]string{"vk": "vk1", "max": "max1"} {
		decoded, err := base64.RawURLEncoding.DecodeString(secrets[provider])
		if err != nil || len(decoded) != 32 {
			t.Fatal("invalid grant size")
		}
		digest := sha256.Sum256(decoded)
		grant := registry.Grants[hex.EncodeToString(digest[:])]
		if grant.Provider != provider || grant.Account != id || grant.Peer != "example.test:56000" || grant.PasswordID != wrapKeyID("client-password") {
			t.Fatal("incorrect grant scope")
		}
	}
	// Same vector as the Android test: the app derives this key from the config link.
	if secrets["max"] != "4zicLEvdPHwTvSca36INz4Hxmu3TobRKMdo8t888fz4" {
		t.Fatal("binding key is not derived from the config password")
	}
	if _, err := store.issueBindings(path, strings.NewReader(`{"accounts":["max1"],"peer":"example.test:56000","days":30,"password":"client-password"}`)); err != nil {
		t.Fatal(err)
	}
	if rebound, _ := readBindingRegistry(path); len(rebound.Grants) != 1 {
		t.Fatal("rebinding must replace the config's previous accounts")
	}
	if _, err := store.issueBindings(path, strings.NewReader(`{"accounts":["vk1","max1"],"peer":"example.test:56000","days":30,"password":"client-password"}`)); err != nil {
		t.Fatal(err)
	}
	registry, _ = readBindingRegistry(path)
	listed, err := listConfigBindings(path, strings.NewReader(`{"passwords":["other","client-password"]}`))
	if err != nil || len(listed) != 2 || len(listed[0]) != 0 || listed[1]["vk"] != "vk1" || listed[1]["max"] != "max1" {
		t.Fatalf("config bindings not reported: %v %v", listed, err)
	}
	previousDB := db
	t.Cleanup(func() { db = previousDB })
	db = &Database{Passwords: map[string]*PasswordEntry{"client-password": {}}}
	for _, grant := range registry.Grants {
		if !grant.passwordActive() {
			t.Fatal("active client password rejected")
		}
	}
	delete(db.Passwords, "client-password")
	for _, grant := range registry.Grants {
		if grant.passwordActive() {
			t.Fatal("deleted client password still authorizes TURN")
		}
	}
	before, _ := os.ReadFile(path)
	if _, err := store.issueBindings(path, strings.NewReader(`{"accounts":["vk1,vk1"],"peer":"example.test:56000","days":30,"password":"client-password"}`)); err == nil {
		t.Fatal("accepted a repeated account")
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("rejected batch changed the registry")
	}
	if err := store.removeAccount(path, "max1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "max1.enc")); !os.IsNotExist(err) {
		t.Fatal("MAX account file was not removed")
	}
	registry, err = readBindingRegistry(path)
	if err != nil || len(registry.Grants) != 1 {
		t.Fatalf("expected the unrelated grant to survive: %v", err)
	}
	for _, grant := range registry.Grants {
		if grant.Account != "vk1" {
			t.Fatal("removed MAX account still has a grant")
		}
	}
}

func TestOldLinkGrantsMoveToTheConfigKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "grants.json")
	future := time.Now().Add(time.Hour).Unix()
	registry := bindingRegistry{Grants: map[string]bindingGrant{
		"aa": {Provider: "max", Account: "max1", Peer: "example.test:56000", ExpiresAt: future, PasswordID: wrapKeyID("client-password")},
		"bb": {Provider: "max", Account: "max1", Peer: "example.test:56000", ExpiresAt: future - 10, PasswordID: wrapKeyID("client-password")},
		"cc": {Provider: "vk", Account: "vk1", Peer: "example.test:56000", ExpiresAt: future, PasswordID: wrapKeyID("deleted-password")},
	}}
	if err := writeBindingRegistry(path, registry); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	previousDB := db
	t.Cleanup(func() { db = previousDB })
	db = &Database{Passwords: map[string]*PasswordEntry{"client-password": {}}}
	if err := migrateBindingKeys(path); err != nil {
		t.Fatal(err)
	}
	migrated, err := readBindingRegistry(path)
	if err != nil {
		t.Fatal(err)
	}
	secret := bindingSecret("max", "client-password")
	digest := sha256.Sum256(secret[:])
	if grant, ok := migrated.Grants[hex.EncodeToString(digest[:])]; !ok || grant.ExpiresAt != future || len(migrated.Grants) != 2 {
		t.Fatalf("old link grants were not moved to the config key: %v", migrated.Grants)
	}
	if _, ok := migrated.Grants["cc"]; !ok {
		t.Fatal("a grant without a known password must stay as it is")
	}
}
