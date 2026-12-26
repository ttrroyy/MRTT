// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"context"
	"encoding/json"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Cascade exits, outbounds and routing profiles: the same operations on the
// same server files as ServerExits.kt in the app, so both can manage one VPS.

const (
	exitDirect    = "direct"
	exitEntry     = "entry"
	exitBlock     = "block"
	serverBinary  = "/usr/local/bin/mrtt-server"
	defaultProbe  = "https://www.google.com/generate_204"
	warpProbe     = "https://www.cloudflare.com/cdn-cgi/trace"
	warpRegister  = serverBinary + " --warp-masque register"
	warpStageCode = `import json, pathlib, sys
root = pathlib.Path(sys.argv[1])
response = json.loads((root / "warp.json").read_text())
for name, key in [("warp-registration.json", "registration"), ("outbound.json", "outbound")]:
    (root / name).write_text(json.dumps(response[key]))
`
)

type serverExit struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Host     string `json:"host"`
	Table    int    `json:"table"`
	AccessID string `json:"access_id,omitempty"`
	Kind     string `json:"kind,omitempty"` // "" cascade, mrtt, vless, hy2, warp, remote-warp
	RemoteID string `json:"remote_id,omitempty"`
}

// cascade exits have an access record on another VPS of the panel.
func (e serverExit) cascade() bool { return e.Kind == "" || e.Kind == "remote-warp" }

type routingRule struct {
	Selectors []string `json:"selectors"`
	Networks  []string `json:"networks,omitempty"`
	Domains   []string `json:"domains,omitempty"`
	Exit      string   `json:"exit"`
}

type routingProfile struct {
	ID    string        `json:"id"`
	Name  string        `json:"name"`
	Rules []routingRule `json:"rules"`
}

type exitState struct {
	Exits           []serverExit      `json:"exits"`
	Default         string            `json:"default_exit"`
	Configs         []string          `json:"configs"`
	RoutingProfiles *[]routingProfile `json:"routing_profiles"`
	RoutingConfigs  []string          `json:"routing_configs"`
	OutboundVersion int               `json:"outbound_version"`
}

func (s exitState) find(id string) (serverExit, bool) {
	for _, exit := range s.Exits {
		if exit.ID == id {
			return exit, true
		}
	}
	return serverExit{}, false
}

func serverJSON(ctx context.Context, sh shell, command string, request, result any) error {
	data, err := json.Marshal(request)
	if err != nil {
		return err
	}
	output, err := run(ctx, sh, command, data)
	if err != nil {
		return err
	}
	if result != nil && json.Unmarshal([]byte(output), result) != nil {
		return failure(502, "server_error", "Сервер вернул некорректный ответ. Проверьте версию MRTT на VPS")
	}
	return nil
}

func exitsRequest(ctx context.Context, sh shell, request map[string]any, result any) error {
	return serverJSON(ctx, sh, serverBinary+" --exits", request, result)
}

func loadExits(ctx context.Context, sh shell, passwords []string) (exitState, error) {
	if passwords == nil {
		passwords = []string{}
	}
	var state exitState
	err := exitsRequest(ctx, sh, map[string]any{"op": "get", "passwords": passwords}, &state)
	return state, err
}

func setDefaultExit(ctx context.Context, sh shell, state exitState, exit string) error {
	request := map[string]any{"op": "default", "default_exit": exit, "exit_priority": "config"}
	if state.OutboundVersion < 1 {
		request["op"], request["exits"] = "set", state.Exits
	}
	return exitsRequest(ctx, sh, request, nil)
}

func setConfigExits(ctx context.Context, sh shell, passwords []string, exit string) error {
	return exitsRequest(ctx, sh, map[string]any{"op": "configs", "passwords": passwords, "exit": exit}, nil)
}

func exitScript(arguments ...string) (string, error) {
	script, err := asset("cascade-exit.sh")
	if err != nil {
		return "", err
	}
	command := "bash -c " + quoted(string(script)) + " mrtt-exit"
	for _, argument := range arguments {
		command += " " + quoted(argument)
	}
	return command, nil
}

