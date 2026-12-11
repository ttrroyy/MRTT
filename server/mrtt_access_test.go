package main

import (
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestUnlimitedAccessPreservesLegacyLimits(t *testing.T) {
	unlimited := PasswordEntry{MaxDevices: -1, DeviceID: "legacy"}
	if !unlimited.wouldBindDevice("second") || !unlimited.canConnectAndBind("second") || !unlimited.canConnectAndBind("third") {
		t.Fatal("an unlimited access must accept additional devices")
	}
	legacy := PasswordEntry{DeviceID: "legacy"}
	if legacy.wouldBindDevice("second") || legacy.canConnectAndBind("second") {
		t.Fatal("legacy zero must still limit access to one device")
	}
}

func TestRawClientAddressUsesMRTTSubnet(t *testing.T) {
	if !isRawClientIP("10.77.0.2") || isRawClientIP("10.70.0.2") || isRawClientIP(rawServerAddr) || isRawClientIP("10.77.1.255") {
		t.Fatal("invalid MRTT Raw IP address validation")
	}
}

func TestRawDeviceBindingsAreScopedToTheCredential(t *testing.T) {
	previousDB, previousFile := db, dbFile
	t.Cleanup(func() { db, dbFile = previousDB, previousFile })
	db = &Database{
		MainPassword: "owner",
		Passwords:    map[string]*PasswordEntry{"guest": {MaxDevices: 1}, "unsaved-key": {MaxDevices: 1}},
		Devices: map[string]*ClientDevice{
			"existing": {DeviceID: "existing", RawIP: "10.77.0.2", RawOwnerID: wrapKeyID("owner")},
		},
	}
	dbFile = filepath.Join(t.TempDir(), "passwords.json")
	ownerIP, _, denial := authorizeRawLocked("existing", "owner", true)
	if denial != "" || ownerIP != "10.77.0.2" {
		t.Fatalf("legacy owner lost access: IP %q, denial %q", ownerIP, denial)
	}
	guestIP, _, denial := authorizeRawLocked("existing", "guest", true)
	if denial != "" || guestIP == "" || guestIP == ownerIP {
		t.Fatalf("guest needs its own route: IP %q, denial %q", guestIP, denial)
	}
	guest := db.Passwords["guest"]
	guestDevice := rawDeviceKeyLocked("existing", "guest", false, guest)
	if guestDevice == "existing" || !passwordEntryHasDevice(guest, guestDevice) {
		t.Fatal("guest access was not bound to a separate device record")
	}
	if _, _, denial := authorizeRawLocked("second", "guest", true); denial != "DENIED:device_limit" {
		t.Fatalf("expected a device limit for the second device, got %q", denial)
	}
	if ip, _, denial := authorizeRawLocked("existing", "guest", false); denial != "" || ip != guestIP {
		t.Fatalf("reconnect changed guest route: IP %q, denial %q", ip, denial)
	}
	if status := diagPasswordStatusLocked("guest", "existing"); status != diagStatusOK {
		t.Fatalf("diagnostic failed to recognize bound device: %q", status)
	}
	updated := *guest
	if err := unbindDeviceLocked("guest", &updated, guestDevice); err != nil {
		t.Fatal(err)
	}
	if db.Devices[guestDevice] != nil || db.Devices["existing"].RawIP != ownerIP {
		t.Fatal("unbinding a guest must leave the owner's device in place")
	}
	dbFile = filepath.Join(t.TempDir(), "absent", "passwords.json")
	if _, _, denial := authorizeRawLocked("unsaved", "unsaved-key", true); denial != "NOCONF" {
		t.Fatalf("unexpected denial for unsaved device: %s", denial)
	}
	unsaved := db.Passwords["unsaved-key"]
	unsavedDevice := rawDeviceKeyLocked("unsaved", "unsaved-key", false, unsaved)
	if db.Devices[unsavedDevice] != nil || passwordEntryHasDevice(unsaved, unsavedDevice) {
		t.Fatal("failed save left a device binding in memory")
	}
}

func TestRawDownlinkStopRacingEnqueue(t *testing.T) {
	local, remote := net.Pipe()
	defer remote.Close()
	worker := newDownlinkWorker(local, "test")
	done := make(chan struct{})
	go func() {
		var writers sync.WaitGroup
		for range 4 {
			writers.Go(func() {
				for range 200 {
					worker.enqueue(getBuf2048()[:64])
				}
			})
		}
		worker.stop()
		writers.Wait()
		worker.stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("downlink worker did not stop while peer was blocked")
	}
}

func TestImportLegacyAccessPreservesExistingDevices(t *testing.T) {
	previousDB, previousFile := db, dbFile
	t.Cleanup(func() { db, dbFile = previousDB, previousFile })
	db = &Database{
		Passwords: map[string]*PasswordEntry{},
		Devices: map[string]*ClientDevice{
			"existing":  {DeviceID: "existing", RawIP: "10.77.0.2", RawOwnerID: wrapKeyID("old-key")},
			"unrelated": {DeviceID: "unrelated", RawOwnerID: wrapKeyID("different-key")},
		},
	}
	dbFile = filepath.Join(t.TempDir(), "passwords.json")
	if err := importLegacyAccess("old-key"); err != nil {
		t.Fatal(err)
	}
	entry := db.Passwords["old-key"]
	if entry.MaxDevices != -1 || !passwordEntryHasDevice(entry, "existing") || passwordEntryHasDevice(entry, "unrelated") {
		t.Fatalf("incorrect imported profile: %+v", entry)
	}
	if ip, _, denial := authorizeRawLocked("existing", "old-key", true); ip != "10.77.0.2" || denial != "" {
		t.Fatalf("imported device lost its route: IP %q, denial %q", ip, denial)
	}
	entry = db.Passwords["old-key"]
	entry.IsDeactivated = true
	if err := importLegacyAccess("old-key"); err != nil || db.Passwords["old-key"] != entry || !entry.IsDeactivated {
		t.Fatal("reimport must preserve an existing profile")
	}
}
