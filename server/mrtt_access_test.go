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

func TestRawBindingDoesNotReplaceDeviceOwner(t *testing.T) {
	previousDB, previousFile := db, dbFile
	t.Cleanup(func() { db, dbFile = previousDB, previousFile })
	db = &Database{
		MainPassword: "owner",
		Passwords:    map[string]*PasswordEntry{"guest": {MaxDevices: -1}},
		Devices: map[string]*ClientDevice{
			"existing": {DeviceID: "existing", RawIP: "10.77.0.2", RawOwnerID: wrapKeyID("owner")},
		},
	}
	dbFile = filepath.Join(t.TempDir(), "passwords.json")
	if _, _, denial := authorizeRawLocked("existing", "guest", true); denial != "DENIED:device_mismatch" {
		t.Fatalf("unexpected denial for foreign device: %q", denial)
	}
	if passwordEntryHasDevice(db.Passwords["guest"], "existing") {
		t.Fatal("foreign device was added to the guest access")
	}
	if _, _, denial := authorizeRawLocked("own", "guest", true); denial != "" {
		t.Fatalf("new device denied: %s", denial)
	}
	if _, _, denial := authorizeRawLocked("own", "guest", false); denial != "" {
		t.Fatalf("existing device denied: %s", denial)
	}
	dbFile = filepath.Join(t.TempDir(), "absent", "passwords.json")
	if _, _, denial := authorizeRawLocked("unsaved", "guest", true); denial != "NOCONF" {
		t.Fatalf("unexpected denial for unsaved device: %s", denial)
	}
	if db.Devices["unsaved"] != nil || passwordEntryHasDevice(db.Passwords["guest"], "unsaved") {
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