func runExitScript(ctx context.Context, sh shell, timeout time.Duration, arguments ...string) (string, error) {
	script, err := exitScript(arguments...)
	if err != nil {
		return "", err
	}
	return runCommand(ctx, sh, command{script: script, timeout: timeout})
}

var exitTableLine = regexp.MustCompile(`(?m)^EXIT_TABLE (2[0-9]{3})\r?$`)

func activeExitTable(output string) int {
	match := exitTableLine.FindAllStringSubmatch(output, -1)
	if len(match) != 1 || !strings.HasSuffix(strings.TrimSpace(output), "\nactive") {
		return 0
	}
	table, _ := strconv.Atoi(match[0][1])
	return table
}

var exitStagePattern = regexp.MustCompile(`^/etc/\.mrtt-exit\.[A-Za-z0-9]{8}$`)

func newExitStage(ctx context.Context, sh shell) (string, func(), error) {
	stage, err := run(ctx, sh, "umask 077; mktemp -d /etc/.mrtt-exit.XXXXXXXX", nil)
	if err != nil {
		return "", nil, err
	}
	if !exitStagePattern.MatchString(stage) {
		return "", nil, failure(502, "command_failed", "Не удалось создать каталог на VPS")
	}
	return stage, func() {
		run(context.WithoutCancel(ctx), sh, "if [ -s '"+stage+"/warp-registration.json' ]; then "+
			serverBinary+" --warp-masque delete < '"+stage+"/warp-registration.json' || true; fi; rm -rf -- '"+stage+"'", nil)
	}, nil
}

func machineArch(ctx context.Context, sh shell) (string, error) {
	machine, err := run(ctx, sh, "uname -m", nil)
	if err != nil {
		return "", err
	}
	switch machine {
	case "x86_64", "amd64":
		return "amd64", nil
	case "aarch64", "arm64":
		return "arm64", nil
	case "armv7l", "armv8l", "armv7":
		return "armv7", nil
	}
	return "", failure(422, "bad_arch", "Архитектура VPS не поддерживается: "+shorten(machine, 64))
}

func uploadFile(ctx context.Context, sh shell, path, mode string, data []byte) error {
	_, err := runCommand(ctx, sh, command{stdin: data, timeout: 5 * time.Minute, script: "umask 077; cat > " + quoted(path) +
		" && chmod " + mode + " -- " + quoted(path) + ` && test "$(wc -c < ` + quoted(path) + `)" -eq ` + strconv.Itoa(len(data))})
	return err
}

func stageCascadeClient(ctx context.Context, sh shell) (string, func(), error) {
	arch, err := machineArch(ctx, sh)
	if err != nil {
		return "", nil, err
	}
	client, err := asset("cascade-linux-" + arch)
	if err != nil {
		return "", nil, err
	}
	stage, clean, err := newExitStage(ctx, sh)
	if err != nil {
		return "", nil, err
	}
	if err := uploadFile(ctx, sh, stage+"/client", "700", client); err != nil {
		clean()
		return "", nil, err
	}
	return stage, clean, nil
}

func routeID(entry managedServer, host, remote string) string {
	route := strings.ToLower(hostOf(entry.Host)) + "\n" + strings.ToLower(host)
	if remote != "" {
		route += "\n" + remote
	}
	return digestHex(route)
}

var plainHost = regexp.MustCompile(`^[A-Za-z0-9.-]{1,253}$`)

