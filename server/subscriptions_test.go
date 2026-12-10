package main

import (
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

func TestManagedSubscriptionRevokesOnlyItsCredentials(t *testing.T) {
	oldDB, oldFile, oldKeys := db, dbFile, serverWrapKeys
	t.Cleanup(func() {
		db, dbFile, serverWrapKeys = oldDB, oldFile, oldKeys
		setAdminAPIToken("")
	})
	dbFile = filepath.Join(t.TempDir(), "passwords.json")
	db = &Database{
		Passwords: map[string]*PasswordEntry{"standalone": {
			ExpiresAt:  time.Now().Add(time.Hour).Unix(),
			Label:      "Device",
			MaxDevices: 3,
		}},
		Devices: make(map[string]*ClientDevice),
	}
	serverWrapKeys = newWrapKeyStore()
	setAdminAPIToken("manage-token")
	mux := http.NewServeMux()
	registerAdminAPIRoutes(mux)

	const path = "/admin/subscriptions"
	save := map[string]any{
		"id": "sub", "op": "save", "name": "Family", "provider": "max", "sources": []string{"standalone"},
	}
	adminCall(t, mux, path, save)
	var issued string
	for pass, entry := range db.Passwords {
		if entry.SubscriptionID == "sub" {
			issued = pass
		}
	}
	if issued == "" || issued == "standalone" || !db.Passwords[issued].IsDeactivated {
		t.Fatal("subscription did not receive independent credentials pending setup")
	}
	adminCall(t, mux, path, map[string]any{"id": "sub", "op": "enable", "enabled": true})
	adminCall(t, mux, path, save)
	if len(db.Passwords) != 2 || db.Passwords[issued] == nil {
		t.Fatal("saving again replaced the existing link")
	}

	adminCall(t, mux, path, map[string]any{"id": "sub", "op": "enable", "enabled": false})
	if !db.Passwords[issued].IsDeactivated || db.Passwords["standalone"].IsDeactivated {
		t.Fatal("disable did not isolate the subscription")
	}
	if _, _, result := authorizeRawLocked("fresh-device", issued, true); result != "DENIED:deactivated" {
		t.Fatalf("disabled subscription was accepted: %q", result)
	}
	adminCall(t, mux, path, map[string]any{"id": "sub", "op": "enable", "enabled": true})
	if db.Passwords[issued].IsDeactivated {
		t.Fatal("subscription could not be re-enabled")
	}
	adminCall(t, mux, path, map[string]any{"id": "sub", "op": "delete"})
	if db.Passwords[issued] != nil || db.Passwords["standalone"] == nil {
		t.Fatal("delete did not revoke only the subscription credentials")
	}
}
