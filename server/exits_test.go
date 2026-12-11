// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"encoding/json"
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
