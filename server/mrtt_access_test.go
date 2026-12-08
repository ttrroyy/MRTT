package main

import "testing"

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
