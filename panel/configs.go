// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"mrtt/internal/webcookies"
)

const (
	accountCommand  = serverBinary + " --provider-accounts-dir /etc/mrtt/max-accounts --provider-key-file /etc/mrtt/max.key"
	bindingRegistry = " --turn-bindings /etc/mrtt/turn-bindings.json"
	limitsCommand   = serverBinary + " --worker-limits"
	noAccountStore  = "if [ ! -d /etc/mrtt/max-accounts ] || [ ! -e /etc/mrtt/max.key ]; then echo '{}'; exit 0; fi; "
)

var accountIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// accounts: service ("vk" or "max") -> account IDs on the server.
type accounts map[string][]string

func (a accounts) flat() []string {
	list := []string{}
	for _, provider := range []string{"vk", "max"} {
		list = append(list, a[provider]...)
	}
	return list
}

func (a accounts) validate() error {
	for provider, ids := range a {
		if provider != "vk" && provider != "max" {
			return failure(400, "bad_request", "accounts: известны только vk и max")
		}
		for i, id := range ids {
			if !accountIDPattern.MatchString(id) || slices.Contains(ids[:i], id) {
				return failure(400, "bad_request", "Некорректный или повторный ID аккаунта: "+shorten(id, 64))
			}
		}
	}
	return nil
}

func (a accounts) equal(b accounts) bool { return slices.Equal(a.flat(), b.flat()) }

func splitAccounts(joined map[string]string) accounts {
	result := accounts{}
	for provider, ids := range joined {
		if ids != "" {
			result[provider] = strings.Split(ids, ",")
		}
	}
	return result
}

func joinAccounts(list accounts) map[string]string {
	result := map[string]string{}
	for provider, ids := range list {
		if len(ids) != 0 {
			result[provider] = strings.Join(ids, ",")
		}
	}
	return result
}

func (p *panel) listAccounts(ctx context.Context, sh shell) (map[string]string, error) {
	output, err := run(ctx, sh, "test -x "+serverBinary+" || { echo 'MRTT не установлен на VPS' >&2; exit 1; }; "+
		"if [ ! -e /etc/mrtt/max-accounts ] && [ ! -e /etc/mrtt/max.key ]; then echo '{}'; else "+
		accountCommand+" --provider-list; fi", nil)
	if err != nil {
		return nil, err
	}
	result := map[string]string{}
	if json.Unmarshal([]byte(output), &result) != nil {
		return nil, failure(502, "server_error", "Сервер вернул некорректный список аккаунтов. Проверьте версию MRTT на VPS")
	}
	return result, nil
}

func loadBindings(ctx context.Context, sh shell, passwords []string) ([]accounts, error) {
	var reply []map[string]string
	if err := serverJSON(ctx, sh, serverBinary+bindingRegistry+" --list-turn-bindings", map[string]any{"passwords": passwords}, &reply); err != nil {
		return nil, err
	}
	if len(reply) != len(passwords) {
		return nil, failure(502, "server_error", "Сервер вернул неполный список привязок")
	}
	result := make([]accounts, len(reply))
	for i := range reply {
		result[i] = splitAccounts(reply[i])
	}
	return result, nil
}

func loadProviders(ctx context.Context, sh shell, passwords []string) ([]string, error) {
	var reply struct {
		Defaults []string `json:"defaults"`
	}
	if err := serverJSON(ctx, sh, limitsCommand, map[string]any{"op": "get", "passwords": passwords}, &reply); err != nil {
		return nil, err
	}
	if len(reply.Defaults) != len(passwords) {
		return nil, failure(502, "server_error", "Сервер вернул неполный список сервисов")
	}
	return reply.Defaults, nil
}

func setProvider(ctx context.Context, sh shell, password, provider string) error {
	return serverJSON(ctx, sh, limitsCommand, map[string]any{"op": "default", "password": password, "provider": provider}, nil)
}

// bindAccounts replaces the accounts of a config; an empty list unbinds it. Its link does not change.
func bindAccounts(ctx context.Context, sh shell, server managedServer, password string, list accounts, days int) error {
	command := accountCommand + bindingRegistry + " --issue-turn-binding"
	if len(list.flat()) == 0 {
		command = noAccountStore + command
	}
	return serverJSON(ctx, sh, command, map[string]any{"accounts": list.flat(), "days": days, "password": password,
		"peer": net.JoinHostPort(hostOf(server.Host), strconv.Itoa(server.Port))}, nil)
}

