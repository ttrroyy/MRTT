package main

// Управление сервером из приложения, как в MRTT 1.0: правила маршрутизации,
// группы конфигов с правилом, сброс трафика и локальный SOCKS5 на VPS.

import (
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

//go:embed ru_domains.txt
var ruDomainsTemplate string

// The built-in RU domain list behind template_domains when no --routing-template is given.
func builtinRoutingTemplate() []string {
	var hosts []string
	for _, line := range strings.Split(ruDomainsTemplate, "\n") {
		host, _, _ := strings.Cut(line, "#")
		if host = strings.ToLower(strings.TrimSpace(host)); host != "" {
			hosts = append(hosts, host)
		}
	}
	return hosts
}

type routingRule struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	appRouting
}

type clientGroup struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	RoutingRuleID string `json:"routing_rule_id,omitempty"`
}

type localProxyProfile struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Port     int    `json:"port"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
}

type localProxyState struct {
	ActiveProfileID string              `json:"active_profile_id"`
	Profiles        []localProxyProfile `json:"profiles"`
}

func (s *localProxyState) active() *localProxyProfile {
	if s == nil || s.ActiveProfileID == "" {
		return nil
	}
	for i := range s.Profiles {
		if s.Profiles[i].ID == s.ActiveProfileID {
			return &s.Profiles[i]
		}
	}
	return nil
}

// effectiveRoutingLocked: the config's own rule (set by the panel) wins, then the rule of its group.
func effectiveRoutingLocked(entry *PasswordEntry) *appRouting {
	if entry == nil {
		return nil
	}
	if entry.AppRouting != nil || entry.GroupID == "" {
		return entry.AppRouting
	}
	for _, group := range db.Groups {
		if group.ID != entry.GroupID {
			continue
		}
		for _, rule := range db.RoutingRules {
			if rule.ID == group.RoutingRuleID {
				raw, _ := json.Marshal(rule.appRouting)
				expanded, err := appRoutingOptions(raw, nil, builtinRoutingTemplate())
				if err == nil {
					return expanded
				}
			}
		}
	}
	return nil
}

func newManageID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// adminJSON checks the method and token and reads a JSON body (at most 256 KiB) into v.
func adminJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	setAdminCORSHeaders(w, "GET, POST")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return false
	}
	if !adminAuthorized(r) {
		writeAdminError(w, http.StatusUnauthorized, "unauthorized")
		return false
	}
	if r.Method == http.MethodGet || v == nil {
		return true
	}
	if r.Method != http.MethodPost {
		writeAdminError(w, http.StatusMethodNotAllowed, "method not allowed")
		return false
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 256<<10+1))
	if err != nil || len(body) > 256<<10 || json.Unmarshal(body, v) != nil {
		writeAdminError(w, http.StatusBadRequest, "ожидается JSON")
		return false
	}
	return true
}

func validName(name string) bool {
	name = strings.TrimSpace(name)
	return name != "" && len(name) <= 64 && !strings.ContainsAny(name, "\r\n")
}

// GET — rules; POST {id?, name, apps_mode, ...} — create or update; POST /delete {id}.
func handleAdminRoutingRules(w http.ResponseWriter, r *http.Request) {
	var in routingRule
	if !adminJSON(w, r, &in) {
		return
	}
	dbMutex.Lock()
	defer dbMutex.Unlock()
	if r.Method == http.MethodPost {
		if !validName(in.Name) {
			writeAdminError(w, http.StatusBadRequest, "нужно имя правила до 64 символов")
			return
		}
		raw, _ := json.Marshal(in.appRouting)
		if _, err := appRoutingOptions(raw, nil, builtinRoutingTemplate()); err != nil {
			writeAdminError(w, http.StatusBadRequest, err.Error())
			return
		}
		in.Name = strings.TrimSpace(in.Name)
		if in.ID == "" {
			if len(db.RoutingRules) >= 64 {
				writeAdminError(w, http.StatusConflict, "не больше 64 правил")
				return
			}
			in.ID = newManageID()
			db.RoutingRules = append(db.RoutingRules, in)
		} else if i := ruleIndexLocked(in.ID); i >= 0 {
			db.RoutingRules[i] = in
		} else {
			writeAdminError(w, http.StatusNotFound, "правило не найдено")
			return
		}
		saveDB()
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"rules": nonNil(db.RoutingRules)})
}

func handleAdminRoutingRuleDelete(w http.ResponseWriter, r *http.Request) {
	var in struct{ ID string }
	if !adminJSON(w, r, &in) {
		return
	}
	dbMutex.Lock()
	defer dbMutex.Unlock()
	if i := ruleIndexLocked(in.ID); i >= 0 {
		db.RoutingRules = append(db.RoutingRules[:i], db.RoutingRules[i+1:]...)
		for j := range db.Groups {
			if db.Groups[j].RoutingRuleID == in.ID {
				db.Groups[j].RoutingRuleID = ""
			}
		}
		saveDB()
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"rules": nonNil(db.RoutingRules)})
}

func ruleIndexLocked(id string) int {
	for i, rule := range db.RoutingRules {
		if rule.ID == id {
			return i
		}
	}
	return -1
}

func groupIndexLocked(id string) int {
	for i, group := range db.Groups {
		if group.ID == id {
			return i
		}
	}
	return -1
}

func nonNil[T any](list []T) []T {
	if list == nil {
		return []T{}
	}
	return list
}

// GET — groups; POST {id?, name, routing_rule_id} — create or update.
func handleAdminGroups(w http.ResponseWriter, r *http.Request) {
	var in clientGroup
	if !adminJSON(w, r, &in) {
		return
	}
	dbMutex.Lock()
	defer dbMutex.Unlock()
	if r.Method == http.MethodPost {
		if !validName(in.Name) || (in.RoutingRuleID != "" && ruleIndexLocked(in.RoutingRuleID) < 0) {
			writeAdminError(w, http.StatusBadRequest, "нужно имя группы и существующее правило")
			return
		}
		in.Name = strings.TrimSpace(in.Name)
		if in.ID == "" {
			if len(db.Groups) >= 64 {
				writeAdminError(w, http.StatusConflict, "не больше 64 групп")
				return
			}
			in.ID = newManageID()
			db.Groups = append(db.Groups, in)
		} else if i := groupIndexLocked(in.ID); i >= 0 {
			db.Groups[i] = in
		} else {
			writeAdminError(w, http.StatusNotFound, "группа не найдена")
			return
		}
		saveDB()
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"groups": nonNil(db.Groups)})
}

func handleAdminGroupDelete(w http.ResponseWriter, r *http.Request) {
	var in struct{ ID string }
	if !adminJSON(w, r, &in) {
		return
	}
	dbMutex.Lock()
	defer dbMutex.Unlock()
	if i := groupIndexLocked(in.ID); i >= 0 {
		db.Groups = append(db.Groups[:i], db.Groups[i+1:]...)
		for _, entry := range db.Passwords {
			if entry != nil && entry.GroupID == in.ID {
				entry.GroupID = ""
			}
		}
		saveDB()
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"groups": nonNil(db.Groups)})
}

// POST {passwords:[...], group_id} — move configs into a group ("" takes them out).
func handleAdminPasswordsGroup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Passwords []string `json:"passwords"`
		GroupID   string   `json:"group_id"`
	}
	if !adminJSON(w, r, &in) || r.Method != http.MethodPost {
		if r.Method == http.MethodGet {
			writeAdminError(w, http.StatusMethodNotAllowed, "method not allowed")
		}
		return
	}
	dbMutex.Lock()
	defer dbMutex.Unlock()
	if in.GroupID != "" && groupIndexLocked(in.GroupID) < 0 {
		writeAdminError(w, http.StatusNotFound, "группа не найдена")
		return
	}
	for _, pass := range in.Passwords {
		if entry := db.Passwords[pass]; entry != nil {
			entry.GroupID = in.GroupID
		}
	}
	saveDB()
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// POST {passwords:[...]} — zero the traffic counters ("" in the list is the owner's config).
func handleAdminResetTraffic(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Passwords []string `json:"passwords"`
	}
	if !adminJSON(w, r, &in) || r.Method != http.MethodPost {
		if r.Method == http.MethodGet {
			writeAdminError(w, http.StatusMethodNotAllowed, "method not allowed")
		}
		return
	}
	dbMutex.Lock()
	defer dbMutex.Unlock()
	flushRawDeviceTrafficLocked()
	for _, pass := range in.Passwords {
		if pass == "" {
			pass = db.MainPassword
		}
		if entry := db.Passwords[pass]; entry != nil {
			entry.DownBytes, entry.UpBytes = 0, 0
		}
		owner := wrapKeyID(pass)
		for id, device := range db.Devices {
			if device == nil {
				continue
			}
			if claimed, valid := deviceOwnerIDLocked(id); valid && claimed == owner {
				device.DownBytes, device.UpBytes = 0, 0
			}
		}
	}
	if err := saveDB(); err != nil {
		writeAdminError(w, http.StatusInternalServerError, "failed to save access database")
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type localProxyView struct {
	localProxyState
	PortListening bool   `json:"port_listening"`
	Error         string `json:"error,omitempty"`
}

func localProxyViewLocked() localProxyView {
	view := localProxyView{localProxyState: localProxyState{Profiles: []localProxyProfile{}}}
	if db.LocalProxy != nil {
		view.ActiveProfileID = db.LocalProxy.ActiveProfileID
		view.Profiles = nonNil(db.LocalProxy.Profiles)
	}
	if active := db.LocalProxy.active(); active != nil {
		if conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(active.Port)), time.Second); err == nil {
			conn.Close()
			view.PortListening = true
		}
	}
	view.Error = localProxyRuntime.lastError()
	return view
}

// GET — profiles; POST {id?, name, port, username, password} — create or update.
func handleAdminLocalProxy(w http.ResponseWriter, r *http.Request) {
	var in localProxyProfile
	if !adminJSON(w, r, &in) {
		return
	}
	dbMutex.Lock()
	defer dbMutex.Unlock()
	if r.Method == http.MethodPost {
		if !validName(in.Name) || in.Port < 1 || in.Port > 65535 || len(in.Username) > 255 || len(in.Password) > 255 ||
			(in.Username == "") != (in.Password == "") {
			writeAdminError(w, http.StatusBadRequest, "нужны имя, порт 1-65535 и логин с паролем вместе (до 255 символов)")
			return
		}
		in.Name = strings.TrimSpace(in.Name)
		if db.LocalProxy == nil {
			db.LocalProxy = &localProxyState{}
		}
		profiles := db.LocalProxy.Profiles
		if in.ID == "" {
			if len(profiles) >= 16 {
				writeAdminError(w, http.StatusConflict, "не больше 16 профилей")
				return
			}
			in.ID = newManageID()
			db.LocalProxy.Profiles = append(profiles, in)
		} else {
			found := false
			for i := range profiles {
				if profiles[i].ID == in.ID {
					profiles[i], found = in, true
				}
			}
			if !found {
				writeAdminError(w, http.StatusNotFound, "профиль не найден")
				return
			}
		}
		saveDB()
		if db.LocalProxy.ActiveProfileID == in.ID {
			localProxyRuntime.apply(db.LocalProxy.active())
		}
	}
	writeAdminJSON(w, http.StatusOK, localProxyViewLocked())
}

// POST {id} — delete a profile; the active one is switched off first.
func handleAdminLocalProxyDelete(w http.ResponseWriter, r *http.Request) {
	var in struct{ ID string }
	if !adminJSON(w, r, &in) {
		return
	}
	dbMutex.Lock()
	defer dbMutex.Unlock()
	if db.LocalProxy != nil {
		if db.LocalProxy.ActiveProfileID == in.ID {
			db.LocalProxy.ActiveProfileID = ""
			localProxyRuntime.apply(nil)
		}
		kept := db.LocalProxy.Profiles[:0]
		for _, p := range db.LocalProxy.Profiles {
			if p.ID != in.ID {
				kept = append(kept, p)
			}
		}
		db.LocalProxy.Profiles = kept
		saveDB()
	}
	writeAdminJSON(w, http.StatusOK, localProxyViewLocked())
}

// POST {id} — send the clients' traffic through this profile; {id:""} switches the proxy off.
func handleAdminLocalProxyActivate(w http.ResponseWriter, r *http.Request) {
	var in struct{ ID string }
	if !adminJSON(w, r, &in) {
		return
	}
	dbMutex.Lock()
	defer dbMutex.Unlock()
	if db.LocalProxy == nil {
		db.LocalProxy = &localProxyState{}
	}
	previous := db.LocalProxy.ActiveProfileID
	db.LocalProxy.ActiveProfileID = in.ID
	if in.ID != "" && db.LocalProxy.active() == nil {
		db.LocalProxy.ActiveProfileID = previous
		writeAdminError(w, http.StatusNotFound, "профиль не найден")
		return
	}
	if err := localProxyRuntime.apply(db.LocalProxy.active()); err != nil {
		db.LocalProxy.ActiveProfileID = ""
		localProxyRuntime.apply(nil)
		saveDB()
		writeAdminError(w, http.StatusInternalServerError, err.Error())
		return
	}
	saveDB()
	writeAdminJSON(w, http.StatusOK, localProxyViewLocked())
}

var errLocalProxyUnsupported = errors.New("локальный прокси недоступен: сервер запущен с --no-nat")

func registerManageAPIRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/admin/routing-rules", handleAdminRoutingRules)
	mux.HandleFunc("/admin/routing-rules/delete", handleAdminRoutingRuleDelete)
	mux.HandleFunc("/admin/groups", handleAdminGroups)
	mux.HandleFunc("/admin/groups/delete", handleAdminGroupDelete)
	mux.HandleFunc("/admin/passwords/group", handleAdminPasswordsGroup)
	mux.HandleFunc("/admin/passwords/reset-traffic", handleAdminResetTraffic)
	mux.HandleFunc("/admin/local-proxy", handleAdminLocalProxy)
	mux.HandleFunc("/admin/local-proxy/delete", handleAdminLocalProxyDelete)
	mux.HandleFunc("/admin/local-proxy/activate", handleAdminLocalProxyActivate)
}
