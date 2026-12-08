// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorkerLimitTakesTheSmallerOfAccountAndConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker-limits.json")
	for _, request := range []string{
		`{"op":"account","account":"max-owner","workers":40}`,
		`{"op":"config","password":"p1","provider":"max","workers":20}`,
		`{"op":"config","password":"p2","provider":"vk","workers":70}`,
	} {
		if _, err := manageWorkerLimits(path, strings.NewReader(request)); err != nil {
			t.Fatal(err)
		}
	}
	limits, err := readWorkerLimits(path)
	if err != nil {
		t.Fatal(err)
	}
	if limits.limitFor(wrapKeyID("p1"), "max", "max-owner") != 20 ||
		limits.limitFor(wrapKeyID("p2"), "max", "max-owner") != 40 ||
		limits.limitFor(wrapKeyID("p2"), "vk", "vk-owner") != 70 ||
		limits.limitFor(wrapKeyID("p3"), "vk", "vk-owner") != maxBindingWorkers {
		t.Fatal("unexpected effective limits")
	}
	if _, err := manageWorkerLimits(path, strings.NewReader(`{"op":"default","password":"p2","provider":"max"}`)); err != nil {
		t.Fatal(err)
	}
	if got, _ := manageWorkerLimits(path, strings.NewReader(`{"op":"get","passwords":["p1","p2"]}`)); got.(map[string]any)["defaults"].([]string)[1] != "max" {
		t.Fatal("default service not stored")
	}
	if _, err := manageWorkerLimits(path, strings.NewReader(`{"op":"config","password":"p1","provider":"max","workers":101}`)); err == nil {
		t.Fatal("accepted a limit above the maximum")
	}
}

func TestRawSessionsUseThePersistedProfileLimit(t *testing.T) {
	oldLimits, oldBindings := workerLimitsFile, workerBindingsFile
	t.Cleanup(func() { workerLimitsFile, workerBindingsFile = oldLimits, oldBindings })
	dir := t.TempDir()
	workerLimitsFile = filepath.Join(dir, "worker-limits.json")
	workerBindingsFile = filepath.Join(dir, "turn-bindings.json")
	id := wrapKeyID("limited-config")
	parallelID := wrapKeyID("second-config-same-account")
	expires := time.Now().Add(time.Hour).Unix()
	registry := bindingRegistry{Grants: map[string]bindingGrant{
		"vk":        {PasswordID: id, Provider: "vk", Account: "vk-owner", ExpiresAt: expires},
		"max":       {PasswordID: id, Provider: "max", Account: "max-owner", ExpiresAt: expires},
		"other-max": {PasswordID: parallelID, Provider: "max", Account: "max-owner", ExpiresAt: expires},
	}}
	if err := writeBindingRegistry(workerBindingsFile, registry); err != nil {
		t.Fatal(err)
	}
	limits := workerLimits{
		Accounts: map[string]int{"max-owner": 2},
		Configs:  map[string]map[string]int{id: {"vk": 5}},
	}
	if err := writeWorkerLimits(workerLimitsFile, limits); err != nil {
		t.Fatal(err)
	}
	first, ok1 := acquireRawSession(id)
	if !ok1 {
		t.Fatal("first session refused")
	}
	t.Cleanup(first)
	second, ok2 := acquireRawSession(id)
	if !ok2 {
		t.Fatal("second session refused")
	}
	defer second()
	_, ok3 := acquireRawSession(id)
	if ok3 {
		t.Fatal("the third session must be refused")
	}
	if release, ok := acquireRawSession(parallelID); !ok {
		t.Fatal("another profile sharing the account must have its own slots")
	} else {
		release()
	}
	delete(registry.Grants, "max")
	if err := writeBindingRegistry(workerBindingsFile, registry); err != nil {
		t.Fatal(err)
	}
	if release, ok := acquireRawSession(id); !ok {
		t.Fatal("account cap did not refresh after the binding changed")
	} else {
		release()
	}
}
