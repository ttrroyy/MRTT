// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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
	exitRulePref       = "10600"
	exitGuardPref      = "10601"
	exitRuleProtocol   = "242"
)

var exitIDPattern = regexp.MustCompile(`^[a-f0-9]{8}$`)
var exitAccessIDPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

type serverExit struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Host     string `json:"host"`
	Table    int    `json:"table"`
	AccessID string `json:"access_id,omitempty"`
	Kind     string `json:"kind,omitempty"`
	RemoteID string `json:"remote_id,omitempty"`
}

type exitSettings struct {
	Exits           []serverExit         `json:"exits"`
	Default         string               `json:"default_exit"`
	Priority        string               `json:"exit_priority"`
	Configs         map[string]string    `json:"configs"`
	RoutingProfiles []nodeRoutingProfile `json:"routing_profiles,omitempty"`
	RoutingConfigs  map[string]string    `json:"routing_configs,omitempty"` // password ID -> exit ID or "direct"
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

// A subscription member inherits its source route unless it has an explicit exit.
func (s exitSettings) exitFor(passwordID, sourceID string) string {
	if own := s.Configs[passwordID]; own != "" {
		return own
	}
	if source := s.Configs[sourceID]; source != "" {
		return source
	}
	return s.Default
}

func (s exitSettings) validate() error {
	seen := map[string]bool{}
	tables := map[int]bool{}
	for _, exit := range s.Exits {
		if !exitIDPattern.MatchString(exit.ID) || seen[exit.ID] || exit.Table < 2000 || exit.Table > 2999 ||
			tables[exit.Table] || len(exit.Name) > 128 || len(exit.Host) > 253 ||
			!slices.Contains([]string{"", "mrtt", "warp", "vless", "hy2", "remote-warp"}, exit.Kind) ||
			(exit.Kind == "remote-warp" && (!exitIDPattern.MatchString(exit.RemoteID) || exit.AccessID == "")) ||
			(exit.Kind != "remote-warp" && exit.RemoteID != "") ||
			(exit.Kind != "" && exit.Kind != "remote-warp" && exit.AccessID != "") ||
			(exit.AccessID != "" && !exitAccessIDPattern.MatchString(exit.AccessID)) {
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
	return s.validateRouting()
}

func readExitSettings(path string) (exitSettings, error) {
	var settings exitSettings
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return exitSettings{Configs: map[string]string{}, RoutingConfigs: map[string]string{}}, nil
	}
	if err != nil || len(raw) > 2<<20 || json.Unmarshal(raw, &settings) != nil {
		return settings, errors.New("invalid exits file")
	}
	if settings.Configs == nil {
		settings.Configs = map[string]string{}
	}
	if settings.RoutingConfigs == nil {
		settings.RoutingConfigs = map[string]string{}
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
	if len(data) > 2<<20 {
		return errors.New("routing configuration is too large")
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
//	{"op":"upsert","record":{...}}                      insert or retry one exit
//	{"op":"remove","exit":"..."}                        remove one exit and its assignments
func manageExits(path string, input io.Reader) (any, error) {
	var request struct {
		Op        string             `json:"op"`
		Passwords []string           `json:"passwords"`
		Password  string             `json:"password"`
		Exit      string             `json:"exit"`
		Exits     []serverExit       `json:"exits"`
		Default   string             `json:"default_exit"`
		Priority  string             `json:"exit_priority"`
		Record    serverExit         `json:"record"`
		Routing   nodeRoutingProfile `json:"routing"`
		ProfileID string             `json:"routing_id"`
	}
	if json.NewDecoder(io.LimitReader(input, 2<<20)).Decode(&request) != nil || len(request.Passwords) > 4096 {
		return nil, errors.New("invalid exits request")
	}
	lock, err := lockServerFileWait(path+".lock", 5*time.Second)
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
		routes := make([]string, len(request.Passwords))
		for i, password := range request.Passwords {
			routes[i] = settings.RoutingConfigs[wrapKeyID(password)]
			configs[i] = settings.Configs[wrapKeyID(password)]
		}
		profiles := make([]nodeRoutingProfile, 0, len(settings.RoutingProfiles))
		for _, profile := range settings.RoutingProfiles {
			rules := make([]nodeRoute, 0, len(profile.Rules))
			for _, rule := range profile.Rules {
				rules = append(rules, nodeRoute{Selectors: rule.Selectors, Exit: rule.Exit})
			}
			profiles = append(profiles, nodeRoutingProfile{ID: profile.ID, Name: profile.Name, Rules: rules})
		}
		return map[string]any{"exits": settings.Exits, "default_exit": settings.Default,
			"exit_priority": settings.Priority, "configs": configs,
			"routing_profiles": profiles, "routing_configs": routes, "outbound_version": 1}, nil
	case "default":
		settings.Default, settings.Priority = request.Default, request.Priority
	case "set":
		previousExits := settings.Exits
		settings.Exits, settings.Default, settings.Priority = request.Exits, request.Default, request.Priority
		for _, previous := range previousExits {
			if settings.table(previous.ID) == 0 {
				settings.resetRoutingExit(previous.ID)
			}
		}
		if settings.Exits == nil {
			settings.Exits = []serverExit{}
		}
		for id, exit := range settings.Configs {
			if exit != exitDirect && settings.table(exit) == 0 {
				delete(settings.Configs, id) // the exit was removed: the config follows the server again
			}
		}
	case "upsert":
		replaced := false
		for i, entry := range settings.Exits {
			if entry.ID == request.Record.ID {
				if entry.Host != request.Record.Host || entry.Table != request.Record.Table ||
					entry.Kind != request.Record.Kind || entry.RemoteID != request.Record.RemoteID {
					return nil, errors.New("exit ID already belongs to another route")
				}
				if entry.AccessID != "" && entry.AccessID != request.Record.AccessID {
					return nil, errors.New("exit already has a different access record")
				}
				settings.Exits[i] = request.Record
				replaced = true
			}
		}
		if !replaced {
			settings.Exits = append(settings.Exits, request.Record)
		}
	case "remove":
		if !exitIDPattern.MatchString(request.Exit) {
			return nil, errors.New("invalid exit ID")
		}
		for i, entry := range settings.Exits {
			if entry.ID == request.Exit {
				settings.Exits = append(settings.Exits[:i], settings.Exits[i+1:]...)
				break
			}
		}
		settings.resetRoutingExit(request.Exit)
		if settings.Default == request.Exit {
			settings.Default = ""
		}
		for id, exit := range settings.Configs {
			if exit == request.Exit {
				delete(settings.Configs, id)
			}
		}
	case "routing-save":
		for _, route := range request.Routing.Rules {
			if settings.table(route.Exit) != 0 {
				if err := enableCascadeReturnMark(route.Exit); err != nil {
					return nil, err
				}
			}
		}
		found := false
		for i, profile := range settings.RoutingProfiles {
			if profile.ID == request.Routing.ID {
				settings.RoutingProfiles[i] = request.Routing
				found = true
				break
			}
		}
		if !found {
			settings.RoutingProfiles = append(settings.RoutingProfiles, request.Routing)
		}
	case "routing-delete":
		settings.RoutingProfiles = slices.DeleteFunc(settings.RoutingProfiles, func(profile nodeRoutingProfile) bool {
			return profile.ID == request.ProfileID
		})
		for owner, profile := range settings.RoutingConfigs {
			if profile == request.ProfileID {
				delete(settings.RoutingConfigs, owner)
			}
		}
	case "routing-config":
		if request.Password == "" || len(request.Password) > 256 {
			return nil, errors.New("invalid config password")
		}
		owner := wrapKeyID(request.Password)
		if request.ProfileID == "" {
			delete(settings.RoutingConfigs, owner)
		} else {
			settings.RoutingConfigs[owner] = request.ProfileID
		}
	case "config", "configs":
		passwords := request.Passwords
		if request.Op == "config" {
			passwords = []string{request.Password}
		}
		if len(passwords) == 0 {
			return nil, errors.New("no configs selected")
		}
		for _, password := range passwords {
			if password == "" || len(password) > 256 {
				return nil, errors.New("invalid config password")
			}
			key := wrapKeyID(password)
			if request.Exit == "" {
				delete(settings.Configs, key)
			} else {
				settings.Configs[key] = request.Exit
			}
		}
	default:
		return nil, errors.New("unknown exits operation")
	}
	if err := writeExitSettings(path, settings); err != nil {
		return nil, err
	}
	return map[string]string{"status": "ok"}, nil
}

var (
	exitSyncMu  sync.RWMutex
	exitAllowed = map[netip.Addr]string{} // address -> owner ID of the last verified route
)

// readSourceRules only considers an exact source match inside the MRTT
// subnet. Extra selectors belong to other policy routing rules.
func readSourceRules(priority, action string) (map[netip.Addr][]string, error) {
	out, err := runCmd("ip", "-N", "-4", "rule", "show", "pref", priority)
	if err != nil {
		return nil, fmt.Errorf("ip rule show: %w (%s)", err, out)
	}
	rules := map[netip.Addr][]string{}
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 || fields[0] != priority+":" || fields[1] != "from" || fields[3] != action {
			continue
		}
		address, err := netip.ParseAddr(strings.TrimSuffix(fields[2], "/32"))
		if err != nil || !isRawClientIP(address.String()) {
			continue
		}
		if action == "lookup" && (len(fields) == 5 || len(fields) == 7 && fields[5] == "proto" && fields[6] == exitRuleProtocol) {
			var table int
			if _, err := fmt.Sscan(fields[4], &table); err == nil && table >= 2000 && table <= 2999 {
				rules[address] = append(rules[address], fields[4])
			}
		} else if action == "7" && len(fields) == 6 && fields[4] == "proto" && fields[5] == exitRuleProtocol {
			rules[address] = append(rules[address], action)
		}
	}
	return rules, nil
}

func updateExitRule(operation, priority string, address netip.Addr, action ...string) error {
	args := append([]string{"-4", "rule", operation, "pref", priority, "from", address.String()}, action...)
	out, err := runCmd("ip", args...)
	if err != nil {
		return fmt.Errorf("%s: %w (%s)", address, err, out)
	}
	return nil
}

func syncExitRules() {
	exitSyncMu.Lock()
	defer exitSyncMu.Unlock()
	exitAllowed = map[netip.Addr]string{}
	settings, err := readExitSettings(exitsFile)
	if err != nil {
		log.Printf("[EXIT] %v", err)
		return
	}
	have, err := readSourceRules(exitRulePref, "lookup")
	if err != nil {
		log.Printf("[EXIT] %v", err)
		return
	}
	guards, err := readSourceRules(exitGuardPref, "7")
	if err != nil {
		log.Printf("[EXIT] %v", err)
		return
	}
	owners := map[netip.Addr]string{}
	sourcesByOwner := map[string]string{}
	dbMutex.Lock()
	for password, entry := range db.Passwords {
		if entry != nil && entry.SubscriptionSource != "" && db.Passwords[entry.SubscriptionSource] != nil {
			sourcesByOwner[wrapKeyID(password)] = wrapKeyID(entry.SubscriptionSource)
		}
	}
	for _, device := range db.Devices {
		if device == nil || device.RawOwnerID == "" {
			continue
		}
		if address, err := netip.ParseAddr(device.RawIP); err == nil {
			owners[address] = device.RawOwnerID
		}
	}
	dbMutex.Unlock()
	for address := range have {
		if _, ok := owners[address]; !ok {
			owners[address] = ""
		}
	}
	for address := range guards {
		if _, ok := owners[address]; !ok {
			owners[address] = ""
		}
	}
	var sources []string
	sourceProfiles := make(map[netip.Addr]string)
	for address, owner := range owners {
		if owner != "" {
			profile := settings.RoutingConfigs[owner]
			if profile == "" {
				profile = settings.RoutingConfigs[sourcesByOwner[owner]]
			}
			if profile != "" {
				sourceProfiles[address] = profile
			}
		}
		if owner != "" && settings.table(settings.exitFor(owner, sourcesByOwner[owner])) != 0 {
			sources = append(sources, address.String())
		}
	}
	nodeErr := nodeRoutes.apply(settings, sourceProfiles)
	if nodeErr != nil {
		log.Printf("[ROUTING] %v", nodeErr)
	}
	slices.Sort(sources)
	if err := localProxyRuntime.setCascadeSources(sources); err != nil {
		log.Printf("[EXIT] %v", err)
		return
	}
	for address, owner := range owners {
		table := settings.table(settings.exitFor(owner, sourcesByOwner[owner]))
		if owner == "" {
			table = 0
		}
		if err := reconcileExitRoute(address, table, have[address], len(guards[address]) != 0); err != nil {
			log.Printf("[EXIT] Маршрут %s заблокирован: %v", address, err)
			continue
		}
		if owner != "" && (nodeErr == nil || sourceProfiles[address] == "") {
			exitAllowed[address] = owner
		}
	}
}

func reconcileExitRoute(address netip.Addr, table int, existing []string, guarded bool) error {
	if table != 0 && !guarded {
		if err := updateExitRule("add", exitGuardPref, address, "unreachable", "protocol", exitRuleProtocol); err != nil {
			return err
		}
	}
	wanted := fmt.Sprint(table)
	found := false
	for _, old := range existing {
		if old == wanted && !found {
			found = true
			continue
		}
		if err := updateExitRule("del", exitRulePref, address, "lookup", old); err != nil {
			return err
		}
	}
	if table != 0 && !found {
		return updateExitRule("add", exitRulePref, address, "lookup", wanted, "protocol", exitRuleProtocol)
	}
	if table == 0 && guarded {
		return updateExitRule("del", exitGuardPref, address, "unreachable", "protocol", exitRuleProtocol)
	}
	return nil
}

// Packet submission shares the synchronization lock so a route cannot be
// switched between the check and writing into the kernel.
func (r *rawRouter) writeRoutedUplink(packet []byte, address netip.Addr, owner string) (bool, error) {
	if exitsFile == "" {
		return true, r.writeUplink(packet)
	}
	exitSyncMu.RLock()
	defer exitSyncMu.RUnlock()
	if exitAllowed[address] != owner {
		return false, nil
	}
	nodeRoutes.observeDNS(packet, false)
	return true, r.writeUplink(packet)
}

func runExitRules(ctx context.Context) {
	ticks := time.NewTicker(3 * time.Second)
	defer ticks.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks.C:
			syncExitRules()
		}
	}
}