// addCascade connects entry to target: an access record on the exit VPS and a
// MRTT client on the entry one. remote is a WARP outbound of the exit VPS.
func (p *panel) addCascade(ctx context.Context, entry, target managedServer, remote *serverExit) (string, error) {
	host := hostOf(target.Host)
	if !plainHost.MatchString(host) {
		return "", failure(422, "bad_host", "Выход по IPv6 не поддерживается")
	}
	if sameHost(entry.Host, target.Host) {
		return "", failure(400, "same_server", "Выход должен быть на другом VPS")
	}
	remoteID := ""
	if remote != nil {
		remoteID = remote.ID
	}
	route := routeID(entry, host, remoteID)
	id := route[:8]
	sh, err := p.shell(ctx, entry)
	if err != nil {
		return "", err
	}
	defer sh.Close()
	state, err := loadExits(ctx, sh, nil)
	if err != nil {
		return "", err
	}
	if remote != nil && state.OutboundVersion < 1 {
		return "", failure(409, "server_outdated", "Обновите MRTT на входном VPS для удалённого WARP")
	}
	if existing, ok := state.find(id); ok {
		if !sameHost(existing.Host, host) || existing.RemoteID != remoteID {
			return "", failure(409, "exit_id_taken", "Этот ID выхода уже занят")
		}
		return id, nil
	}

	label := "MRTT cascade " + route[:32]
	entries, err := p.passwords(ctx, target)
	if err != nil {
		return "", err
	}
	password := ""
	for _, access := range entries {
		if access.Label == label {
			if password != "" {
				return "", failure(409, "cascade_access", "Для этого выхода найдено несколько записей доступа")
			}
			password = access.Password
		}
	}
	if password == "" {
		access, err := p.createPassword(ctx, target, label, 365, 1)
		if err != nil {
			return "", err
		}
		password = access.Password
	}
	accessID := digestHex(password)
	err = func() error {
		if remote != nil {
			targetShell, err := p.shell(ctx, target)
			if err != nil {
				return err
			}
			err = setConfigExits(ctx, targetShell, []string{password}, remote.ID)
			targetShell.Close()
			if err != nil {
				return err
			}
		}
		table, err := installCascadeClient(ctx, sh, id, route, net.JoinHostPort(host, strconv.Itoa(target.Port)), []byte(password))
		if err != nil {
			return err
		}
		if legacy, err := asset("cascade-deploy.sh"); err != nil {
			return err
		} else if _, err := runCommand(ctx, sh, command{timeout: 2 * time.Minute,
			script: "if [ -f /etc/systemd/system/mrtt-cascade.service ]; then bash -c " + quoted(string(legacy)) + " mrtt-cascade remove; fi"}); err != nil {
			return err
		}
		exit := serverExit{ID: id, Name: shorten(target.title(), 64), Host: host, Table: table, AccessID: accessID}
		if remote != nil {
			name := target.Name
			if name == "" {
				name = "VPS"
			}
			exit.Name, exit.Kind, exit.RemoteID = shorten("WARP MASQUE · "+name, 64), "remote-warp", remote.ID
		}
		return exitsRequest(ctx, sh, map[string]any{"op": "upsert", "record": exit}, nil)
	}()
	if err == nil {
		return id, nil
	}
	// The reply may be lost after the change was made: look before undoing it.
	undo := context.WithoutCancel(ctx)
	fresh, dialErr := p.shell(undo, entry)
	if dialErr != nil {
		return "", failure(502, "exit_unknown", "Состояние выхода не подтверждено. Повторите добавление того же VPS")
	}
	defer fresh.Close()
	current, stateErr := loadExits(undo, fresh, nil)
	if stateErr != nil {
		return "", failure(502, "exit_unknown", "Состояние выхода не подтверждено. Повторите добавление того же VPS")
	}
	if existing, ok := current.find(id); ok && existing.AccessID == accessID {
		return id, nil
	}
	if _, removeErr := runExitScript(undo, fresh, time.Minute, "remove", id); removeErr == nil {
		p.revokeExitAccess(undo, target, accessID)
	}
	return "", err
}

