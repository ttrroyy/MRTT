// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

// fakeVPS answers like mrtt-server: its HTTPS API and its root commands.
type fakeVPS struct {
	mu          sync.Mutex
	server      *httptest.Server
	token, pin  string
	port        int
	passwords   []*adminPassword
	subs        map[string]*fragment
	accounts    map[string]string
	bindings    map[string]map[string]string
	providers   map[string]string
	exits       exitState
	configExits map[string]string
	routing     map[string]string
	proxies     []localProxyProfile
	activeProxy string
	commands    []string
	hostKey     string // set: refuse until it is confirmed
	installFail bool
}

func newFakeVPS(t testing.TB, host string) *fakeVPS {
	v := &fakeVPS{token: randomHex(32), subs: map[string]*fragment{}, accounts: map[string]string{}, bindings: map[string]map[string]string{},
		providers: map[string]string{}, configExits: map[string]string{}, routing: map[string]string{}}
	v.exits = exitState{Exits: []serverExit{}, RoutingProfiles: &[]routingProfile{}, OutboundVersion: 1}
	listener, err := net.Listen("tcp", host+":0")
	if err != nil {
		t.Fatal(err)
	}
	v.server = httptest.NewUnstartedServer(http.HandlerFunc(v.serve))
	v.server.Listener.Close()
	v.server.Listener = listener
	v.server.StartTLS()
	t.Cleanup(v.server.Close)
	digest := sha256.Sum256(v.server.Certificate().Raw)
	v.pin = "sha256/" + base64.StdEncoding.EncodeToString(digest[:])
	v.port = v.server.Listener.Addr().(*net.TCPAddr).Port
	return v
}

func (v *fakeVPS) find(password string) *adminPassword {
	for _, entry := range v.passwords {
		if entry.Password == password {
			return entry
		}
	}
	return nil
}

func (v *fakeVPS) subscriptions() []fragment {
	list := []fragment{}
	for _, sub := range v.subs {
		list = append(list, *sub)
	}
	return list
}

