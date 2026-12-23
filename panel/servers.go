// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type panel struct {
	store *store
	geo   *geoBase
	jobs  jobList
	// Changes run one at a time: exits and subscriptions touch several servers.
	change sync.Mutex
	// Replaced in tests.
	dial func(context.Context, managedServer) (shell, error)
}

func newPanel(dir string) *panel {
	return &panel{store: &store{dir: dir}, geo: &geoBase{dir: dir + "/geo"}, dial: openShell}
}

func openShell(ctx context.Context, server managedServer) (shell, error) {
	if server.Local {
		return localShell{}, nil
	}
	return dialSSH(ctx, server)
}

func (p *panel) shell(ctx context.Context, server managedServer) (shell, error) {
	sh, err := p.dial(ctx, server)
	var known *apiError
	if errors.As(err, &known) && known.Details != nil { // an unconfirmed host key: say whose
		known.Details["server_id"] = server.ID
	}
	return sh, err
}

func parallel(count int, work func(int)) {
	var group sync.WaitGroup
	for i := range count {
		group.Go(func() { work(i) })
	}
	group.Wait()
}

func itoa(value int) string { return strconv.Itoa(value) }

type serverInput struct {
	Name          *string `json:"name"`
	Host          *string `json:"host"`
	Local         *bool   `json:"local"`
	SSHLogin      *string `json:"ssh_login"`
	SSHPort       *int    `json:"ssh_port"`
	SSHPassword   *string `json:"ssh_password"`
	SSHKey        *string `json:"ssh_key"`
	SSHPassphrase *string `json:"ssh_key_passphrase"`
	Port          *int    `json:"port"`
	APIPort       *int    `json:"api_port"`
	RawPort       *int    `json:"raw_port"`
	Docker        *bool   `json:"docker"`
	DNS1          *string `json:"dns1"`
	DNS2          *string `json:"dns2"`
	DNSDomain     *string `json:"dns_domain"`
}

var (
	loginPattern  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,63}$`)
	tunnelPattern = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.){2,}[a-z0-9-]{2,63}$`)
)

func defaultServer() managedServer {
	return managedServer{SSHLogin: "root", SSHPort: 22, Port: 56000, APIPort: defaultAPIPort, RawPort: 56003,
		DNS1: "1.1.1.1", DNS2: "1.0.0.1"}
}

// merge applies the sent fields and checks the result.
func (in serverInput) merge(server managedServer) (managedServer, error) {
	bad := func(text string) (managedServer, error) { return server, failure(400, "bad_request", text) }
	set := func(target, value *string) {
		if value != nil {
			*target = strings.TrimSpace(*value)
		}
	}
	number := func(target, value *int) {
		if value != nil {
			*target = *value
		}
	}
	previous := server
	set(&server.Name, in.Name)
	set(&server.SSHLogin, in.SSHLogin)
	set(&server.DNS1, in.DNS1)
	set(&server.DNS2, in.DNS2)
	number(&server.SSHPort, in.SSHPort)
	number(&server.Port, in.Port)
	number(&server.APIPort, in.APIPort)
	number(&server.RawPort, in.RawPort)
	if in.Host != nil {
		server.Host = hostOf(*in.Host)
	}
	if in.Docker != nil {
		server.Docker = *in.Docker
	}
	if in.DNSDomain != nil {
		server.DNSDomain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(*in.DNSDomain), "."))
	}
	// Signing in is by password or by key: sending one drops the other.
	if in.SSHPassword != nil && *in.SSHPassword != "" {
		server.SSHPassword, server.SSHKey, server.SSHPassphrase = *in.SSHPassword, "", ""
	}
	if in.SSHKey != nil && strings.TrimSpace(*in.SSHKey) != "" {
		server.SSHKey, server.SSHPassword, server.SSHPassphrase = strings.TrimSpace(*in.SSHKey), "", ""
	}
	if in.SSHPassphrase != nil {
		server.SSHPassphrase = *in.SSHPassphrase
	}

	if len([]rune(server.Name)) > 64 {
		return bad("Название сервера: до 64 символов")
	}
	if _, err := netip.ParseAddr(server.Host); err != nil && !plainHost.MatchString(server.Host) {
		return bad("Укажите IP или домен сервера")
	}
	for _, port := range []int{server.SSHPort, server.Port, server.APIPort, server.RawPort} {
		if port < 1 || port > 65535 {
			return bad("Порт: от 1 до 65535")
		}
	}
	if server.APIPort == server.SSHPort || server.RawPort == server.Port {
		return bad("Порты SSH и API должны различаться, как и UDP-порты MRTT и raw-режима")
	}
	for _, dns := range []string{server.DNS1, server.DNS2} {
		if address, err := netip.ParseAddr(dns); dns != "" && (err != nil || !address.Is4()) {
			return bad("DNS: IPv4-адрес")
		}
	}
	if server.DNSDomain != "" && !tunnelPattern.MatchString(server.DNSDomain) {
		return bad("Нужен поддомен, например t.example.com")
	}
	if !server.Local {
		if !loginPattern.MatchString(server.SSHLogin) {
			return bad("Некорректный SSH-логин")
		}
		if strings.ContainsAny(server.SSHPassword, "\r\n") || len(server.SSHPassword) > 1024 || len(server.SSHKey) > 65_536 {
			return bad("Некорректный SSH-пароль или ключ")
		}
		if server.SSHKey != "" {
			if _, err := parseSSHKey(server.SSHKey, server.SSHPassphrase); err != nil {
				return server, err
			}
		} else if server.SSHPassword == "" {
			return bad("Укажите SSH-пароль или приватный ключ")
		}
	}
	if !sameHost(previous.Host, server.Host) || previous.SSHPort != server.SSHPort {
		server.HostKey = ""
	}
	if !sameHost(previous.Host, server.Host) {
		server.Country = ""
		if !server.Local {
			server.AdminToken, server.CertPin, server.DNSKey = "", "", ""
		}
	}
	return server, nil
}