func installCascadeClient(ctx context.Context, sh shell, id, route, peer string, password []byte) (int, error) {
	stage, clean, err := stageCascadeClient(ctx, sh)
	if err != nil {
		return 0, err
	}
	defer clean()
	if password == nil { // an update keeps the access record
		_, err = run(ctx, sh, "umask 077; install -m 600 /etc/mrtt-exit/"+id+"/password '"+stage+"/password'", nil)
	} else {
		err = uploadFile(ctx, sh, stage+"/password", "600", password)
	}
	if err != nil {
		return 0, err
	}
	output, err := runExitScript(ctx, sh, 2*time.Minute, "install", id, stage, peer, "mrtt-exit-"+route[:32])
	if err != nil && strings.HasSuffix(output, "blocked") {
		return 0, failure(502, "exit_blocked", "Выход не поднялся. Проверьте порт MRTT на выходном VPS")
	}
	if err != nil {
		return 0, err
	}
	table := activeExitTable(output)
	if table == 0 {
		return 0, failure(502, "exit_blocked", "Выход не настроился")
	}
	return table, nil
}

func (p *panel) updateCascade(ctx context.Context, entry, target managedServer, exit serverExit) error {
	route := routeID(entry, hostOf(target.Host), exit.RemoteID)
	if !exit.cascade() || exit.ID != route[:8] {
		return failure(409, "exit_address", "Выход создан для другого адреса входного сервера. Удалите его и добавьте заново")
	}
	sh, err := p.shell(ctx, entry)
	if err != nil {
		return err
	}
	defer sh.Close()
	table, err := installCascadeClient(ctx, sh, exit.ID, route, net.JoinHostPort(hostOf(target.Host), strconv.Itoa(target.Port)), nil)
	if err == nil && table != exit.Table {
		return failure(502, "exit_blocked", "Каскад не поднялся. Проверьте порт MRTT на выходном VPS")
	}
	return err
}

func (p *panel) revokeExitAccess(ctx context.Context, target managedServer, accessID string) error {
	entries, err := p.passwords(ctx, target)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if digestHex(entry.Password) == accessID {
			return p.deletePassword(ctx, target, entry.Password)
		}
	}
	return nil
}

var accessIDPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

func (p *panel) removeExit(ctx context.Context, entry managedServer, exit serverExit) error {
	var target managedServer
	if exit.cascade() {
		servers, err := p.store.servers()
		if err != nil {
			return err
		}
		index := slices.IndexFunc(servers, func(s managedServer) bool { return sameHost(s.Host, exit.Host) })
		if index < 0 {
			return failure(409, "exit_server_missing", "Добавьте выходной VPS в список серверов для отзыва доступа")
		}
		target = servers[index]
	}
	sh, err := p.shell(ctx, entry)
	if err != nil {
		return err
	}
	defer sh.Close()
	if exit.cascade() && exit.AccessID == "" {
		exit.AccessID, err = runExitScript(ctx, sh, time.Minute, "credential", exit.ID)
		if err != nil {
			return err
		}
		if !accessIDPattern.MatchString(exit.AccessID) {
			return failure(502, "cascade_access", "Не удалось определить доступ старого выхода")
		}
		if err := exitsRequest(ctx, sh, map[string]any{"op": "upsert", "record": exit}, nil); err != nil {
			return err
		}
	}
	if _, err := runExitScript(ctx, sh, time.Minute, "quiesce", exit.ID); err != nil {
		return err
	}
	if exit.cascade() {
		if err := p.revokeExitAccess(ctx, target, exit.AccessID); err != nil {
			return err
		}
		if _, err := runExitScript(ctx, sh, time.Minute, "remove", exit.ID); err != nil {
			return err
		}
		return exitsRequest(ctx, sh, map[string]any{"op": "remove", "exit": exit.ID}, nil)
	}
	if err := exitsRequest(ctx, sh, map[string]any{"op": "remove", "exit": exit.ID}, nil); err != nil {
		return err
	}
	_, err = runExitScript(ctx, sh, time.Minute, "remove", exit.ID)
	return err
}