// bindingDays is how long the binding of a config lasts: the server caps it at a year.
func bindingDays(expiresAt int64) int {
	if expiresAt == 0 {
		return 365
	}
	left := (expiresAt - time.Now().Unix() + 86_399) / 86_400
	return int(min(max(left, 1), 365))
}

type configView struct {
	ID             string   `json:"id"`
	Label          string   `json:"label"`
	Password       string   `json:"password"`
	Link           string   `json:"link"`
	Enabled        bool     `json:"enabled"`
	ExpiresAt      int64    `json:"expires_at"`
	MaxDevices     int      `json:"max_devices"`
	Devices        []string `json:"devices"`
	ActiveDevices  int      `json:"active_devices"`
	Subscriptions  []string `json:"subscriptions"`
	DownBytes      int64    `json:"down_bytes"`
	UpBytes        int64    `json:"up_bytes"`
	Accounts       accounts `json:"accounts"`
	Provider       string   `json:"provider"`
	Exit           string   `json:"exit"`
	RoutingProfile string   `json:"routing_profile"`
}

func (p *panel) viewConfigs(ctx context.Context, server managedServer, entries []adminPassword) (views []configView, state exitState, warnings []string) {
	passwords := make([]string, len(entries))
	for i, entry := range entries {
		passwords[i] = entry.Password
	}
	bound, providers := make([]accounts, len(entries)), make([]string, len(entries))
	warnings = []string{}
	if sh, err := p.shell(ctx, server); err != nil {
		warnings = append(warnings, "Аккаунты и выходы не загружены: "+err.Error())
	} else {
		defer sh.Close()
		if list, err := loadBindings(ctx, sh, passwords); err == nil {
			bound = list
		} else {
			warnings = append(warnings, "Аккаунты конфигов не загружены: "+err.Error())
		}
		if list, err := loadProviders(ctx, sh, passwords); err == nil {
			providers = list
		} else {
			warnings = append(warnings, "Сервисы по умолчанию не загружены: "+err.Error())
		}
		if loaded, err := loadExits(ctx, sh, passwords); err == nil {
			state = loaded
		} else {
			warnings = append(warnings, "Выходы не загружены: "+err.Error())
		}
	}
	views = make([]configView, len(entries))
	for i, entry := range entries {
		view := configView{ID: configID(entry.Password), Label: entry.Label, Password: entry.Password,
			Link: profileLink(server, entry, providers[i]), Enabled: !entry.Deactivated, ExpiresAt: entry.ExpiresAt,
			MaxDevices: max(entry.MaxDevices, 0), Devices: entry.DeviceIDs, ActiveDevices: entry.ActiveDevices,
			Subscriptions: entry.SubscriptionSlots, DownBytes: entry.DownBytes, UpBytes: entry.UpBytes,
			Accounts: bound[i], Provider: providers[i]}
		if view.Accounts == nil {
			view.Accounts = accounts{}
		}
		if view.Devices == nil {
			view.Devices = []string{}
		}
		if view.Subscriptions == nil {
			view.Subscriptions = []string{}
		}
		if len(state.Configs) == len(entries) {
			view.Exit = state.Configs[i]
		}
		if len(state.RoutingConfigs) == len(entries) {
			view.RoutingProfile = state.RoutingConfigs[i]
		}
		views[i] = view
	}
	slices.SortFunc(views, func(a, b configView) int {
		if order := strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)); order != 0 {
			return order
		}
		return strings.Compare(a.Password, b.Password)
	})
	return views, state, warnings
}

func (p *panel) viewConfig(ctx context.Context, server managedServer, entry adminPassword) configView {
	views, _, _ := p.viewConfigs(ctx, server, []adminPassword{entry})
	return views[0]
}

type configInput struct {
	Label          *string   `json:"label"`
	Days           *int      `json:"days"`
	MaxDevices     *int      `json:"max_devices"`
	Enabled        *bool     `json:"enabled"`
	Accounts       *accounts `json:"accounts"`
	Provider       *string   `json:"provider"`
	Exit           *string   `json:"exit"`
	RoutingProfile *string   `json:"routing_profile"`
}

