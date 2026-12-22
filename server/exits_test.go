// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"encoding/json"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
)

func TestExitPriorityAndConfigChoice(t *testing.T) {
	s := exitSettings{Exits: []serverExit{{ID: "aaaaaaaa", Table: 2001}, {ID: "bbbbbbbb", Table: 2002}},
		Default: "aaaaaaaa", Configs: map[string]string{"own": "bbbbbbbb", "direct": exitDirect}}
	if s.exitFor("own", "") != "bbbbbbbb" || s.exitFor("none", "") != "aaaaaaaa" {
		t.Fatal("the config exit overrides the server default, including for legacy settings")
	}
	s.Priority = exitPriorityConfig
	if s.exitFor("own", "") != "bbbbbbbb" || s.exitFor("direct", "own") != exitDirect || s.exitFor("none", "") != "aaaaaaaa" {
		t.Fatal("config priority: the config exit wins, unset follows the server")
	}
	if s.exitFor("subscription-member", "own") != "bbbbbbbb" {
		t.Fatal("subscription members should inherit their source exit")
	}
	if s.table(exitDirect) != 0 {
		t.Fatal("direct must not route into an exit table")
	}
}

func TestManageExitsKeepsConfigChoices(t *testing.T) {
	path := filepath.Join(t.TempDir(), "exits.json")
	run := func(request string) map[string]any {
		reply, err := manageExits(path, strings.NewReader(request))
		if err != nil {
			t.Fatalf("%s: %v", request, err)
		}
		raw, _ := json.Marshal(reply)
		var out map[string]any
		json.Unmarshal(raw, &out)
		return out
	}
	run(`{"op":"set","exits":[{"id":"aaaaaaaa","name":"NL","host":"1.2.3.4","table":2001}],"default_exit":"","exit_priority":"config"}`)
	run(`{"op":"config","password":"p1","exit":"aaaaaaaa"}`)
	got := run(`{"op":"get","passwords":["p1","p2"]}`)
	if configs := got["configs"].([]any); configs[0] != "aaaaaaaa" || configs[1] != "" || got["exit_priority"] != "config" {
		t.Fatalf("unexpected settings: %v", got)
	}
	if _, err := manageExits(path, strings.NewReader(`{"op":"config","password":"p2","exit":"cccccccc"}`)); err == nil {
		t.Fatal("accepted an unknown exit")
	}
	run(`{"op":"configs","passwords":["p2","p3"],"exit":"aaaaaaaa"}`)
	if _, err := manageExits(path, strings.NewReader(`{"op":"configs","passwords":["p2",""],"exit":"direct"}`)); err == nil {
		t.Fatal("accepted a subscription with an invalid profile")
	}
	if configs := run(`{"op":"get","passwords":["p2","p3"]}`)["configs"].([]any); configs[0] != "aaaaaaaa" || configs[1] != "aaaaaaaa" {
		t.Fatalf("batch update was not atomic: %v", configs)
	}
	upsert := `{"op":"upsert","record":{"id":"aaaaaaaa","name":"NL","host":"1.2.3.4","table":2001,
		"access_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}`
	run(upsert)
	run(upsert)
	got = run(`{"op":"get","passwords":["p1"]}`)
	exits := got["exits"].([]any)
	if len(exits) != 1 || exits[0].(map[string]any)["access_id"] == nil || got["configs"].([]any)[0] != "aaaaaaaa" {
		t.Fatalf("retry changed the exit or its assignments: %v", got)
	}
	run(`{"op":"remove","exit":"aaaaaaaa"}`)
	run(`{"op":"remove","exit":"aaaaaaaa"}`)
	if configs := run(`{"op":"get","passwords":["p1"]}`)["configs"].([]any); configs[0] != "" {
		t.Fatal("removing an exit must return its configs to the server setting")
	}
}