// removeOutbound also removes the exits of other servers that lead to this WARP.
func (p *panel) removeOutbound(ctx context.Context, entry managedServer, exit serverExit) error {
	if exit.Kind == "warp" {
		servers, err := p.store.servers()
		if err != nil {
			return err
		}
		for _, other := range servers {
			if other.ID == entry.ID || !other.installed() {
				continue
			}
			state, err := p.exits(ctx, other)
			if err != nil {
				return err
			}
			for _, use := range state.Exits {
				if use.Kind == "remote-warp" && use.RemoteID == exit.ID && sameHost(use.Host, entry.Host) {
					if err := p.removeExit(ctx, other, use); err != nil {
						return err
					}
				}
			}
		}
	}
	return p.removeExit(ctx, entry, exit)
}

func (p *panel) exits(ctx context.Context, server managedServer) (exitState, error) {
	sh, err := p.shell(ctx, server)
	if err != nil {
		return exitState{}, err
	}
	defer sh.Close()
	return loadExits(ctx, sh, nil)
}

// installOutbound adds an outbound from a link; an empty link registers WARP.
func (p *panel) installOutbound(ctx context.Context, entry managedServer, link string) (string, error) {
	sh, err := p.shell(ctx, entry)
	if err != nil {
		return "", err
	}
	defer sh.Close()
	state, err := loadExits(ctx, sh, nil)
	if err != nil {
		return "", err
	}
	if state.OutboundVersion < 1 {
		return "", failure(409, "server_outdated", "Обновите MRTT на VPS перед установкой исходящего")
	}
	exit := serverExit{Kind: "warp", Name: "WARP MASQUE", Host: hostOf(entry.Host)}
	seed := "mrtt-warp-masque"
	var profile importedProfile
	var outbound []byte
	link = strings.TrimSpace(link)
	switch {
	case link == "":
	case len(link) > 7 && strings.EqualFold(link[:7], "mrtt://"):
		if profile, err = parseProfileLink(link); err != nil {
			return "", err
		}
		if !plainHost.MatchString(profile.Host) {
			return "", failure(422, "bad_link", "Выход MRTT требует IPv4 или доменного имени")
		}
		if sameHost(profile.Host, entry.Host) {
			return "", failure(422, "bad_link", "Выберите удалённый VPS MRTT")
		}
		if profile.Password == "" {
			return "", failure(422, "bad_link", "В ссылке MRTT отсутствует пароль конфига")
		}
		exit.Kind, exit.Name, exit.Host = "mrtt", shorten(profile.Name, 64), profile.Host
		seed = "mrtt-link\n" + entry.ID + "\n" + profile.Peer + "\n" + profile.Password
	default:
		parsed, err := parseXrayLink(link)
		if err != nil {
			return "", err
		}
		if outbound, err = json.Marshal(parsed.Outbound); err != nil {
			return "", err
		}
		exit.Kind, exit.Name, exit.Host, seed = parsed.Kind, parsed.Name, parsed.Host, string(outbound)
	}
	route := digestHex(seed)
	exit.ID = route[:8]
	existing, known := state.find(exit.ID)
	if known && (existing.Kind != exit.Kind || existing.Host != exit.Host) {
		return "", failure(409, "exit_id_taken", "ID исходящего уже занят")
	}

	if exit.Kind == "mrtt" {
		exit.Table, err = installCascadeClient(ctx, sh, exit.ID, route, profile.Peer, []byte(profile.Password))
	} else {
		exit.Table, err = installXray(ctx, sh, exit.ID, outbound)
	}
	if err != nil {
		return "", err
	}
	if err := exitsRequest(ctx, sh, map[string]any{"op": "upsert", "record": exit}, nil); err != nil {
		undo := context.WithoutCancel(ctx)
		if current, stateErr := loadExits(undo, sh, nil); stateErr == nil && !known {
			if _, registered := current.find(exit.ID); !registered {
				runExitScript(undo, sh, time.Minute, "remove", exit.ID)
			}
		}
		return "", err
	}
	return exit.ID, nil
}