func (in configInput) validate() error {
	if in.Label != nil {
		if *in.Label = strings.TrimSpace(*in.Label); *in.Label == "" || len(*in.Label) > 256 {
			return failure(400, "bad_request", "Укажите имя конфига")
		}
	}
	if in.Days != nil && (*in.Days < 0 || *in.Days > 365) {
		return failure(400, "bad_request", "days: от 0 (бессрочно) до 365")
	}
	if in.MaxDevices != nil && (*in.MaxDevices < 0 || *in.MaxDevices > 10000) {
		return failure(400, "bad_request", "max_devices: 0 (без лимита) или больше")
	}
	if in.Provider != nil && *in.Provider != "vk" && *in.Provider != "max" {
		return failure(400, "bad_request", "provider: vk или max")
	}
	if in.Accounts != nil {
		return in.Accounts.validate()
	}
	return nil
}

func deviceLimit(value int) int {
	if value == 0 {
		return -1
	}
	return value
}

// apply writes the settings that live next to the config rather than in it.
func (in configInput) apply(ctx context.Context, sh shell, server managedServer, password string, days int) error {
	if in.Accounts != nil {
		if err := bindAccounts(ctx, sh, server, password, *in.Accounts, days); err != nil {
			return err
		}
	}
	if in.Provider != nil {
		if err := setProvider(ctx, sh, password, *in.Provider); err != nil {
			return err
		}
	}
	if in.Exit != nil {
		if err := setConfigExits(ctx, sh, []string{password}, *in.Exit); err != nil {
			return err
		}
	}
	if in.RoutingProfile != nil {
		return exitsRequest(ctx, sh, map[string]any{"op": "routing-config", "password": password, "routing_id": *in.RoutingProfile}, nil)
	}
	return nil
}

func (in configInput) needsShell() bool {
	return in.Accounts != nil || in.Provider != nil || in.Exit != nil || in.RoutingProfile != nil
}

func (p *panel) createConfig(ctx context.Context, server managedServer, in configInput) (configView, error) {
	if err := in.validate(); err != nil {
		return configView{}, err
	}
	if in.Label == nil {
		return configView{}, failure(400, "bad_request", "Укажите имя конфига (label)")
	}
	days, devices := 30, -1
	if in.Days != nil {
		days = *in.Days
	}
	if in.MaxDevices != nil {
		devices = deviceLimit(*in.MaxDevices)
	}
	if in.Exit != nil {
		exit, err := p.resolveExit(ctx, server, *in.Exit)
		if err != nil {
			return configView{}, err
		}
		in.Exit = &exit
	}
	entry, err := p.createPassword(ctx, server, *in.Label, days, devices)
	if err != nil {
		return configView{}, err
	}
	err = func() error {
		if in.needsShell() {
			sh, err := p.shell(ctx, server)
			if err != nil {
				return err
			}
			defer sh.Close()
			if err := in.apply(ctx, sh, server, entry.Password, bindingDays(entry.ExpiresAt)); err != nil {
				return err
			}
		}
		if in.Enabled != nil && !*in.Enabled {
			return p.admin(ctx, server, http.MethodPost, "/admin/passwords/deactivate", url.Values{"password": {entry.Password}}, &entry)
		}
		return nil
	}()
	if err != nil {
		p.deletePassword(context.WithoutCancel(ctx), server, entry.Password)
		return configView{}, err
	}
	return p.viewConfig(ctx, server, entry), nil
}