type serverView struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Host       string `json:"host"`
	Local      bool   `json:"local"`
	Country    string `json:"country"`
	SSHLogin   string `json:"ssh_login"`
	SSHPort    int    `json:"ssh_port"`
	SSHAuth    string `json:"ssh_auth"` // password, key or none (the panel's own VPS)
	HostKey    string `json:"host_key"`
	Port       int    `json:"port"`
	APIPort    int    `json:"api_port"`
	RawPort    int    `json:"raw_port"`
	Docker     bool   `json:"docker"`
	DNS1       string `json:"dns1"`
	DNS2       string `json:"dns2"`
	DNSDomain  string `json:"dns_domain"`
	Installed  bool   `json:"installed"`
	RunningJob string `json:"running_job,omitempty"`
}

func (p *panel) view(server managedServer) serverView {
	auth := "password"
	if server.Local {
		auth = "none"
	} else if server.SSHKey != "" {
		auth = "key"
	}
	return serverView{server.ID, server.Name, server.Host, server.Local, server.Country, server.SSHLogin, server.SSHPort,
		auth, server.HostKey, server.Port, server.APIPort, server.RawPort, server.Docker, server.DNS1, server.DNS2,
		server.DNSDomain, server.installed(), p.jobs.running(server.ID)}
}

// publicAddress is this VPS's own address; empty if it is behind NAT.
func publicAddress() string {
	conn, err := net.Dial("udp4", "1.1.1.1:53") // sends nothing
	if err != nil {
		return ""
	}
	defer conn.Close()
	host, _, _ := net.SplitHostPort(conn.LocalAddr().String())
	if isPrivateHost(host) {
		return ""
	}
	return host
}

func (p *panel) addServer(ctx context.Context, in serverInput) (managedServer, error) {
	server := defaultServer()
	if in.Local != nil && *in.Local {
		server.Local = true
		if in.Host == nil || strings.TrimSpace(*in.Host) == "" {
			host := publicAddress()
			if host == "" {
				return server, failure(400, "bad_request", "Не удалось определить внешний адрес этого VPS. Укажите его в поле host")
			}
			in.Host = &host
		}
	}
	if in.Host == nil {
		return server, failure(400, "bad_request", "Укажите IP или домен сервера")
	}
	server, err := in.merge(server)
	if err != nil {
		return server, err
	}
	server.ID = newUUID()
	server.Country = lookupCountry(ctx, server.Host)
	return server, p.store.add(server)
}

