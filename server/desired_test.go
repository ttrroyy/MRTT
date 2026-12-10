package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestDesiredReloadKeepsLocalBindingsAndRejectsUnsupportedRouting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "desired.json")
	oldDB, oldDBFile, oldKeys := db, dbFile, serverWrapKeys
	t.Cleanup(func() { db, dbFile, serverWrapKeys = oldDB, oldDBFile, oldKeys })
	dbFile = filepath.Join(dir, "passwords.json")
	serverWrapKeys = newWrapKeyStore()
	db = &Database{
		Passwords: map[string]*PasswordEntry{
			"existing":     {DeviceID: "device1", UpBytes: 123},
			"obsolete":     {DeviceID: "device2"},
			"subscription": {SubscriptionID: "sub", IsDeactivated: true},
		},
		Devices: map[string]*ClientDevice{
			"device1": {OwnerID: wrapKeyID("existing")},
			"device2": {OwnerID: wrapKeyID("obsolete")},
		},
	}
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"passwords":[{"password":"existing","name":"new label"}]}`)
	file := desiredFile{path: path}
	if err := file.reload(); err != nil {
		t.Fatal(err)
	}
	entry := db.Passwords["existing"]
	if entry.Label != "new label" || entry.DeviceID != "device1" || entry.UpBytes != 123 {
		t.Fatalf("unexpected entry: %+v", entry)
	}
	if len(db.Passwords) != 2 || len(db.Devices) != 1 || db.Devices["device1"] == nil {
		t.Fatal("removed password or its old device is still present")
	}
	if sub := db.Passwords["subscription"]; sub == nil || !sub.IsDeactivated {
		t.Fatal("panel reload dropped or activated the subscription")
	}
	write(`{"passwords":[],"app_routing":{"apps_mode":"only","packages":[]}}`)
	if err := file.reload(); err == nil || db.Passwords["existing"] != entry {
		t.Fatal("unsupported routing must fail without replacing live passwords")
	}
}

func TestDesiredAppRoutingInheritsAndOverrides(t *testing.T) {
	passwords, global, err := parseDesiredPasswords([]byte(`{
		"app_routing":{"apps_mode":"only","packages":["com.example.one"],"ips":["192.0.2.1-192.0.2.5"],"domains_mode":"tunnel","domains":["vpn.example"]},
		"passwords":[
			{"password":"inherited"},
			{"password":"override","app_routing":{"apps_mode":"except","packages":["com.example.two"]}},
			{"password":"cleared","app_routing":{}}
		]
	}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if global != passwords["inherited"].AppRouting || global.Mode != "only" ||
		global.DomainsMode != "tunnel" || len(global.IPs) != 1 ||
		passwords["override"].AppRouting.Mode != "except" ||
		passwords["cleared"].AppRouting != nil {
		t.Fatal("unexpected App routing precedence")
	}
}

func TestDesiredAcceptsRoutingThatNeedsMoreThanOneDatagram(t *testing.T) {
	domains := make([]string, 100)
	for i := range domains {
		domains[i] = fmt.Sprintf("host-%03d.example.org", i)
	}
	data, err := json.Marshal(appRouting{Domains: domains})
	if err != nil {
		t.Fatal(err)
	}
	rule, err := appRoutingOptions(data, nil, nil)
	if err != nil || len(rule.wireComment()) <= 800 {
		t.Fatalf("multi-packet routing rejected: %v", err)
	}
}

func TestDesiredTemplateMergesWithoutDuplicates(t *testing.T) {
	data := json.RawMessage(`{"template_domains":true,"domains":["first.example.org","second.example.org"]}`)
	rule, err := appRoutingOptions(data, nil, []string{"second.example.org", "third.example.org"})
	if err != nil || rule == nil || rule.TemplateDomains || len(rule.Domains) != 3 ||
		rule.Domains[2] != "third.example.org" {
		t.Fatalf("unexpected template result: %+v, %v", rule, err)
	}
}