func (p *panel) updateConfig(ctx context.Context, server managedServer, id string, in configInput) (configView, error) {
	if err := in.validate(); err != nil {
		return configView{}, err
	}
	entry, err := p.password(ctx, server, id)
	if err != nil {
		return configView{}, err
	}
	if in.Exit != nil {
		exit, err := p.resolveExit(ctx, server, *in.Exit)
		if err != nil {
			return configView{}, err
		}
		in.Exit = &exit
	}
	form := url.Values{"password": {entry.Password}}
	if in.Label != nil {
		form.Set("label", *in.Label)
	}
	if in.MaxDevices != nil {
		form.Set("max_devices", strconv.Itoa(deviceLimit(*in.MaxDevices)))
	}
	if in.Days != nil {
		form.Set("days", strconv.Itoa(*in.Days))
	}
	if len(form) > 1 {
		if err := p.admin(ctx, server, http.MethodPost, "/admin/passwords/update", form, &entry); err != nil {
			return configView{}, err
		}
	}
	if in.Enabled != nil && *in.Enabled == entry.Deactivated {
		action := "deactivate"
		if *in.Enabled {
			action = "activate"
		}
		if err := p.admin(ctx, server, http.MethodPost, "/admin/passwords/"+action, url.Values{"password": {entry.Password}}, &entry); err != nil {
			return configView{}, err
		}
	}
	if in.needsShell() {
		sh, err := p.shell(ctx, server)
		if err == nil {
			err = in.apply(ctx, sh, server, entry.Password, bindingDays(entry.ExpiresAt))
			sh.Close()
		}
		if err != nil {
			if len(form) > 1 || in.Enabled != nil {
				return configView{}, failure(502, "partly_saved", "Название, срок и лимит сохранены, остальное не применено: "+err.Error())
			}
			return configView{}, err
		}
	}
	return p.viewConfig(ctx, server, entry), nil
}

type bulkResult struct {
	Applied int               `json:"applied"`
	Total   int               `json:"total"`
	Failed  map[string]string `json:"failed"` // label -> reason
}

// bindAll gives every config of the server the same accounts and default service.
func (p *panel) bindAll(ctx context.Context, server managedServer, list accounts, provider string) (bulkResult, error) {
	result := bulkResult{Failed: map[string]string{}}
	if err := (configInput{Accounts: &list, Provider: &provider}).validate(); err != nil {
		return result, err
	}
	entries, err := p.passwords(ctx, server)
	if err != nil {
		return result, err
	}
	sh, err := p.shell(ctx, server)
	if err != nil {
		return result, err
	}
	defer sh.Close()
	result.Total = len(entries)
	for _, entry := range entries {
		err := bindAccounts(ctx, sh, server, entry.Password, list, bindingDays(entry.ExpiresAt))
		if err == nil {
			err = setProvider(ctx, sh, entry.Password, provider)
		}
		if err != nil {
			name := entry.Label
			if name == "" {
				name = configID(entry.Password)
			}
			result.Failed[name] = err.Error()
			continue
		}
		result.Applied++
	}
	return result, nil
}

// accountInput is a signed-in session of the owner's account. For vk only the
// cookies of login.vk.ru are needed: the token is taken with them.
type accountInput struct {
	ID        string            `json:"id"`
	Provider  string            `json:"provider"`
	Cookies   string            `json:"cookies,omitempty"`
	Token     string            `json:"token,omitempty"`
	DeviceID  string            `json:"device_id,omitempty"`
	GroupID   string            `json:"group_id,omitempty"`
	UserAgent map[string]string `json:"user_agent,omitempty"`
}

var groupPattern = regexp.MustCompile(`^-[0-9]{1,62}$`)

