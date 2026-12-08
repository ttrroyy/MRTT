// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Cascade exits: each exit is a MRTT tunnel from this server to another VPS
// (mrtt-exit-<id>.service, interface mrtx<id>, its own routing table). The
// server sends every raw-IP client into the table of the exit its config uses.

const (
	exitDirect         = "direct" // a config that always leaves through this server
	exitPriorityConfig = "config" // the config's choice beats the server default
	exitRulePref       = 10600
)

var exitIDPattern = regexp.MustCompile(`^[a-f0-9]{8}$`)

type serverExit struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Host  string `json:"host"`
	Table int    `json:"table"`
}

type exitSettings struct {
	Exits    []serverExit      `json:"exits"`
	Default  string            `json:"default_exit"`
	Priority string            `json:"exit_priority"`
	Configs  map[string]string `json:"configs"` // password ID -> exit ID or "direct"
}

var exitsFile string

func (s exitSettings) table(id string) int {
	for _, exit := range s.Exits {
		if exit.ID == id {
			return exit.Table
		}
	}
	return 0
}

// exitFor picks the exit of one config: the priority decides whether the
// server default or the config's own choice wins when both are set.
func (s exitSettings) exitFor(passwordID string) string {
	own := s.Configs[passwordID]
	if s.Priority == exitPriorityConfig {
		if own != "" {
			return own
		}
		return s.Default
	}
	if s.Default != "" {
		return s.Default
	}
	return own
}

func (s exitSettings) validate() error {
	seen := map[string]bool{}
	tables := map[int]bool{}
	for _, exit := range s.Exits {
		if !exitIDPattern.MatchString(exit.ID) || seen[exit.ID] || exit.Table < 2000 || exit.Table > 2999 ||
			tables[exit.Table] || len(exit.Name) > 128 || len(exit.Host) > 253 {
			return errors.New("invalid exit")
		}
		seen[exit.ID], tables[exit.Table] = true, true
	}
	known := func(id string) bool { return id == "" || id == exitDirect || seen[id] }
	if !known(s.Default) || (s.Priority != "" && s.Priority != exitPriorityConfig) {
		return errors.New("invalid exit settings")
	}
	for _, exit := range s.Configs {
		if !known(exit) {
			return errors.New("config uses an unknown exit")
		}
	}
	return nil
}

func readExitSettings(path string) (exitSettings, error) {
	var settings exitSettings
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return exitSettings{Configs: map[string]string{}}, nil
	}
	if err != nil || len(raw) > 1<<20 || json.Unmarshal(raw, &settings) != nil {
		return settings, errors.New("invalid exits file")
	}
	if settings.Configs == nil {
		settings.Configs = map[string]string{}
	}
	return settings, settings.validate()
}

func writeExitSettings(path string, settings exitSettings) error {
	if err := settings.validate(); err != nil {
		return err
	}
	data, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".exits-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

// manageExits is the app's SSH entry point. Requests on stdin:
//
//	{"op":"get","passwords":[...]}                      settings and each config's exit
//	{"op":"set","exits":[...],"default_exit":"","exit_priority":""}
//	{"op":"config","password":"...","exit":""}          one config's exit ("" follows the server)
func manageExits(path string, input io.Reader) (any, error) {
	var request struct {
		Op        string       `json:"op"`
		Passwords []string     `json:"passwords"`
		Password  string       `json:"password"`
		Exit      string       `json:"exit"`
		Exits     []serverExit `json:"exits"`
		Default   string       `json:"default_exit"`
		Priority  string       `json:"exit_priority"`
	}
	if json.NewDecoder(io.LimitReader(input, 1<<20)).Decode(&request) != nil || len(request.Passwords) > 4096 {
		return nil, errors.New("invalid exits request")
	}
	lock, err := lockServerFile(path + ".lock")
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	settings, err := readExitSettings(path)
	if err != nil {
		return nil, err
	}
	switch request.Op {
	case "get":
		configs := make([]string, len(request.Passwords))
		for i, password := range request.Passwords {
			configs[i] = settings.Configs[wrapKeyID(password)]
		}
		return map[string]any{"exits": settings.Exits, "default_exit": settings.Default,
			"exit_priority": settings.Priority, "configs": configs}, nil
	case "set":
		settings.Exits, settings.Default, settings.Priority = request.Exits, request.Default, request.Priority
		if settings.Exits == nil {
			settings.Exits = []serverExit{}
		}
		for id, exit := range settings.Configs {
			if exit != exitDirect && settings.table(exit) == 0 {
				delete(settings.Configs, id) // the exit was removed: the config follows the server again
			}
		}
	case "config":
		if request.Password == "" || len(request.Password) > 256 {
			return nil, errors.New("invalid config password")
		}
		if request.Exit == "" {
			delete(settings.Configs, wrapKeyID(request.Password))
		} else {
			settings.Configs[wrapKeyID(request.Password)] = request.Exit
		}
	default:
		return nil, errors.New("unknown exits operation")
	}
	if err := writeExitSettings(path, settings); err != nil {
		return nil, err
	}
	return map[string]string{"status": "ok"}, nil
}

// desiredExitRules maps each raw client address to the table of its exit.
func desiredExitRules(settings exitSettings) map[netip.Addr]int {
	rules := map[netip.Addr]int{}
	dbMutex.Lock()
	defer dbMutex.Unlock()
	if db == nil {
		return rules
	}
	for _, device := range db.Devices {
		if device == nil || device.RawIP == "" || device.RawOwnerID == "" {
			continue
		}
		address, err := netip.ParseAddr(device.RawIP)
		table := settings.table(settings.exitFor(device.RawOwnerID))
		if err == nil && table != 0 {
			rules[address] = table
		}
	}
	return rules
}

var exitRuleLine = regexp.MustCompile(`from (\S+) lookup (\d+)`)

func currentExitRules() map[netip.Addr]int {
	rules := map[netip.Addr]int{}
	output, err := exec.Command("ip", "-4", "rule", "show", "pref", fmt.Sprint(exitRulePref)).Output()
	if err != nil {
		return rules
	}
	for _, line := range strings.Split(string(output), "\n") {
		match := exitRuleLine.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		address, err := netip.ParseAddr(match[1])
		var table int
		if _, scanErr := fmt.Sscan(match[2], &table); err == nil && scanErr == nil {
			rules[address] = table
		}
	}
	return rules
}

var exitSyncMu sync.Mutex

func syncExitRules() {
	exitSyncMu.Lock()
	defer exitSyncMu.Unlock()
	if exitsFile == "" {
		return
	}
	settings, err := readExitSettings(exitsFile)
	if err != nil {
		log.Printf("[EXIT] %v", err)
		return
	}
	want, have := desiredExitRules(settings), currentExitRules()
	for address, table := range have {
		if want[address] != table {
			exec.Command("ip", "-4", "rule", "del", "pref", fmt.Sprint(exitRulePref), "from", address.String(), "lookup", fmt.Sprint(table)).Run()
		}
	}
	for address, table := range want {
		if have[address] != table {
			if output, err := exec.Command("ip", "-4", "rule", "add", "pref", fmt.Sprint(exitRulePref),
				"from", address.String(), "lookup", fmt.Sprint(table)).CombinedOutput(); err != nil {
				log.Printf("[EXIT] %s → таблица %d: %v %s", address, table, err, strings.TrimSpace(string(output)))
			}
		}
	}
}

// runExitRules keeps the rules in step with new devices and changed settings.
func runExitRules(configDir string) {
	exitsFile = filepath.Join(configDir, "exits.json")
	for {
		syncExitRules()
		time.Sleep(3 * time.Second)
	}
}