func (v *fakeVPS) serve(w http.ResponseWriter, r *http.Request) {
	v.mu.Lock()
	defer v.mu.Unlock()
	reply := func(status int, value any) { writeJSON(w, status, value) }
	refuse := func(status int, message string) { reply(status, map[string]string{"error": message}) }
	if r.Header.Get("Authorization") != "Bearer "+v.token {
		refuse(401, "unauthorized")
		return
	}
	var body map[string]json.RawMessage
	raw := []byte{}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		raw, _ = io.ReadAll(r.Body)
		json.Unmarshal(raw, &body)
	} else {
		r.ParseForm()
	}
	entry := v.find(r.FormValue("password"))
	days := func(value string) int64 {
		number, _ := strconv.Atoi(value)
		if number == 0 {
			return 0
		}
		return time.Now().Add(time.Duration(number) * 24 * time.Hour).Unix()
	}
	switch path := strings.TrimPrefix(r.URL.Path, "/admin/"); {
	case path == "passwords" && r.Method == http.MethodGet:
		reply(200, map[string]any{"passwords": v.passwords})
	case path == "passwords":
		limit, _ := strconv.Atoi(r.FormValue("max_devices"))
		entry = &adminPassword{Password: randomHex(12), Label: r.FormValue("label"), MaxDevices: limit, ExpiresAt: days(r.FormValue("days")), DiagKey: "diag"}
		v.passwords = append(v.passwords, entry)
		reply(200, entry)
	case path == "passwords/reset-traffic":
		var in struct{ Passwords []string }
		json.Unmarshal(raw, &in)
		for _, password := range in.Passwords {
			v.find(password).DownBytes, v.find(password).UpBytes = 0, 0
		}
		reply(200, done)
	case strings.HasPrefix(path, "passwords/"):
		if entry == nil {
			refuse(404, "password not found")
			return
		}
		switch path {
		case "passwords/update":
			if r.PostForm.Has("label") {
				entry.Label = r.FormValue("label")
			}
			if r.PostForm.Has("days") {
				entry.ExpiresAt = days(r.FormValue("days"))
			}
			if r.PostForm.Has("max_devices") {
				entry.MaxDevices, _ = strconv.Atoi(r.FormValue("max_devices"))
			}
		case "passwords/activate", "passwords/deactivate":
			entry.Deactivated = path == "passwords/deactivate"
		case "passwords/delete":
			v.passwords = slices.DeleteFunc(v.passwords, func(e *adminPassword) bool { return e == entry })
		case "passwords/unbind-device":
			entry.DeviceIDs = slices.DeleteFunc(entry.DeviceIDs, func(id string) bool { return id == r.FormValue("device_id") })
		}
		reply(200, entry)
	case path == "subscriptions":
		if r.Method == http.MethodPost {
			var in struct {
				fragment
				Op           string
				Sources      []string
				Days         *int
				SharedExpiry *int64   `json:"shared_expiry"`
				Admitted     []string `json:"admitted_devices"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				refuse(400, err.Error())
				return
			}
			current := v.subs[in.ID]
			if current == nil && in.Op != "save" {
				refuse(400, "invalid subscription ID")
				return
			}
			switch in.Op {
			case "save":
				next := in.fragment
				next.Members, next.Enabled = nil, current != nil && current.Enabled
				for _, source := range in.Sources {
					origin := v.find(source)
					if origin == nil {
						refuse(400, "source profile is unavailable")
						return
					}
					next.Members = append(next.Members, adminPassword{Password: "member-" + source, Label: origin.Label, Source: source, ExpiresAt: origin.ExpiresAt})
				}
				if in.Days != nil {
					expires := days(strconv.Itoa(*in.Days))
					next.ExpiresAt = &expires
				}
				if in.SharedExpiry != nil {
					next.ExpiresAt = in.SharedExpiry
				}
				v.subs[in.ID] = &next
			case "enable":
				current.Enabled = in.Enabled
			case "defaults":
				current.Accounts, current.Provider = in.Accounts, in.Provider
			case "admission":
				current.Admission, current.Nodes, current.Devices = in.Admission, in.Nodes, in.Admitted
			case "delete":
				delete(v.subs, in.ID)
			}
		}
		reply(200, map[string]any{"subscriptions": v.subscriptions()})
	case strings.HasPrefix(path, "local-proxy"):
		var in localProxyProfile
		json.Unmarshal(raw, &in)
		if path == "local-proxy/activate" {
			v.activeProxy = in.ID
		} else if r.Method == http.MethodPost {
			known := len(v.proxies)
			v.proxies = slices.DeleteFunc(v.proxies, func(p localProxyProfile) bool { return p.ID == in.ID })
			if in.ID != "" && known == len(v.proxies) {
				refuse(404, "профиль не найден")
				return
			}
			if in.ID == "" {
				in.ID = randomHex(8)
			}
			if path == "local-proxy" {
				v.proxies = append(v.proxies, in)
			}
		}
		reply(200, map[string]any{"profiles": append([]localProxyProfile{}, v.proxies...), "active_profile_id": v.activeProxy, "port_listening": true, "error": ""})
	case path == "monitoring":
		now := float64(time.Now().Unix() % 30)
		reply(200, map[string]any{"cpu_percent": 17 + now, "cpu_cores": 2, "load": "0.31 0.24 0.20", "mem_total": 2 << 30, "mem_available": 1300 << 20,
			"disk_total": 40 << 30, "disk_free": 3 << 30, "host_uptime": 1300000, "uptime": 86400, "devices": 3, "connections": 27, "active_configs": 2,
			"configs": len(v.passwords), "server_memory": 48 << 20, "tunnel_down_bps": 1.2e6 + now*1e4, "tunnel_up_bps": 2.4e5, "net_in_bps": 1.5e6, "net_out_bps": 1.6e6,
			"tunnel_down": 73 << 30, "tunnel_up": 9 << 30})
	case path == "log":
		reply(200, map[string]any{"lines": []string{"2026/12/23 10:00:00 [SERVER] запущен", "2026/12/23 10:00:05 [DTLS] новое подключение"}})
	default:
		http.NotFound(w, r)
	}
}

func (v *fakeVPS) Close() error { return nil }

func (v *fakeVPS) start(script string) (*process, error) {
	input, stdin := io.Pipe()
	stdout, output := io.Pipe()
	finished := make(chan error, 1)
	go func() {
		var data []byte
		if strings.Contains(script, "setsid") {
			go io.Copy(io.Discard, input) // the installer runs while its input is open
		} else {
			data, _ = io.ReadAll(input)
		}
		text, code := v.execute(script, data, output)
		io.WriteString(output, text)
		output.Close()
		if code == 0 {
			finished <- nil
		} else {
			finished <- &exitFailure{code}
		}
	}()
	return &process{stdin: stdin, stdout: stdout, stderr: strings.NewReader(""), wait: func() error { return <-finished },
		kill: func() { output.Close(); input.Close() }}, nil
}

func (v *fakeVPS) execute(script string, input []byte, live io.Writer) (string, int) {
	if strings.Contains(script, "setsid") {
		if v.installFail {
			return "MRTT_DEPLOY_ERROR|Порт занят\n", 1
		}
		for step := 1; step <= 4; step++ {
			fmt.Fprintf(live, "MRTT_PROGRESS|0.%d|Шаг %d\n", step*2, step)
			if testing.Verbose() {
				time.Sleep(700 * time.Millisecond)
			}
		}
		return "MRTT_ADMIN_PIN|" + v.pin + "\nMRTT_DEPLOY_OK\n", 0
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.commands = append(v.commands, script)
	var in struct {
		Op, Password, Exit, Provider string
		Passwords, Accounts          []string
		Default                      string         `json:"default_exit"`
		Record                       serverExit     `json:"record"`
		Routing                      routingProfile `json:"routing"`
		RoutingID                    string         `json:"routing_id"`
	}
	json.Unmarshal(input, &in)
	answer := func(value any) (string, int) {
		data, _ := json.Marshal(value)
		return string(data) + "\n", 0
	}
	switch {
	case strings.HasPrefix(script, "if ! [ -s /etc/mrtt/admin.token ]"):
		return fmt.Sprintf("token|%s\npin|%s\nexec|/usr/local/bin/mrtt-server -listen 0.0.0.0:56000 -config-dir /etc/mrtt -dns 9.9.9.9,1.0.0.1 "+
			"-admin-listen 0.0.0.0:%d -listen-raw 0.0.0.0:56009\ndomain|\nkey|\n", v.token, v.pin, v.port), 0
	case strings.HasPrefix(script, "if [ -s /etc/mrtt/admin.token ]"):
		return v.token, 0
	case script == "uname -m":
		return "x86_64\n", 0
	case strings.Contains(script, "mktemp -d /tmp/mrtt-deploy"):
		return "/tmp/mrtt-deploy.abcdEF12\n", 0
	case strings.Contains(script, "mktemp -d /etc/.mrtt-exit"):
		return "/etc/.mrtt-exit.abcdEF12\n", 0
	case strings.Contains(script, "--exits"):
		switch in.Op {
		case "get":
			state := v.exits
			for _, password := range in.Passwords {
				state.Configs = append(state.Configs, v.configExits[password])
				state.RoutingConfigs = append(state.RoutingConfigs, v.routing[password])
			}
			return answer(state)
		case "default":
			v.exits.Default = in.Default
		case "configs":
			for _, password := range in.Passwords {
				v.configExits[password] = in.Exit
			}
		case "upsert":
			v.exits.Exits = append(slices.DeleteFunc(v.exits.Exits, func(e serverExit) bool { return e.ID == in.Record.ID }), in.Record)
		case "remove":
			v.exits.Exits = slices.DeleteFunc(v.exits.Exits, func(e serverExit) bool { return e.ID == in.Exit })
		case "routing-save", "routing-delete":
			id := in.RoutingID + in.Routing.ID
			list := slices.DeleteFunc(slices.Clone(*v.exits.RoutingProfiles), func(p routingProfile) bool { return p.ID == id })
			if in.Op == "routing-save" {
				list = append(list, in.Routing)
			}
			v.exits.RoutingProfiles = &list
		case "routing-config":
			v.routing[in.Password] = in.RoutingID
		}
		return answer(done)
	case strings.Contains(script, "--worker-limits"):
		if in.Op == "default" {
			v.providers[in.Password] = in.Provider
			return answer(done)
		}
		defaults := []string{}
		for _, password := range in.Passwords {
			defaults = append(defaults, v.providers[password])
		}
		return answer(map[string]any{"defaults": defaults})
	case strings.Contains(script, "--list-turn-bindings"):
		list := []map[string]string{}
		for _, password := range in.Passwords {
			list = append(list, v.bindings[password])
		}
		return answer(list)
	case strings.Contains(script, "--issue-turn-binding"):
		bound := map[string][]string{}
		for _, id := range in.Accounts {
			bound[v.accounts[id]] = append(bound[v.accounts[id]], id)
		}
		v.bindings[in.Password] = joinAccounts(bound)
		return answer(done)
	case strings.Contains(script, "--provider-list"):
		return answer(v.accounts)
	case strings.Contains(script, "--provider-import"):
		id := strings.Split(strings.SplitAfter(script, "--provider-import '")[1], "'")[0]
		var record struct{ Transport string }
		json.Unmarshal(input, &record)
		v.accounts[id] = map[string]string{"vk": "vk", "web": "max"}[record.Transport]
	case strings.Contains(script, "--provider-remove"):
		delete(v.accounts, strings.Split(strings.SplitAfter(script, "--provider-remove '")[1], "'")[0])
	case strings.Contains(script, "mrtt-exit 'install"):
		return "EXIT_TABLE 2001\nactive\n", 0
	case strings.Contains(script, "mrtt-exit 'status'"):
		return "active\n", 0
	case strings.Contains(script, "mrtt-exit 'ping'"):
		return "0,084\n", 0
	}
	return "", 0
}

type testPanel struct {
	t      testing.TB
	panel  *panel
	server *httptest.Server
	token  string
	vps    map[string]*fakeVPS // by host
}

func newTestPanel(t testing.TB) *testPanel {
	previous := assetFiles
	files := fstest.MapFS{}
	for _, name := range []string{"deploy.sh", "cascade-exit.sh", "cascade-deploy.sh", "server-linux-amd64", "cascade-linux-amd64"} {
		files["assets/"+name] = &fstest.MapFile{Data: []byte(name)}
	}
	assetFiles = files
	t.Cleanup(func() { assetFiles = previous })
	p := newPanel(t.TempDir())
	test := &testPanel{t: t, panel: p, vps: map[string]*fakeVPS{}}
	p.dial = func(_ context.Context, server managedServer) (shell, error) {
		vps := test.vps[server.Host]
		if vps == nil {
			return nil, failure(502, "ssh_unreachable", "VPS не отвечает по SSH")
		}
		if vps.hostKey != "" {
			if err := checkHostKey(server.HostKey, vps.hostKey); err != nil {
				return nil, err
			}
		}
		return vps, nil
	}
	_, secret, err := p.store.createToken("test", "full")
	if err != nil {
		t.Fatal(err)
	}
	test.token = secret
	test.server = httptest.NewServer(p.handler())
	t.Cleanup(test.server.Close)
	return test
}

func (p *testPanel) request(token, method, path string, body any) (int, map[string]any) {
	p.t.Helper()
	var payload io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		payload = bytes.NewReader(data)
	}
	request, _ := http.NewRequest(method, p.server.URL+"/api/v1"+path, payload)
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		p.t.Fatal(err)
	}
	defer response.Body.Close()
	reply := map[string]any{}
	json.NewDecoder(response.Body).Decode(&reply)
	return response.StatusCode, reply
}

func (p *testPanel) must(method, path string, body any) map[string]any {
	p.t.Helper()
	status, reply := p.request(p.token, method, path, body)
	if status != 200 {
		p.t.Fatalf("%s %s: %d %v", method, path, status, reply)
	}
	return reply
}

func (p *testPanel) refused(method, path string, body any, status int, code string) map[string]any {
	p.t.Helper()
	got, reply := p.request(p.token, method, path, body)
	problem, _ := reply["error"].(map[string]any)
	if got != status || problem["code"] != code {
		p.t.Fatalf("%s %s: %d %v, want %d %s", method, path, got, reply, status, code)
	}
	return problem
}

// addServer registers a VPS whose MRTT was installed by the app. Its host is a
// loopback address, so the panel's HTTPS client reaches the fake API.
func (p *testPanel) addServer(name, host string) (string, *fakeVPS) {
	p.t.Helper()
	vps := newFakeVPS(p.t, host)
	p.vps[host] = vps
	id := p.must("POST", "/servers", map[string]any{"name": name, "host": host, "ssh_password": "secret"})["id"].(string)
	p.must("POST", "/servers/"+id+"/connect", nil)
	return id, vps
}

func items(reply map[string]any, key string) []map[string]any {
	list := []map[string]any{}
	for _, item := range reply[key].([]any) {
		list = append(list, item.(map[string]any))
	}
	return list
}

func TestServerLifecycle(t *testing.T) {
	p := newTestPanel(t)
	id, vps := p.addServer("Frankfurt", "127.0.0.1")
	server := p.must("GET", "/servers/"+id, nil)
	// Settings come from the installation, the API key is taken over unchanged.
	if server["installed"] != true || server["api_port"] != float64(vps.port) || server["raw_port"] != 56009.0 || server["dns1"] != "9.9.9.9" {
		t.Fatalf("connected server: %v", server)
	}
	text := fmt.Sprint(server)
	if strings.Contains(text, "secret") || strings.Contains(text, vps.token) {
		t.Fatalf("server view leaks access: %v", text)
	}
	if stored, _ := p.panel.store.server(id); stored.AdminToken != vps.token {
		t.Fatal("the API key was replaced")
	}
	p.refused("POST", "/servers", map[string]any{"host": "127.0.0.1", "ssh_password": "x", "api_port": vps.port}, 409, "server_exists")
	p.refused("POST", "/servers", map[string]any{"host": "a b", "ssh_password": "x"}, 400, "bad_request")
	p.refused("POST", "/servers", map[string]any{"host": "10.0.0.1"}, 400, "bad_request")
	p.refused("POST", "/servers", map[string]any{"host": "10.0.0.1", "ssh_password": "x", "raw_port": 56000}, 400, "bad_request")
	p.refused("POST", "/servers", map[string]any{"host": "10.0.0.1", "ssh_password": "x", "oops": 1}, 400, "bad_request")

	// The API key was changed on the VPS (reinstalled elsewhere): the panel reads it again.
	vps.mu.Lock()
	vps.token = randomHex(32)
	vps.mu.Unlock()
	p.must("GET", "/servers/"+id+"/monitoring", nil)

	p.must("PATCH", "/servers/"+id, map[string]any{"name": "Новое имя"})
	if stored, _ := p.panel.store.server(id); stored.Name != "Новое имя" || stored.SSHPassword != "secret" || !stored.installed() {
		t.Fatalf("rename lost settings: %+v", stored)
	}
	p.must("PATCH", "/servers/"+id, map[string]any{"host": "10.0.0.9"})
	if stored, _ := p.panel.store.server(id); stored.installed() {
		t.Fatal("another address kept the old server's API key")
	}
	p.must("DELETE", "/servers/"+id, nil)
	p.refused("GET", "/servers/"+id, nil, 404, "server_not_found")
}

func TestHostKeyMustBeConfirmed(t *testing.T) {
	p := newTestPanel(t)
	vps := newFakeVPS(t, "127.0.0.1")
	vps.hostKey = "SHA256:" + strings.Repeat("a", 43)
	p.vps["127.0.0.1"] = vps
	id := p.must("POST", "/servers", map[string]any{"host": "127.0.0.1", "ssh_password": "x"})["id"].(string)
	problem := p.refused("POST", "/servers/"+id+"/connect", nil, 409, "host_key_unknown")
	details := problem["details"].(map[string]any)
	if details["server_id"] != id || details["fingerprint"] != vps.hostKey {
		t.Fatalf("details: %v", details)
	}
	p.refused("POST", "/servers/"+id+"/install", nil, 409, "host_key_unknown")
	p.must("POST", "/servers/"+id+"/host-key", map[string]string{"fingerprint": vps.hostKey})
	p.must("POST", "/servers/"+id+"/connect", nil)
	vps.hostKey = "SHA256:" + strings.Repeat("b", 43)
	p.refused("GET", "/servers/"+id+"/accounts", nil, 409, "host_key_changed")
}

func (p *testPanel) finish(job map[string]any) map[string]any {
	p.t.Helper()
	for range 500 {
		if job["state"] != "running" {
			return job
		}
		time.Sleep(20 * time.Millisecond)
		job = p.must("GET", "/jobs/"+job["id"].(string), nil)
	}
	p.t.Fatal("job is still running")
	return nil
}

func TestInstall(t *testing.T) {
	p := newTestPanel(t)
	vps := newFakeVPS(t, "127.0.0.1")
	p.vps["127.0.0.1"] = vps
	id := p.must("POST", "/servers", map[string]any{"host": "127.0.0.1", "ssh_password": "x", "api_port": vps.port})["id"].(string)
	p.refused("GET", "/servers/"+id+"/configs", nil, 409, "not_installed")
	vps.installFail = true
	if job := p.finish(p.must("POST", "/servers/"+id+"/install", nil)); job["state"] != "failed" || job["message"] != "Порт занят" {
		t.Fatalf("failed install: %v", job)
	}
	vps.installFail = false
	if job := p.finish(p.must("POST", "/servers/"+id+"/install", nil)); job["state"] != "done" {
		t.Fatalf("install: %v", job)
	}
	if stored, _ := p.panel.store.server(id); stored.AdminToken != vps.token || stored.CertPin != vps.pin {
		t.Fatal("install replaced the API key the app uses")
	}
	p.must("GET", "/servers/"+id+"/configs", nil)
	if job := p.finish(p.must("POST", "/servers/"+id+"/uninstall", nil)); job["state"] != "done" {
		t.Fatalf("uninstall: %v", job)
	}
	p.refused("GET", "/servers/"+id+"/configs", nil, 409, "not_installed")
}

func TestConfigs(t *testing.T) {
	p := newTestPanel(t)
	id, vps := p.addServer("A", "127.0.0.1")
	vps.accounts = map[string]string{"vk-1": "vk", "vk-2": "vk", "max-1": "max"}
	base := "/servers/" + id + "/configs"
	config := p.must("POST", base, map[string]any{"label": "Иван", "days": 0, "max_devices": 2, "provider": "max",
		"accounts": map[string]any{"vk": []string{"vk-2", "vk-1"}, "max": []string{"max-1"}}, "exit": "direct"})
	password := config["password"].(string)
	if fmt.Sprint(config["accounts"]) != "map[max:[max-1] vk:[vk-2 vk-1]]" || config["provider"] != "max" || config["exit"] != "direct" || config["expires_at"] != 0.0 {
		t.Fatalf("created: %v", config)
	}
	profile, err := parseProfileLink(config["link"].(string))
	if err != nil || profile.Password != password || profile.Name != "Иван" || profile.Peer != "127.0.0.1:56000" {
		t.Fatalf("link: %+v %v", profile, err)
	}
	path := base + "/" + config["id"].(string)
	if changed := p.must("PATCH", path, map[string]any{"enabled": false}); changed["enabled"] != false || changed["label"] != "Иван" || changed["max_devices"] != 2.0 {
		t.Fatalf("disabled: %v", changed)
	}
	if changed := p.must("PATCH", path, map[string]any{"accounts": map[string]any{}, "days": 10}); len(changed["accounts"].(map[string]any)) != 0 || changed["expires_at"] == 0.0 {
		t.Fatalf("unbound: %v", changed)
	}
	p.refused("PATCH", path, map[string]any{"accounts": map[string]any{"vk": []string{"x' ; reboot"}}}, 400, "bad_request")
	p.refused("POST", base, map[string]any{"days": 5}, 400, "bad_request")
	p.refused("GET", base+"/0000", nil, 404, "config_not_found")

	bulk := p.must("POST", base+"/accounts", map[string]any{"accounts": map[string]any{"vk": []string{"vk-1"}}, "provider": "vk"})
	if bulk["applied"] != 1.0 || vps.bindings[password]["vk"] != "vk-1" || vps.providers[password] != "vk" {
		t.Fatalf("bulk: %v %v", bulk, vps.bindings)
	}

	// A read-only key sees the list but not the access itself.
	reader := p.must("POST", "/tokens", map[string]string{"name": "monitor", "scope": "read"})
	status, reply := p.request(reader["token"].(string), "GET", base, nil)
	if view := items(reply, "configs")[0]; status != 200 || view["password"] != "" || view["link"] != "" {
		t.Fatalf("read-only list: %d %v", status, reply)
	}
	for _, request := range [][2]string{{"DELETE", path}, {"GET", path + "/qr.svg"}, {"GET", "/tokens"}, {"GET", "/servers/" + id + "/local-proxy"}} {
		if status, reply := p.request(reader["token"].(string), request[0], request[1], nil); status != 403 {
			t.Fatalf("read-only %v: %d %v", request, status, reply)
		}
	}
	p.must("DELETE", path, nil)
	if len(vps.passwords) != 0 {
		t.Fatal("config is still there")
	}
}

func TestSubscriptionAcrossServers(t *testing.T) {
	p := newTestPanel(t)
	first, one := p.addServer("A", "127.0.0.1")
	second, two := p.addServer("B", "127.0.0.2")
	config := func(server string) string {
		return p.must("POST", "/servers/"+server+"/configs", map[string]any{"label": "Профиль"})["id"].(string)
	}
	a, b := config(first), config(second)
	one.accounts["vk-1"] = "vk"
	created := p.must("POST", "/servers/"+first+"/subscriptions", map[string]any{"name": "Семья", "max_devices": 3, "days": 30, "exit": "direct", "servers": map[string]any{
		first: map[string]any{"configs": []string{a}, "accounts": map[string]any{"vk": []string{"vk-1"}}}, second: map[string]any{"configs": []string{b}}}})
	id := created["id"].(string)
	own, other := one.subs[id], two.subs[id]
	if own == nil || other == nil || !own.Enabled || !other.Enabled {
		t.Fatalf("not saved everywhere: %v %v", own, other)
	}
	if own.Admission.Endpoint != "" || other.Admission.Endpoint != own.Nodes[0] || other.Admission.Pin != one.pin || other.Admission.Token != own.Admission.Token {
		t.Fatalf("devices are not counted by the first server: %+v %+v", own.Admission, other.Admission)
	}
	if *own.ExpiresAt != *other.ExpiresAt || *own.ExpiresAt == 0 {
		t.Fatal("different expiry")
	}
	member := own.Members[0].Password
	if one.bindings[member]["vk"] != "vk-1" || one.configExits[member] != "direct" || len(two.configExits) != 0 {
		t.Fatalf("defaults: %v %v", one.bindings, one.configExits)
	}
	if created["configs"] != 2.0 || !strings.HasPrefix(created["link"].(string), "mrttsub://") {
		t.Fatalf("details: %v", created)
	}
	text, err := openLink(strings.TrimPrefix(created["link"].(string), "mrttsub://"))
	if err != nil || strings.Count(text, "mrtt://") != 2 {
		t.Fatalf("subscription link: %s %v", text, err)
	}

	p.must("POST", "/servers/"+second+"/subscriptions/"+id+"/enabled", map[string]bool{"enabled": false})
	if one.subs[id].Enabled || two.subs[id].Enabled {
		t.Fatal("still enabled somewhere")
	}
	// Removing the first server hands the device list over to the second one.
	one.subs[id].Devices = []string{strings.Repeat("ab", 32)}
	p.must("DELETE", "/servers/"+first, nil)
	if left := two.subs[id]; len(one.subs) != 0 || left.Admission.Endpoint != "" || len(left.Nodes) != 1 || len(left.Devices) != 1 {
		t.Fatalf("handover: %+v %+v", one.subs, left)
	}
}

func TestCascadeAndRouting(t *testing.T) {
	p := newTestPanel(t)
	first, one := p.addServer("Вход", "127.0.0.1")
	second, two := p.addServer("Выход", "127.0.0.2")
	exits := p.must("GET", "/servers/"+first+"/exits", nil)
	if targets := items(exits, "targets"); len(targets) != 1 || targets[0]["id"] != "node:"+second {
		t.Fatalf("targets: %v", exits)
	}
	p.must("PUT", "/servers/"+first+"/exits/default", map[string]string{"exit": "node:" + second})
	exit := one.exits.Exits[0]
	if one.exits.Default != exit.ID || exit.Host != "127.0.0.2" || len(two.passwords) != 1 || digestHex(two.passwords[0].Password) != exit.AccessID {
		t.Fatalf("cascade: %+v %v", one.exits, two.passwords)
	}
	// The same identifiers as the app gives, so either can update or remove it.
	if route := digestHex("127.0.0.1\n127.0.0.2"); exit.ID != route[:8] || two.passwords[0].Label != "MRTT cascade "+route[:32] {
		t.Fatalf("identifiers: %+v %+v", exit, two.passwords[0])
	}
	if status := p.must("GET", "/servers/"+first+"/exits/status", nil); fmt.Sprint(status["status"]) != "map["+exit.ID+":active]" {
		t.Fatalf("status: %v", status)
	}
	p.must("POST", "/servers/"+first+"/exits/"+exit.ID+"/update", nil)
	if ping := p.must("POST", "/servers/"+first+"/exits/"+exit.ID+"/ping", map[string]string{}); ping["ms"] != 84.0 {
		t.Fatalf("ping: %v", ping)
	}

	warp := p.must("POST", "/servers/"+second+"/exits", map[string]string{"type": "warp"})["id"].(string)
	profile := p.must("POST", "/servers/"+first+"/routing", map[string]any{"name": "РФ", "rules": []any{
		map[string]any{"selectors": []string{"Example.com", "full:a.example.org", "10.0.0.0/8"}, "exit": exit.ID},
		map[string]any{"selectors": []string{"пример.рф"}, "exit": "warp:" + second + ":" + warp}}})["id"].(string)
	saved := (*one.exits.RoutingProfiles)[0]
	if saved.ID != profile || fmt.Sprint(saved.Rules[0].Domains, saved.Rules[0].Networks) != "[*.example.com a.example.org] [10.0.0.0/8]" ||
		saved.Rules[1].Domains[0] != "*.xn--e1afmkfd.xn--p1ai" {
		t.Fatalf("routing: %+v", saved)
	}
	remote, ok := one.exits.find(saved.Rules[1].Exit)
	if !ok || remote.Kind != "remote-warp" || remote.RemoteID != warp || len(two.passwords) != 2 || two.configExits[two.passwords[1].Password] != warp {
		t.Fatalf("remote warp: %+v %v", remote, two.configExits)
	}
	p.refused("POST", "/servers/"+first+"/routing", map[string]any{"name": "x", "rules": []any{map[string]any{"selectors": []string{"nodot"}}}}, 400, "bad_selector")

	// Removing the exit server revokes everything that leads to it.
	p.must("DELETE", "/servers/"+second, nil)
	if len(one.exits.Exits) != 0 || len(two.passwords) != 0 {
		t.Fatalf("cleanup: %+v %v", one.exits.Exits, two.passwords)
	}
}

func TestLocalProxyAndAccounts(t *testing.T) {
	p := newTestPanel(t)
	id, vps := p.addServer("A", "127.0.0.1")
	base := "/servers/" + id
	reply := p.must("POST", base+"/local-proxy", map[string]any{"name": "xray", "port": 1080})
	profile := items(reply, "profiles")[0]["id"].(string)
	p.must("POST", base+"/local-proxy/active", map[string]string{"id": profile})
	if vps.activeProxy != profile {
		t.Fatal("not active")
	}
	reply = p.must("PUT", base+"/local-proxy/"+profile, map[string]any{"name": "xray", "port": 1081})
	if changed := items(reply, "profiles"); len(changed) != 1 || changed[0]["port"] != 1081.0 {
		t.Fatalf("changed: %v", changed)
	}
	p.must("DELETE", base+"/local-proxy/"+profile, nil)
	session := map[string]any{"id": "max-owner", "provider": "max", "token": strings.Repeat("t", 40), "device_id": "device", "group_id": "-100"}
	p.must("POST", base+"/accounts", session)
	if vps.accounts["max-owner"] != "max" {
		t.Fatalf("accounts: %v", vps.accounts)
	}
	session["group_id"] = "100" // a private chat
	p.refused("POST", base+"/accounts", session, 400, "bad_request")
	session["id"] = "a'b"
	p.refused("POST", base+"/accounts", session, 400, "bad_request")
	p.must("DELETE", base+"/accounts/max-owner", nil)
	if len(vps.accounts) != 0 {
		t.Fatal("account is still there")
	}
}

func TestAccess(t *testing.T) {
	p := newTestPanel(t)
	for _, path := range []string{"/servers", "/me", "/tokens", "/openapi.json", "/jobs"} {
		if status, _ := p.request("wrong", "GET", path, nil); status != 401 {
			t.Fatalf("%s without a key: %d", path, status)
		}
	}
	client := p.server.Client()
	send := func(method, path, cookie, origin, body string) *http.Response {
		request, _ := http.NewRequest(method, p.server.URL+path, strings.NewReader(body))
		if cookie != "" {
			request.Header.Set("Cookie", cookie)
		}
		if origin != "" {
			request.Header.Set("Origin", origin)
			request.Header.Set("Sec-Fetch-Site", "cross-site")
		}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, response.Body)
		response.Body.Close()
		return response
	}
	if response := send("POST", "/api/v1/login", "", "", `{"token":"wrong"}`); response.StatusCode != 401 {
		t.Fatal("signed in with a wrong key")
	}
	response := send("POST", "/api/v1/login", "", "", `{"token":"`+p.token+`"}`)
	set := response.Header.Get("Set-Cookie")
	if response.StatusCode != 200 || !strings.Contains(set, "HttpOnly") || !strings.Contains(set, "SameSite=Strict") {
		t.Fatalf("login: %d %s", response.StatusCode, set)
	}
	cookie := strings.Split(set, ";")[0]
	if response := send("GET", "/api/v1/servers", cookie, "", ""); response.StatusCode != 200 {
		t.Fatal("the session does not work")
	}
	if response := send("POST", "/api/v1/tokens", cookie, "https://evil.example", `{"name":"x"}`); response.StatusCode != 403 {
		t.Fatalf("request from another site: %d", response.StatusCode)
	}
	// Revoking the key ends its sessions; the last full key cannot be revoked.
	tokens, _ := p.panel.store.tokens()
	p.refused("DELETE", "/tokens/"+tokens[0].ID, nil, 409, "last_token")
	p.must("POST", "/tokens", map[string]string{"name": "second"})
	p.must("DELETE", "/tokens/"+tokens[0].ID, nil)
	if response := send("GET", "/api/v1/servers", cookie, "", ""); response.StatusCode != 401 {
		t.Fatal("the session outlived its key")
	}
	page := send("GET", "/", "", "", "")
	if page.StatusCode != 200 || !strings.Contains(page.Header.Get("Content-Security-Policy"), "script-src 'self'") {
		t.Fatalf("page: %d", page.StatusCode)
	}
	data, _ := os.ReadFile(p.panel.store.dir + "/tokens.json")
	if strings.Contains(string(data), "mrtt_") {
		t.Fatal("keys are stored in plain text")
	}
}

func TestOpenAPIMatchesRoutes(t *testing.T) {
	var document struct {
		Paths map[string]map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(openAPI, &document); err != nil {
		t.Fatal(err)
	}
	documented := map[string]bool{}
	for path, methods := range document.Paths {
		for method := range methods {
			documented[strings.ToUpper(method)+" "+path] = true
		}
	}
	source, err := os.ReadFile("api.go")
	if err != nil {
		t.Fatal(err)
	}
	registered := map[string]bool{"GET /servers/{server}/monitoring": true, "GET /servers/{server}/log": true}
	for _, match := range regexp.MustCompile(`"((?:GET|POST|PUT|PATCH|DELETE) (?:/api/v1)?)(/[^"]*[^"/])"`).FindAllStringSubmatch(string(source), -1) {
		registered[strings.TrimSuffix(match[1], "/api/v1")+match[2]] = true
	}
	for route := range registered {
		if !documented[route] {
			t.Errorf("not in openapi.json: %s", route)
		}
	}
	for route := range documented {
		if !registered[route] {
			t.Errorf("openapi.json has no such route: %s", route)
		}
	}
}

func TestXrayLinks(t *testing.T) {
	link, err := parseXrayLink("vless://11111111-2222-3333-4444-555555555555@example.com:8443?type=ws&security=tls&path=%2Fa&host=cdn.example.com&sni=s.example.com#Имя")
	if err != nil || link.Name != "Имя" || link.Host != "example.com" {
		t.Fatalf("%+v %v", link, err)
	}
	data, _ := json.Marshal(link.Outbound)
	for _, part := range []string{`"address":"example.com"`, `"port":8443`, `"path":"/a"`, `"serverName":"s.example.com"`, `"network":"ws"`} {
		if !strings.Contains(string(data), part) {
			t.Fatalf("no %s in %s", part, data)
		}
	}
	if link, err := parseXrayLink("hy2://pa:ss@[2001:db8::1]:443?pinSHA256=" + strings.Repeat("AB", 32)); err != nil || link.Host != "2001:db8::1" {
		t.Fatalf("%+v %v", link, err)
	}
	for _, bad := range []string{"", "http://x", "vless://nope@example.com", "vless://11111111-2222-3333-4444-555555555555@example.com?security=reality",
		"hy2://x@example.com?insecure=1", "hy2://x@example.com?obfs=salamander", "vless://11111111-2222-3333-4444-555555555555@example.com?type=kcp"} {
		if _, err := parseXrayLink(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func proto(number int, data []byte) []byte {
	return append(append([]byte{byte(number<<3 | 2)}, varint(len(data))...), data...)
}

func varint(value int) []byte {
	var out []byte
	for ; value >= 128; value >>= 7 {
		out = append(out, byte(value)|128)
	}
	return append(out, byte(value))
}

func TestGeoRules(t *testing.T) {
	p := newPanel(t.TempDir())
	os.MkdirAll(p.geo.dir, 0700)
	domain := func(kind byte, value string) []byte {
		return proto(2, append([]byte{8, kind}, proto(2, []byte(value))...))
	}
	site := proto(1, slices.Concat(proto(1, []byte("YOUTUBE")), domain(2, "youtube.com"), domain(3, "a.ytimg.com"), domain(0, "keyword"), domain(1, "^re")))
	ip := proto(1, slices.Concat(proto(1, []byte("RU")), proto(2, append(proto(1, []byte{5, 8, 0, 0}), 16, 13)), proto(2, append(proto(1, make([]byte, 16)), 16, 32))))
	reversed := proto(1, append(proto(1, []byte("NOT")), 24, 1))
	os.WriteFile(p.geo.dir+"/runetfreedom-geosite.dat", site, 0600)
	os.WriteFile(p.geo.dir+"/roscomvpn-geoip.dat", append(ip, reversed...), 0600)
	rule, err := p.compileRule(context.Background(), []string{"geosite:youtube", "GEOIP:RU", "geoip:roscomvpn-geoip:ru"})
	if err != nil || fmt.Sprint(rule.Domains, rule.Networks) != "[*.youtube.com a.ytimg.com] [5.8.0.0/13]" {
		t.Fatalf("%+v %v", rule, err)
	}
	if _, err := p.geo.entries("geoip:not"); err == nil {
		t.Fatal("a reversed category was accepted")
	}
	if found := p.geo.suggestions("geosite:you"); fmt.Sprint(found) != "[geosite:youtube]" {
		t.Fatal(found)
	}
	for cut := range len(site) { // damaged files must not panic
		geoEntries(site[:cut], "geosite", "youtube")
	}
}

// A command on the panel's own VPS ends in time even if its children hold the output.
func TestLocalCommandTimeout(t *testing.T) {
	for _, script := range []string{"sleep 20; true", "setsid sleep 20; true"} {
		start := time.Now()
		_, err := runCommand(context.Background(), localShell{}, command{script: script, timeout: 300 * time.Millisecond})
		if err == nil || time.Since(start) > 10*time.Second {
			t.Fatalf("%q ended after %v: %v", script, time.Since(start), err)
		}
	}
}

func TestCommandOutput(t *testing.T) {
	if quoted("a'b") != `'a'"'"'b'` {
		t.Fatal(quoted("a'b"))
	}
	if text := commandError("", "2026/12/23 10:00:00 error: account in use", 1); text != "account in use" {
		t.Fatal(text)
	}
	if text := commandError(`{"error":"нет выхода"}`, "x", 1); text != "нет выхода" {
		t.Fatal(text)
	}
	// Closing the panel must stop an installation instead of leaving it alone.
	ctx, cancel := context.WithCancel(context.Background())
	input, stdin := io.Pipe()
	stdout, output := io.Pipe()
	go func() { io.Copy(io.Discard, input); output.Close() }()
	time.AfterFunc(20*time.Millisecond, cancel)
	_, err := runCommand(ctx, stub{&process{stdin: stdin, stdout: stdout, stderr: strings.NewReader(""), wait: func() error { return nil }, kill: func() {}}},
		command{stopOnEOF: true})
	if err != context.Canceled {
		t.Fatal(err)
	}
}

type stub struct{ process *process }

func (s stub) start(string) (*process, error) { return s.process, nil }
func (stub) Close() error                     { return nil }

// TestDemo serves the page with fake servers for work on its look:
// MRTT_PANEL_DEMO=127.0.0.1:56010 go test ./panel -run TestDemo -v -timeout 0
func TestDemo(t *testing.T) {
	listen := os.Getenv("MRTT_PANEL_DEMO")
	if listen == "" {
		t.Skip()
	}
	p := newTestPanel(t)
	first, one := p.addServer("Frankfurt #1", "127.0.0.1")
	second, _ := p.addServer("Helsinki", "127.0.0.2")
	p.panel.store.change(first, func(s *managedServer) { s.Country = "DE" })
	one.accounts = map[string]string{"vk-owner": "vk", "vk-second": "vk", "max-owner": "max"}
	var configs []string
	for i, label := range []string{"Иван Петров", "Телефон", "Очень длинное название конфига, которое не помещается в строку"} {
		config := p.must("POST", "/servers/"+first+"/configs", map[string]any{"label": label, "days": i * 30, "max_devices": i,
			"accounts": map[string]any{"vk": []string{"vk-owner"}}, "provider": "vk"})
		configs = append(configs, config["id"].(string))
		one.passwords[i].DownBytes, one.passwords[i].UpBytes = int64(i)*3e9+5e6, 4e8
		one.passwords[i].DeviceIDs = []string{randomHex(16)}
	}
	p.must("POST", "/servers/"+first+"/subscriptions", map[string]any{"name": "Семья", "servers": map[string]any{first: map[string]any{"configs": configs[:2]}}})
	p.must("PUT", "/servers/"+first+"/exits/default", map[string]string{"exit": "node:" + second})
	p.must("POST", "/servers/"+first+"/routing", map[string]any{"name": "РФ напрямую", "rules": []any{
		map[string]any{"selectors": []string{"example.com", "10.0.0.0/8"}, "exit": "entry"}, map[string]any{"selectors": []string{"ads.example.org"}, "exit": "block"}}})
	p.must("POST", "/servers", map[string]any{"name": "Новый", "host": "127.0.0.3", "ssh_password": "x"})
	p.vps["127.0.0.3"] = newFakeVPS(t, "127.0.0.3")
	os.WriteFile("demo.key", []byte(p.token), 0600)
	defer os.Remove("demo.key")
	handler := p.panel.handler()
	t.Log(http.ListenAndServe(listen, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "js") || strings.HasSuffix(r.URL.Path, "css") { // edits show after a reload
			w.Header().Set("Cache-Control", "no-cache")
			http.ServeFile(w, r, "web/"+path.Base(r.URL.Path))
			return
		}
		if name, ok := strings.CutPrefix(r.URL.Path, "/fonts/"); ok {
			http.ServeFile(w, r, "../app/src/main/res/font/"+path.Base(name))
			return
		}
		handler.ServeHTTP(w, r)
	})))
}

// With pipefail, "cmd | grep -q" fails at random: grep exits on the first
// match and cmd is killed by SIGPIPE.
func TestScriptsReadWholePipes(t *testing.T) {
	scripts, err := filepath.Glob("../app/src/main/assets/*.sh")
	if err != nil || len(scripts) == 0 {
		t.Fatal("no scripts", err)
	}
	scripts = append(scripts, "install.sh", "e2e.sh")
	early := regexp.MustCompile(`\|\s*grep\s+(-\S+\s+)*-[A-Za-z]*q`)
	for _, name := range scripts {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			if early.MatchString(line) {
				t.Errorf("%s:%d: %s", filepath.Base(name), i+1, strings.TrimSpace(line))
			}
		}
	}
}