func (p *panel) importAccount(ctx context.Context, server managedServer, in accountInput) error {
	if !accountIDPattern.MatchString(in.ID) {
		return failure(400, "bad_request", "ID аккаунта: до 64 латинских букв, цифр, - и _")
	}
	var record map[string]any
	switch in.Provider {
	case "vk":
		cookies := strings.TrimSpace(in.Cookies)
		if len(cookies) > 7 && strings.EqualFold(cookies[:7], "cookie:") {
			cookies = strings.TrimSpace(cookies[7:])
		}
		if cookies == "" || len(cookies) > webcookies.Limit || strings.ContainsAny(cookies, "\r\n") {
			return failure(400, "bad_request", "Вставьте значение заголовка Cookie одной строкой")
		}
		token, cookies, err := p.vkToken(ctx, cookies)
		if err != nil {
			return err
		}
		record = map[string]any{"transport": "vk", "token": token, "device_id": newUUID(), "cookies": cookies}
	case "max":
		if len(in.Token) < 32 || len(in.Token) > 8192 || strings.ContainsAny(in.Token, " \t\r\n") ||
			len(in.DeviceID) < 4 || len(in.DeviceID) > 128 {
			return failure(400, "bad_request", "В данных входа нет токена или ID устройства. Войдите в аккаунт и повторите")
		}
		// Groups have negative IDs: a private chat must never become the call group.
		if !groupPattern.MatchString(in.GroupID) {
			return failure(400, "bad_request", "Откройте группу, а не личный чат, и повторите")
		}
		agent := map[string]string{"deviceType": "WEB", "pushDeviceType": "WEBPUSH", "appVersion": "26.10.3",
			"deviceName": "Chrome", "osVersion": "Windows"}
		for _, key := range []string{"headerUserAgent", "locale", "deviceLocale", "screen", "timezone"} {
			agent[key] = shorten(in.UserAgent[key], 512)
		}
		record = map[string]any{"transport": "web", "group_id": in.GroupID, "token": in.Token,
			"device_id": in.DeviceID, "user_agent": agent}
	default:
		return failure(400, "bad_request", "provider: vk или max")
	}
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	sh, err := p.shell(ctx, server)
	if err != nil {
		return err
	}
	defer sh.Close()
	// The same steps as in the app (MaxOwnerDialog.kt): the first account creates the store.
	_, err = runCommand(ctx, sh, command{stdin: data, timeout: 2 * time.Minute, script: `set -eu
umask 077
test -x ` + serverBinary + `
systemctl is-active --quiet mrtt || { echo 'MRTT на сервере не запущен' >&2; exit 1; }
exec 9>/run/lock/mrtt-max-owner
flock -x 9
restart=0
test -f /etc/mrtt/turn-bindings.json && test -d /etc/mrtt/max-accounts || restart=1
install -d -m 0700 /etc/mrtt/max-accounts
if [ ! -e /etc/mrtt/max.key ]; then
    key=$(mktemp /etc/mrtt/.max-key.XXXXXXXX)
    trap 'rm -f -- "$key"' EXIT
    openssl rand -base64 32 > "$key"
    mv -T -- "$key" /etc/mrtt/max.key
fi
` + accountCommand + ` --provider-import '` + in.ID + `'
if [ ! -e /etc/mrtt/turn-bindings.json ]; then
    registry=$(mktemp /etc/mrtt/.bindings.XXXXXXXX)
    printf '%s\n' '{"grants":{}}' > "$registry"
    mv -T -- "$registry" /etc/mrtt/turn-bindings.json
fi
if [ "$restart" = 1 ]; then
    if grep -q -- '-turn-bindings' /etc/systemd/system/mrtt.service; then systemctl restart mrtt; else echo MRTT_REINSTALL; fi
fi
systemctl is-active --quiet mrtt`})
	return err
}

func (p *panel) removeAccount(ctx context.Context, server managedServer, id string) error {
	if !accountIDPattern.MatchString(id) {
		return failure(400, "bad_request", "Некорректный ID аккаунта")
	}
	sh, err := p.shell(ctx, server)
	if err != nil {
		return err
	}
	defer sh.Close()
	_, err = run(ctx, sh, accountCommand+bindingRegistry+" --provider-remove '"+id+"'", nil)
	return err
}

// vkToken asks for the web version's token the way the site itself does, and returns the cookies as VK renewed them.
func (p *panel) vkToken(ctx context.Context, cookies string) (string, string, error) {
	client := &http.Client{Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, domain := range []string{"vk.ru", "vk.com"} {
		form := url.Values{"version": {"1"}, "app_id": {"6287487"}, "access_token": {""}}
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://login."+domain+"/?act=web_token", strings.NewReader(form.Encode()))
		if err != nil {
			return "", "", err
		}
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Cookie", cookies)
		request.Header.Set("Origin", "https://"+domain)
		request.Header.Set("Referer", "https://"+domain+"/")
		request.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36")
		response, err := client.Do(request)
		if err != nil {
			continue
		}
		var answer struct {
			Data struct {
				Token string `json:"access_token"`
			} `json:"data"`
		}
		err = json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&answer)
		response.Body.Close()
		if err == nil && answer.Data.Token != "" && len(answer.Data.Token) <= 8192 {
			return answer.Data.Token, webcookies.Renew(cookies, response, "remixsid"), nil
		}
	}
	return "", "", failure(422, "account_session", "Сервис не принял эту сессию. Войдите в аккаунт ещё раз и скопируйте Cookie заново")
}