func lookupCountry(ctx context.Context, host string) string {
	if _, err := netip.ParseAddr(host); err != nil || isPrivateHost(host) {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://ipapi.co/"+host+"/country/", nil)
	if err != nil {
		return ""
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return ""
	}
	defer response.Body.Close()
	code := make([]byte, 3)
	n, _ := response.Body.Read(code)
	if response.StatusCode != http.StatusOK || n != 2 || code[0] < 'A' || code[0] > 'Z' || code[1] < 'A' || code[1] > 'Z' {
		return ""
	}
	return string(code[:2])
}

const readInstallation = `if ! [ -s /etc/mrtt/admin.token ] || ! [ -s /etc/mrtt/admin.crt ]; then echo absent; exit 0; fi
printf 'token|%s\n' "$(tr -d '\r\n' < /etc/mrtt/admin.token)"
printf 'pin|sha256/%s\n' "$(openssl x509 -in /etc/mrtt/admin.crt -outform DER | openssl dgst -sha256 -binary | openssl base64 -A)"
systemctl cat mrtt.service 2>/dev/null | sed -n 's/^ExecStart=\(..*\)/exec|\1/p' | tail -n 1
printf 'domain|%s\n' "$(cat /etc/mdtt/current 2>/dev/null)"
printf 'key|%s\n' "$(cat /etc/mdtt/encrypt_key.txt 2>/dev/null)"`

var (
	tokenPattern = regexp.MustCompile(`^[A-Za-z0-9._~+/=-]{16,512}$`)
	keyPattern   = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

func validPin(pin string) bool {
	digest, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(pin, "sha256/"))
	return err == nil && len(digest) == 32 && strings.HasPrefix(pin, "sha256/")
}

// connect reads the settings of an installed MRTT, so a server set up by the
// app is managed as it is: its API key is shared, never replaced.
func (p *panel) connect(ctx context.Context, id string) (managedServer, error) {
	server, err := p.store.server(id)
	if err != nil {
		return server, err
	}
	sh, err := p.shell(ctx, server)
	if err != nil {
		return server, err
	}
	defer sh.Close()
	output, err := run(ctx, sh, readInstallation, nil)
	if err != nil {
		return server, err
	}
	fields := map[string]string{}
	for _, line := range strings.Split(output, "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "|")
		fields[key] = value
	}
	if !tokenPattern.MatchString(fields["token"]) || !validPin(fields["pin"]) {
		return server, failure(409, "not_installed", "MRTT на этом сервере ещё не установлен")
	}
	return p.store.change(id, func(s *managedServer) {
		s.AdminToken, s.CertPin = fields["token"], fields["pin"]
		s.DNSDomain, s.DNSKey = "", ""
		if tunnelPattern.MatchString(fields["domain"]) && keyPattern.MatchString(fields["key"]) {
			s.DNSDomain, s.DNSKey = fields["domain"], fields["key"]
		}
		arguments := strings.Fields(fields["exec"])
		s.Docker = slices.Contains(arguments, "run") && slices.Contains(arguments, "--network")
		for i := 0; i+1 < len(arguments); i++ {
			value := arguments[i+1]
			_, portText, _ := strings.Cut(value, ":")
			port, _ := strconv.Atoi(portText)
			valid := port > 0 && port <= 65535
			switch strings.TrimPrefix(arguments[i], "-") {
			case "-listen", "listen":
				if valid {
					s.Port = port
				}
			case "-admin-listen", "admin-listen":
				if valid {
					s.APIPort = port
				}
			case "-listen-raw", "listen-raw":
				if valid {
					s.RawPort = port
				}
			case "-dns", "dns":
				s.DNS1, s.DNS2, _ = strings.Cut(value, ",")
			}
		}
	})
}

// Jobs: installation takes minutes, so it is started and then watched.

type job struct {
	ID       string  `json:"id"`
	Kind     string  `json:"kind"` // install or uninstall
	ServerID string  `json:"server_id"`
	State    string  `json:"state"` // running, done, failed or cancelled
	Progress float64 `json:"progress"`
	Message  string  `json:"message"`
	Warning  string  `json:"warning,omitempty"`
	Started  int64   `json:"started_at"`
	Finished int64   `json:"finished_at,omitempty"`
	cancel   context.CancelFunc
}

type jobList struct {
	mu   sync.Mutex
	list []*job
	wait sync.WaitGroup
}

func (j *jobList) running(server string) string {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, job := range j.list {
		if job.ServerID == server && job.State == "running" {
			return job.ID
		}
	}
	return ""
}

func (j *jobList) snapshot() []job {
	j.mu.Lock()
	defer j.mu.Unlock()
	list := make([]job, len(j.list))
	for i, item := range j.list {
		list[i] = *item
	}
	slices.Reverse(list)
	return list
}

func (j *jobList) get(id string) (job, error) {
	for _, item := range j.snapshot() {
		if item.ID == id {
			return item, nil
		}
	}
	return job{}, failure(404, "job_not_found", "Задача не найдена")
}

func (j *jobList) edit(item *job, change func(*job)) {
	j.mu.Lock()
	defer j.mu.Unlock()
	change(item)
}

func (j *jobList) stop(id string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, item := range j.list {
		if item.State == "running" && (id == "" || item.ID == id) {
			item.Message = "Отмена..."
			item.cancel()
		}
	}
}

func (j *jobList) start(kind, server string, work func(context.Context, *job) error) (job, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, item := range j.list {
		if item.ServerID == server && item.State == "running" {
			return job{}, failure(409, "busy", "На этом сервере уже идёт установка или удаление")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	item := &job{ID: randomHex(8), Kind: kind, ServerID: server, State: "running", Message: "Подключение...",
		Started: time.Now().Unix(), cancel: cancel}
	j.list = append(j.list, item)
	if len(j.list) > 100 {
		index := slices.IndexFunc(j.list, func(old *job) bool { return old.State != "running" })
		if index >= 0 {
			j.list = slices.Delete(j.list, index, index+1)
		}
	}
	j.wait.Go(func() {
		defer cancel()
		err := work(ctx, item)
		j.edit(item, func(item *job) {
			item.Finished = time.Now().Unix()
			switch {
			case err == nil:
				item.State, item.Progress, item.Message = "done", 1, "Готово"
			case ctx.Err() != nil:
				item.State, item.Message = "cancelled", "Отменено"
			default:
				item.State, item.Message = "failed", err.Error()
			}
		})
	})
	return *item, nil
}

var (
	stagingPattern = regexp.MustCompile(`^/tmp/mrtt-deploy\.[A-Za-z0-9]{8}$`)
	ansiPattern    = regexp.MustCompile("\x1b\\[[;0-9]*m")
)

// Closing the input stops the installer and its children, and it rolls back.
const watched = `exec 3<&0
setsid %s </dev/null &
installer=$!
(
    while IFS= read -r -u 3 _; do :; done
    kill -TERM -- "-$installer" 2>/dev/null || kill -TERM "$installer" 2>/dev/null || :
) &
monitor=$!
wait "$installer"
result=$?
kill "$monitor" 2>/dev/null || :
exit "$result"`

func (p *panel) install(ctx context.Context, id string, item *job) error {
	server, err := p.store.server(id)
	if err != nil {
		return err
	}
	if server.AdminToken == "" { // installed by the app: keep its API key
		if existing, err := p.adminToken(ctx, server); err != nil {
			return err
		} else {
			server.AdminToken = existing
		}
	}
	if server.AdminToken == "" {
		server.AdminToken = randomHex(32)
	}
	step := func(progress float64, message string) {
		p.jobs.edit(item, func(item *job) {
			if ctx.Err() == nil {
				item.Progress, item.Message = progress, message
			}
		})
	}
	sh, err := p.shell(ctx, server)
	if err != nil {
		return err
	}
	defer sh.Close()
	step(0.05, "Подготовка файлов...")
	arch, err := machineArch(ctx, sh)
	if err != nil {
		return err
	}
	files := []struct {
		name string
		data []byte
	}{{name: "deploy.sh"}, {name: "mrtt-server"}, {"mrtt-admin.token", []byte(server.AdminToken)}}
	if files[0].data, err = asset("deploy.sh"); err != nil {
		return err
	}
	if files[1].data, err = asset("server-linux-" + arch); err != nil {
		return err
	}
	if server.DNSDomain != "" {
		mdtt, err := asset("mdtt-server-linux-" + arch)
		if err != nil {
			return err
		}
		files = append(files, struct {
			name string
			data []byte
		}{"mdtt-server", mdtt})
	}
	step(0.06, "Загрузка на сервер...")
	staging, err := run(ctx, sh, "umask 077; mktemp -d /tmp/mrtt-deploy.XXXXXXXX", nil)
	if err != nil {
		return err
	}
	if !stagingPattern.MatchString(staging) {
		return failure(502, "command_failed", "Не удалось создать защищённый каталог на сервере")
	}
	defer run(context.WithoutCancel(ctx), sh, "rm -rf -- "+staging, nil)
	for _, file := range files {
		if err := uploadFile(ctx, sh, staging+"/"+file.name, "600", file.data); err != nil {
			return err
		}
	}
	step(0.08, "Установка...")
	sshPort := server.SSHPort
	if server.Local { // the installer keeps this port open in the firewall
		output, _ := run(ctx, sh, `sshd -T 2>/dev/null | sed -n 's/^port //p' | head -n 1`, nil)
		if port, err := strconv.Atoi(output); err == nil {
			sshPort = port
		}
	}
	dns := orDefault(server.DNS1, "1.1.1.1")
	if server.DNS2 != "" {
		dns += "," + server.DNS2
	}
	docker := 0
	if server.Docker {
		docker = 1
	}
	installer := fmt.Sprintf("env MRTT_UPLOAD_DIR=%s MRTT_DNS_SERVERS=%s MRTT_DTLS_PORT=%d MRTT_ADMIN_PORT=%d MRTT_DOCKER=%d "+
		"MRTT_SSH_PORT=%d MRTT_DNS_TUNNEL_DOMAIN=%s MRTT_RAW_PORT=%d bash %s/deploy.sh", staging, quoted(dns), server.Port,
		server.APIPort, docker, sshPort, quoted(server.DNSDomain), server.RawPort, staging)
	report := map[string]string{}
	_, err = runCommand(ctx, sh, command{script: fmt.Sprintf(watched, installer), timeout: 20 * time.Minute, stopOnEOF: true,
		onLine: func(line string) {
			line = ansiPattern.ReplaceAllString(line, "")
			key, value, _ := strings.Cut(strings.TrimSpace(line), "|")
			if key == "MRTT_PROGRESS" {
				share, message, _ := strings.Cut(value, "|")
				if progress, err := strconv.ParseFloat(share, 64); err == nil && progress >= 0 && progress <= 1 {
					step(progress, shorten(message, 200))
				}
			} else if strings.HasPrefix(key, "MRTT_") {
				report[key] = value
			}
		}})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	_, finished := report["MRTT_DEPLOY_OK"]
	if !finished || !validPin(report["MRTT_ADMIN_PIN"]) {
		switch {
		case report["MRTT_DEPLOY_ERROR"] != "":
			return failure(502, "install_failed", shorten(report["MRTT_DEPLOY_ERROR"], 240))
		case report["MRTT_DNS_ERROR"] != "":
			return failure(502, "install_failed", "MDTT: "+shorten(report["MRTT_DNS_ERROR"], 200))
		case err != nil:
			return err
		}
		return failure(502, "install_failed", "Сервис MRTT не запустился")
	}
	if text := report["MRTT_DNS_ERROR"]; text != "" {
		p.jobs.edit(item, func(item *job) { item.Warning = "MDTT не установлен: " + shorten(text, 200) })
	}
	_, err = p.store.change(id, func(s *managedServer) {
		s.AdminToken, s.CertPin, s.DNSKey = server.AdminToken, report["MRTT_ADMIN_PIN"], ""
		if keyPattern.MatchString(report["MRTT_DNS_KEY"]) {
			s.DNSKey = report["MRTT_DNS_KEY"]
		}
	})
	return err
}

func (p *panel) adminToken(ctx context.Context, server managedServer) (string, error) {
	sh, err := p.shell(ctx, server)
	if err != nil {
		return "", err
	}
	defer sh.Close()
	token, err := run(ctx, sh, "if [ -s /etc/mrtt/admin.token ]; then cat /etc/mrtt/admin.token; fi", nil)
	if err != nil || !tokenPattern.MatchString(token) {
		return "", err
	}
	return token, nil
}

func (p *panel) uninstall(ctx context.Context, id string, item *job) error {
	server, err := p.store.server(id)
	if err != nil {
		return err
	}
	script, err := asset("deploy.sh")
	if err != nil {
		return err
	}
	sh, err := p.shell(ctx, server)
	if err != nil {
		return err
	}
	defer sh.Close()
	p.jobs.edit(item, func(item *job) { item.Progress, item.Message = 0.3, "Удаление MRTT..." })
	// Not interrupted halfway: a half-removed server is worse than a slow answer.
	if _, err := runCommand(context.WithoutCancel(ctx), sh, command{stdin: script, timeout: 5 * time.Minute,
		script: fmt.Sprintf("MRTT_DTLS_PORT=%d MRTT_ADMIN_PORT=%d MRTT_SSH_PORT=%d bash -s -- uninstall",
			server.Port, server.APIPort, server.SSHPort)}); err != nil {
		return err
	}
	_, err = p.store.change(id, func(s *managedServer) { s.AdminToken, s.CertPin, s.DNSKey = "", "", "" })
	return err
}