func TestNodeRoutingProfileTargetsAndOrderAfterRemovingExit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "exits.json")
	run := func(request string) {
		t.Helper()
		if _, err := manageExits(path, strings.NewReader(request)); err != nil {
			t.Fatal(err)
		}
	}
	run(`{"op":"set","exits":[{"id":"aaaaaaaa","host":"1.2.3.4","table":2001}],"default_exit":"aaaaaaaa"}`)
	run(`{"op":"routing-save","routing":{"id":"bbbbbbbb","name":"Rules","rules":[
		{"selectors":["geosite:youtube"],"domains":["*.youtube.com"],"exit":"entry"},
		{"selectors":["8.8.8.0/24"],"networks":["8.8.8.0/24"],"exit":"aaaaaaaa"}]}}`)
	run(`{"op":"config","password":"p","exit":"direct"}`)
	run(`{"op":"routing-config","password":"p","routing_id":"bbbbbbbb"}`)
	settings, err := readExitSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	owner := wrapKeyID("p")
	source := netip.MustParseAddr("10.77.0.2")
	script, _, _ := buildNodeRoutes(settings, map[netip.Addr]string{source: settings.RoutingConfigs[owner]})
	direct := strings.Index(script, "meta mark set "+routeMark(254)+" ct mark set meta mark return")
	cascade := strings.Index(script, "meta mark set "+routeMark(2001)+" ct mark set meta mark return")
	reply := strings.Contains(script, "iifname \"mrtxaaaaaaaa\" ct direction reply ct mark & 0xffff0000 == "+routeMark(2001)+" meta mark set ct mark")
	if direct < 0 || cascade <= direct || !reply || settings.exitFor(owner, "") != exitDirect {
		t.Fatalf("ordered routing rules should override a direct config's ordinary exit: %s", script)
	}
	run(`{"op":"remove","exit":"aaaaaaaa"}`)
	settings, err = readExitSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	script, _, _ = buildNodeRoutes(settings, map[netip.Addr]string{source: settings.RoutingConfigs[owner]})
	if !strings.Contains(script, "ip daddr @ip_bbbbbbbb_1 return") {
		t.Fatal("direct must use the connection's ordinary exit without matching lower rules")
	}
	rules := settings.RoutingProfiles[0].Rules
	if len(rules) != 2 || rules[0].Exit != nodeRoutingEntry || rules[1].Exit != exitDirect ||
		rules[1].Selectors[0] != "8.8.8.0/24" || settings.RoutingConfigs[owner] != "bbbbbbbb" {
		t.Fatalf("removing a node should preserve and retarget matching rules: %+v", settings)
	}
}

func TestRoutingDomainSuffix(t *testing.T) {
	if !matchesRoutingDomain("*.youtube.com", "youtube.com") ||
		!matchesRoutingDomain("*.youtube.com", "www.youtube.com") ||
		matchesRoutingDomain("*.youtube.com", "notyoutube.com") ||
		matchesRoutingDomain("youtube.com", "www.youtube.com") {
		t.Fatal("domain matching must respect DNS label boundaries and exact entries")
	}
}

func TestEmptyNodeRoutingProfileAndBlocking(t *testing.T) {
	path := filepath.Join(t.TempDir(), "exits.json")
	run := func(request string) any {
		t.Helper()
		result, err := manageExits(path, strings.NewReader(request))
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	run(`{"op":"routing-save","routing":{"id":"15dc6aa7","name":"x","rules":[]}}`)
	reply := run(`{"op":"get"}`).(map[string]any)
	empty := reply["routing_profiles"].([]nodeRoutingProfile)
	if len(empty) != 1 || empty[0].Rules == nil || len(empty[0].Rules) != 0 {
		t.Fatalf("expected a stored empty profile: %+v", empty)
	}
	run(`{"op":"routing-save","routing":{"id":"15dc6aa7","name":"x","rules":[
		{"selectors":["2ip.io","geosite:youtube"],"domains":["*.2ip.io","*.youtube.com"],"exit":"block"},
		{"selectors":["geoip:ru","1.1.1.1","192.0.2.0/24"],
		"networks":["77.88.0.0/16","1.1.1.1","192.0.2.0/24"],"exit":"direct"}]}}`)
	run(`{"op":"routing-config","password":"probe","routing_id":"15dc6aa7"}`)
	settings, err := readExitSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	source := netip.MustParseAddr("10.77.0.2")
	script, profiles, tables := buildNodeRoutes(settings, map[netip.Addr]string{source: "15dc6aa7"})
	block := strings.Index(script, "ip saddr . ip daddr @dns_15dc6aa7_0 drop")
	ordinaryExit := strings.Index(script, "ip daddr @ip_15dc6aa7_1 return")
	if block < 0 || ordinaryExit <= block || len(tables) != 0 || len(profiles) != 1 {
		t.Fatalf("expected domain blocking before the next rule: %s", script)
	}
}