func installXray(ctx context.Context, sh shell, id string, outbound []byte) (int, error) {
	stage, clean, err := newExitStage(ctx, sh)
	if err != nil {
		return 0, err
	}
	defer clean()
	probe := ""
	if outbound == nil {
		probe = warpProbe
		tools, err := exitScript("tools", id)
		if err != nil {
			return 0, err
		}
		if _, err := runCommand(ctx, sh, command{timeout: 3 * time.Minute, script: "umask 077; " + tools + " && " + warpRegister +
			" > '" + stage + "/warp.json' && python3 -c " + quoted(warpStageCode) + " '" + stage + "'"}); err != nil {
			return 0, err
		}
	} else if err := uploadFile(ctx, sh, stage+"/outbound.json", "600", outbound); err != nil {
		return 0, err
	}
	output, err := runExitScript(ctx, sh, 4*time.Minute, "install-xray", id, stage, probe)
	if err != nil {
		if strings.HasSuffix(output, "blocked") {
			return 0, failure(502, "exit_blocked", "Исходящее не запустилось")
		}
		return 0, err
	}
	table := activeExitTable(output)
	if table == 0 {
		return 0, failure(502, "exit_blocked", "Исходящее не запустилось")
	}
	return table, nil
}

func validProbe(address string) (string, error) {
	if address == "" {
		return defaultProbe, nil
	}
	parsed, err := url.Parse(strings.TrimSpace(address))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" ||
		parsed.User != nil || parsed.Fragment != "" || len(address) > 2048 {
		return "", failure(400, "bad_url", "Некорректный адрес проверки")
	}
	return parsed.String(), nil
}

func (p *panel) pingExit(ctx context.Context, entry managedServer, id, address string) (int, error) {
	target, err := validProbe(address)
	if err != nil {
		return 0, err
	}
	sh, err := p.shell(ctx, entry)
	if err != nil {
		return 0, err
	}
	defer sh.Close()
	output, err := runExitScript(ctx, sh, 30*time.Second, "ping", id, target)
	seconds, parseErr := strconv.ParseFloat(strings.ReplaceAll(output, ",", "."), 64)
	if err != nil || parseErr != nil {
		return 0, failure(502, "no_answer", "Нет ответа")
	}
	return int(math.Round(seconds * 1000)), nil
}

type routeOption struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	ServerID string `json:"server_id,omitempty"`
}

// routeTargets lists what can be used as an exit but is not one yet: other
// servers of the panel ("node:<server>") and their WARP ("warp:<server>:<exit>").
func (p *panel) routeTargets(ctx context.Context, entry managedServer, state exitState, withWarps bool) ([]routeOption, error) {
	servers, err := p.store.servers()
	if err != nil {
		return nil, err
	}
	options := []routeOption{}
	var others []managedServer
	for _, server := range servers {
		if server.ID == entry.ID || !server.installed() || sameHost(server.Host, entry.Host) {
			continue
		}
		others = append(others, server)
		if !slices.ContainsFunc(state.Exits, func(e serverExit) bool { return e.Kind == "" && sameHost(e.Host, server.Host) }) {
			options = append(options, routeOption{"node:" + server.ID, nodeLabel(server), server.ID})
		}
	}
	if !withWarps {
		return options, nil
	}
	warps := make([][]routeOption, len(others))
	parallel(len(others), func(i int) {
		remote, err := p.exits(ctx, others[i])
		if err != nil {
			return // an unreachable server only hides its WARP
		}
		for _, warp := range remote.Exits {
			if warp.Kind == "warp" && !slices.ContainsFunc(state.Exits, func(e serverExit) bool {
				return e.RemoteID == warp.ID && sameHost(e.Host, others[i].Host)
			}) {
				warps[i] = append(warps[i], routeOption{"warp:" + others[i].ID + ":" + warp.ID,
					"WARP MASQUE · " + nodeLabel(others[i]), others[i].ID})
			}
		}
	})
	for _, found := range warps {
		options = append(options, found...)
	}
	return options, nil
}

func nodeLabel(server managedServer) string {
	name := server.Name
	if name == "" {
		name = "VPS"
	}
	return name + " [" + hostOf(server.Host) + "]"
}

// resolveExit turns "node:…" and "warp:…" into an exit of this server, adding it when needed.
func (p *panel) resolveExit(ctx context.Context, entry managedServer, choice string) (string, error) {
	kind, rest, found := strings.Cut(choice, ":")
	if !found {
		return choice, nil
	}
	serverID, warpID, _ := strings.Cut(rest, ":")
	target, err := p.store.server(serverID)
	if err != nil {
		return "", err
	}
	switch kind {
	case "node":
		return p.addCascade(ctx, entry, target, nil)
	case "warp":
		state, err := p.exits(ctx, target)
		if err != nil {
			return "", err
		}
		warp, ok := state.find(warpID)
		if !ok || warp.Kind != "warp" {
			return "", failure(404, "exit_not_found", "На выбранном VPS нет такого WARP")
		}
		return p.addCascade(ctx, entry, target, &warp)
	}
	return "", failure(400, "bad_exit", "Неизвестный выход")
}

func (p *panel) saveRouting(ctx context.Context, entry managedServer, profile routingProfile) error {
	if strings.TrimSpace(profile.Name) == "" || len(profile.Name) > 64 {
		return failure(400, "bad_request", "Название профиля: до 64 байт")
	}
	if len(profile.Rules) > 64 {
		return failure(400, "bad_request", "Не больше 64 правил в профиле")
	}
	rules := make([]routingRule, len(profile.Rules))
	for i, rule := range profile.Rules {
		compiled, err := p.compileRule(ctx, rule.Selectors)
		if err != nil {
			return err
		}
		compiled.Exit = rule.Exit
		rules[i] = compiled
	}
	resolved := map[string]string{}
	for i := range rules {
		choice := rules[i].Exit
		if choice == "" {
			choice = exitDirect
		}
		if _, ok := resolved[choice]; !ok {
			exit, err := p.resolveExit(ctx, entry, choice)
			if err != nil {
				return err
			}
			resolved[choice] = exit
		}
		rules[i].Exit = resolved[choice]
	}
	sh, err := p.shell(ctx, entry)
	if err != nil {
		return err
	}
	defer sh.Close()
	profile.Name, profile.Rules = strings.TrimSpace(profile.Name), rules
	return exitsRequest(ctx, sh, map[string]any{"op": "routing-save", "routing": profile}, nil)
}

// cleanServer removes what other servers keep about a server leaving the panel.
func (p *panel) cleanServer(ctx context.Context, deleted managedServer) error {
	servers, err := p.store.servers()
	if err != nil {
		return err
	}
	if !deleted.installed() {
		return nil
	}
	servers = slices.DeleteFunc(servers, func(s managedServer) bool { return !s.installed() })
	states := make([]exitState, len(servers))
	failures := make([]error, len(servers))
	parallel(len(servers), func(i int) { states[i], failures[i] = p.exits(ctx, servers[i]) })
	for i, entry := range servers {
		if failures[i] != nil {
			return failure(502, "cleanup_failed", entry.title()+": "+failures[i].Error())
		}
	}
	for i, entry := range servers {
		for _, exit := range states[i].Exits {
			if entry.ID != deleted.ID && !sameHost(exit.Host, deleted.Host) {
				continue
			}
			// An exit to a VPS outside the panel has no access record to revoke here.
			if entry.ID == deleted.ID && exit.cascade() &&
				!slices.ContainsFunc(servers, func(s managedServer) bool { return sameHost(s.Host, exit.Host) }) {
				continue
			}
			if err := p.removeExit(ctx, entry, exit); err != nil {
				return failure(502, "cleanup_failed", entry.title()+": "+err.Error())
			}
		}
	}
	return p.removeServerSubscriptions(ctx, deleted, servers)
}

type localProxyProfile struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
}

func (p *panel) localProxy(ctx context.Context, server managedServer, path string, body any) (json.RawMessage, error) {
	method := http.MethodPost
	if body == nil {
		method = http.MethodGet
	}
	var reply json.RawMessage
	err := p.admin(ctx, server, method, "/admin/local-proxy"+path, body, &reply)
	return reply, err
}
