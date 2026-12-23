// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// apiError is what a request answers with: {"error": {code, message, details}}.
type apiError struct {
	Status  int            `json:"-"`
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

func (e *apiError) Error() string { return e.Message }

func failure(status int, code, message string) *apiError {
	return &apiError{Status: status, Code: code, Message: message}
}

func newUUID() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, err error) {
	var known *apiError
	if !errors.As(err, &known) {
		log.Printf("[API] %v", err)
		known = failure(500, "internal", "Внутренняя ошибка панели. Подробности в журнале: journalctl -u mrtt-panel")
	}
	writeJSON(w, known.Status, map[string]any{"error": known})
}

func readJSON(w http.ResponseWriter, r *http.Request, target any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		if errors.Is(err, io.EOF) {
			return failure(400, "bad_request", "Нужен JSON в теле запроса")
		}
		return failure(400, "bad_request", "Некорректный JSON: "+shorten(err.Error(), 200))
	}
	return nil
}

// Sign-in: a token in Authorization for programs, a session cookie for the page.
// Tokens are 256 random bits, so guessing needs no throttling, and a lockout
// would only let strangers keep the owner out.

const (
	sessionCookie = "mrtt_session"
	sessionAge    = 7 * 24 * time.Hour
)

type session struct {
	tokenID string
	expires time.Time
}

type gate struct {
	store    *store
	mu       sync.Mutex
	sessions map[string]session // by the hash of the cookie
}

func (g *gate) check(secret string) (accessToken, bool, error) {
	tokens, err := g.store.tokens()
	hash := digestHex(secret)
	for _, token := range tokens {
		if subtle.ConstantTimeCompare([]byte(token.Hash), []byte(hash)) == 1 {
			return token, true, err
		}
	}
	return accessToken{}, false, err
}

func (g *gate) identify(r *http.Request) (accessToken, error) {
	unauthorized := failure(401, "unauthorized", "Нужен ключ доступа")
	if header := r.Header.Get("Authorization"); header != "" {
		secret, ok := strings.CutPrefix(header, "Bearer ")
		token, valid, err := g.check(strings.TrimSpace(secret))
		if err != nil {
			return accessToken{}, err
		}
		if !ok || !valid {
			return accessToken{}, unauthorized
		}
		return token, nil
	}
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return accessToken{}, unauthorized
	}
	key := digestHex(cookie.Value)
	g.mu.Lock()
	active, ok := g.sessions[key]
	if ok && time.Now().After(active.expires) {
		delete(g.sessions, key)
		ok = false
	}
	g.mu.Unlock()
	if !ok {
		return accessToken{}, unauthorized
	}
	tokens, err := g.store.tokens() // a revoked token ends its sessions
	if err != nil {
		return accessToken{}, err
	}
	for _, token := range tokens {
		if token.ID == active.tokenID {
			return token, nil
		}
	}
	return accessToken{}, unauthorized
}

func setCookie(w http.ResponseWriter, r *http.Request, value string, age int) {
	secure := r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: value, Path: "/", MaxAge: age,
		HttpOnly: true, Secure: secure, SameSite: http.SameSiteStrictMode})
}

func (g *gate) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	if err := readJSON(w, r, &in); err != nil {
		writeError(w, err)
		return
	}
	token, ok, err := g.check(strings.TrimSpace(in.Token))
	if err != nil {
		writeError(w, err)
		return
	}
	if !ok {
		writeError(w, failure(401, "unauthorized", "Ключ не подошёл"))
		return
	}
	value := randomHex(32)
	g.mu.Lock()
	for key, old := range g.sessions {
		if time.Now().After(old.expires) {
			delete(g.sessions, key)
		}
	}
	g.sessions[digestHex(value)] = session{token.ID, time.Now().Add(sessionAge)}
	g.mu.Unlock()
	setCookie(w, r, value, int(sessionAge.Seconds()))
	writeJSON(w, 200, map[string]any{"name": token.Name, "scope": token.Scope, "version": version})
}

func (g *gate) logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		g.mu.Lock()
		delete(g.sessions, digestHex(cookie.Value))
		g.mu.Unlock()
	}
	setCookie(w, r, "", -1)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

type tokenKey struct{}

// api registers the handlers. Every one needs a token; "full" ones also change something.
type api struct {
	*panel
	gate *gate
	mux  *http.ServeMux
}

type handler func(http.ResponseWriter, *http.Request) (any, error)

var done = map[string]bool{"ok": true}

func (a *api) read(route string, handle handler) { a.route(route, "read", handle) }

// run is for reads whose answer or cost calls for full access.
func (a *api) run(route string, handle handler) { a.route(route, "full", handle) }

func (a *api) write(route string, handle handler) {
	a.route(route, "full", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if id := r.PathValue("server"); id != "" && a.jobs.running(id) != "" {
			return nil, failure(409, "busy", "На этом сервере идёт установка или удаление MRTT. Дождитесь завершения")
		}
		a.change.Lock()
		defer a.change.Unlock()
		// A closed browser tab must not leave a change half done.
		return handle(w, r.WithContext(context.WithoutCancel(r.Context())))
	})
}

func (a *api) route(route, scope string, handle handler) {
	method, path, _ := strings.Cut(route, " ")
	a.mux.HandleFunc(method+" /api/v1"+path, func(w http.ResponseWriter, r *http.Request) {
		token, err := a.gate.identify(r)
		if err != nil {
			writeError(w, err)
			return
		}
		if scope == "full" && token.Scope != "full" {
			writeError(w, failure(403, "read_only", "Этот ключ только для просмотра"))
			return
		}
		result, err := handle(w, r.WithContext(context.WithValue(r.Context(), tokenKey{}, token)))
		if err != nil {
			writeError(w, err)
		} else if result != nil {
			writeJSON(w, 200, result)
		}
	})
}

// forServer wraps a handler that works with the server of the URL.
func (a *api) forServer(handle func(*http.Request, managedServer) (any, error)) handler {
	return func(_ http.ResponseWriter, r *http.Request) (any, error) {
		server, err := a.store.server(r.PathValue("server"))
		if err != nil {
			return nil, err
		}
		return handle(r, server)
	}
}

// with also reads the JSON body.
func with[T any](a *api, handle func(context.Context, *http.Request, managedServer, T) (any, error)) handler {
	return func(w http.ResponseWriter, r *http.Request) (any, error) {
		server, err := a.store.server(r.PathValue("server"))
		if err != nil {
			return nil, err
		}
		var in T
		if err := readJSON(w, r, &in); err != nil {
			return nil, err
		}
		return handle(r.Context(), r, server, in)
	}
}

func ok(err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return done, nil
}

type accountsInput struct {
	Accounts accounts `json:"accounts"`
	Provider string   `json:"provider"`
}

func svg(w http.ResponseWriter, link string) (any, error) {
	image, err := qrSVG(link)
	if err != nil {
		return nil, err
	}
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "no-store")
	io.WriteString(w, image)
	return nil, nil
}

func (a *api) routes() {
	a.mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, done)
	})
	a.mux.HandleFunc("POST /api/v1/login", a.gate.login)
	a.mux.HandleFunc("POST /api/v1/logout", a.gate.logout)
	a.mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, failure(404, "not_found", "Нет такого метода API. Описание: /api/v1/openapi.json"))
	})
	a.read("GET /me", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		token := r.Context().Value(tokenKey{}).(accessToken)
		return map[string]any{"name": token.Name, "scope": token.Scope, "version": version}, nil
	})
	a.read("GET /openapi.json", func(w http.ResponseWriter, _ *http.Request) (any, error) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Write(openAPI)
		return nil, nil
	})

	a.run("GET /tokens", func(http.ResponseWriter, *http.Request) (any, error) {
		tokens, err := a.store.tokens()
		for i := range tokens {
			tokens[i].Hash = ""
		}
		return map[string]any{"tokens": tokens}, err
	})
	a.run("POST /tokens", func(w http.ResponseWriter, r *http.Request) (any, error) {
		in := struct {
			Name  string `json:"name"`
			Scope string `json:"scope"`
		}{Scope: "full"}
		if err := readJSON(w, r, &in); err != nil {
			return nil, err
		}
		token, secret, err := a.store.createToken(in.Name, in.Scope)
		return map[string]any{"id": token.ID, "name": token.Name, "scope": token.Scope, "token": secret}, err
	})
	a.run("DELETE /tokens/{id}", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return ok(a.store.revokeToken(r.PathValue("id")))
	})

	a.serverRoutes()
	a.accessRoutes()
	a.networkRoutes()
}

func (a *api) serverRoutes() {
	a.read("GET /servers", func(http.ResponseWriter, *http.Request) (any, error) {
		servers, err := a.store.servers()
		views := make([]serverView, len(servers))
		for i, server := range servers {
			views[i] = a.view(server)
		}
		return map[string]any{"servers": views}, err
	})
	a.write("POST /servers", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in serverInput
		if err := readJSON(w, r, &in); err != nil {
			return nil, err
		}
		server, err := a.addServer(r.Context(), in)
		if err != nil {
			return nil, err
		}
		return a.view(server), nil
	})
	a.read("GET /servers/{server}", a.forServer(func(_ *http.Request, server managedServer) (any, error) {
		return a.view(server), nil
	}))
	a.write("PATCH /servers/{server}", with(a, func(ctx context.Context, _ *http.Request, server managedServer, in serverInput) (any, error) {
		if in.Local != nil && *in.Local != server.Local {
			return nil, failure(400, "bad_request", "local задаётся только при добавлении")
		}
		updated, err := in.merge(server)
		if err != nil {
			return nil, err
		}
		if !sameHost(updated.Host, server.Host) {
			updated.Country = lookupCountry(ctx, updated.Host)
		}
		updated, err = a.store.change(server.ID, func(s *managedServer) { *s = updated })
		return a.view(updated), err
	}))
	a.write("DELETE /servers/{server}", a.forServer(func(r *http.Request, server managedServer) (any, error) {
		if r.URL.Query().Get("force") != "1" {
			if err := a.cleanServer(r.Context(), server); err != nil {
				return nil, err
			}
		}
		return ok(a.store.remove(server.ID))
	}))
	a.write("POST /servers/{server}/host-key", with(a, func(_ context.Context, _ *http.Request, server managedServer, in struct {
		Fingerprint string `json:"fingerprint"`
	}) (any, error) {
		if !regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}$`).MatchString(in.Fingerprint) {
			return nil, failure(400, "bad_request", "Некорректный отпечаток")
		}
		_, err := a.store.change(server.ID, func(s *managedServer) { s.HostKey = in.Fingerprint })
		return ok(err)
	}))
	a.write("POST /servers/{server}/connect", a.forServer(func(r *http.Request, server managedServer) (any, error) {
		updated, err := a.connect(r.Context(), server.ID)
		if err != nil {
			return nil, err
		}
		return a.view(updated), nil
	}))
	a.write("POST /servers/{server}/install", a.forServer(func(r *http.Request, server managedServer) (any, error) {
		// Fail at once, not in the job, when the SSH key is not confirmed yet.
		sh, err := a.shell(r.Context(), server)
		if err != nil {
			return nil, err
		}
		sh.Close()
		return a.jobs.start("install", server.ID, func(ctx context.Context, item *job) error {
			return a.install(ctx, server.ID, item)
		})
	}))
	a.write("POST /servers/{server}/uninstall", a.forServer(func(r *http.Request, server managedServer) (any, error) {
		sh, err := a.shell(r.Context(), server)
		if err != nil {
			return nil, err
		}
		sh.Close()
		return a.jobs.start("uninstall", server.ID, func(ctx context.Context, item *job) error {
			return a.uninstall(ctx, server.ID, item)
		})
	}))
	a.read("GET /jobs", func(http.ResponseWriter, *http.Request) (any, error) {
		return map[string]any{"jobs": a.jobs.snapshot()}, nil
	})
	a.read("GET /jobs/{id}", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return a.jobs.get(r.PathValue("id"))
	})
	a.run("POST /jobs/{id}/cancel", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := a.jobs.get(r.PathValue("id")); err != nil {
			return nil, err
		}
		a.jobs.stop(r.PathValue("id"))
		return done, nil
	})
	for _, name := range []string{"monitoring", "log"} {
		a.read("GET /servers/{server}/"+name, a.forServer(func(r *http.Request, server managedServer) (any, error) {
			var reply json.RawMessage
			return &reply, a.admin(r.Context(), server, http.MethodGet, "/admin/"+name, nil, &reply)
		}))
	}
}

// Links and passwords of configs are access themselves, so a read-only token
// gets lists without them.
func redactConfigs(r *http.Request, views []configView) {
	if r.Context().Value(tokenKey{}).(accessToken).Scope != "full" {
		for i := range views {
			views[i].Password, views[i].Link = "", ""
		}
	}
}

func (a *api) accessRoutes() {
	a.read("GET /servers/{server}/configs", a.forServer(func(r *http.Request, server managedServer) (any, error) {
		entries, err := a.passwords(r.Context(), server)
		if err != nil {
			return nil, err
		}
		views, state, warnings := a.viewConfigs(r.Context(), server, entries)
		redactConfigs(r, views)
		return map[string]any{"configs": views, "warnings": warnings, "exits": exitViews(state),
			"default_exit": state.Default, "routing_profiles": state.profiles()}, nil
	}))
	a.write("POST /servers/{server}/configs", with(a, func(ctx context.Context, _ *http.Request, server managedServer, in configInput) (any, error) {
		return a.createConfig(ctx, server, in)
	}))
	a.write("POST /servers/{server}/configs/accounts", with(a, func(ctx context.Context, _ *http.Request, server managedServer, in accountsInput) (any, error) {
		return a.bindAll(ctx, server, in.Accounts, in.Provider)
	}))
	a.write("POST /servers/{server}/configs/reset-traffic", with(a, func(ctx context.Context, _ *http.Request, server managedServer, in struct {
		Configs []string `json:"configs"` // empty: all
	}) (any, error) {
		entries, err := a.passwords(ctx, server)
		if err != nil {
			return nil, err
		}
		passwords := []string{}
		for _, entry := range entries {
			if len(in.Configs) == 0 || slices.Contains(in.Configs, configID(entry.Password)) {
				passwords = append(passwords, entry.Password)
			}
		}
		if len(in.Configs) != 0 && len(passwords) != len(in.Configs) {
			return nil, failure(404, "config_not_found", "Конфиг не найден")
		}
		return ok(a.admin(ctx, server, http.MethodPost, "/admin/passwords/reset-traffic", map[string]any{"passwords": passwords}, nil))
	}))
	a.read("GET /servers/{server}/configs/{config}", a.forServer(func(r *http.Request, server managedServer) (any, error) {
		entry, err := a.password(r.Context(), server, r.PathValue("config"))
		if err != nil {
			return nil, err
		}
		views := []configView{a.viewConfig(r.Context(), server, entry)}
		redactConfigs(r, views)
		return views[0], nil
	}))
	a.write("PATCH /servers/{server}/configs/{config}", with(a, func(ctx context.Context, r *http.Request, server managedServer, in configInput) (any, error) {
		return a.updateConfig(ctx, server, r.PathValue("config"), in)
	}))
	a.write("DELETE /servers/{server}/configs/{config}", a.forServer(func(r *http.Request, server managedServer) (any, error) {
		entry, err := a.password(r.Context(), server, r.PathValue("config"))
		if err != nil {
			return nil, err
		}
		return ok(a.deletePassword(r.Context(), server, entry.Password))
	}))
	a.write("DELETE /servers/{server}/configs/{config}/devices/{device}", a.forServer(func(r *http.Request, server managedServer) (any, error) {
		entry, err := a.password(r.Context(), server, r.PathValue("config"))
		if err != nil {
			return nil, err
		}
		return ok(a.admin(r.Context(), server, http.MethodPost, "/admin/passwords/unbind-device",
			url.Values{"password": {entry.Password}, "device_id": {r.PathValue("device")}}, nil))
	}))
	a.run("GET /servers/{server}/configs/{config}/qr.svg", func(w http.ResponseWriter, r *http.Request) (any, error) {
		server, err := a.store.server(r.PathValue("server"))
		if err != nil {
			return nil, err
		}
		entry, err := a.password(r.Context(), server, r.PathValue("config"))
		if err != nil {
			return nil, err
		}
		return svg(w, a.viewConfig(r.Context(), server, entry).Link)
	})

	a.read("GET /servers/{server}/subscriptions", a.forServer(func(r *http.Request, server managedServer) (any, error) {
		list, err := a.fragments(r.Context(), server, nil)
		views := make([]subscriptionView, len(list))
		for i, item := range list {
			views[i] = item.view()
		}
		return map[string]any{"subscriptions": views}, err
	}))
	a.write("POST /servers/{server}/subscriptions", with(a, func(ctx context.Context, _ *http.Request, server managedServer, in subscriptionInput) (any, error) {
		id, err := a.saveSubscription(ctx, server, "", in)
		if err != nil {
			return nil, err
		}
		return a.subscriptionDetails(ctx, server, id)
	}))
	a.write("POST /servers/{server}/subscriptions/accounts", with(a, func(ctx context.Context, _ *http.Request, server managedServer, in accountsInput) (any, error) {
		return a.bindSubscriptions(ctx, server, in.Accounts, in.Provider)
	}))
	a.read("GET /servers/{server}/subscriptions/{subscription}", a.forServer(func(r *http.Request, server managedServer) (any, error) {
		view, err := a.subscriptionDetails(r.Context(), server, r.PathValue("subscription"))
		if r.Context().Value(tokenKey{}).(accessToken).Scope != "full" {
			view.Link = ""
		}
		return view, err
	}))
	a.write("PUT /servers/{server}/subscriptions/{subscription}", with(a, func(ctx context.Context, r *http.Request, server managedServer, in subscriptionInput) (any, error) {
		id, err := a.saveSubscription(ctx, server, r.PathValue("subscription"), in)
		if err != nil {
			return nil, err
		}
		return a.subscriptionDetails(ctx, server, id)
	}))
	a.write("POST /servers/{server}/subscriptions/{subscription}/enabled", with(a, func(ctx context.Context, r *http.Request, server managedServer, in struct {
		Enabled bool `json:"enabled"`
	}) (any, error) {
		return ok(a.enableSubscription(ctx, server, r.PathValue("subscription"), in.Enabled))
	}))
	a.write("DELETE /servers/{server}/subscriptions/{subscription}", a.forServer(func(r *http.Request, server managedServer) (any, error) {
		return ok(a.deleteSubscription(r.Context(), server, r.PathValue("subscription")))
	}))
	a.run("GET /servers/{server}/subscriptions/{subscription}/qr.svg", func(w http.ResponseWriter, r *http.Request) (any, error) {
		server, err := a.store.server(r.PathValue("server"))
		if err != nil {
			return nil, err
		}
		view, err := a.subscriptionDetails(r.Context(), server, r.PathValue("subscription"))
		if err != nil {
			return nil, err
		}
		if view.Link == "" {
			return nil, failure(409, "no_link", "Нет доступной ссылки подписки")
		}
		return svg(w, view.Link)
	})

	a.read("GET /servers/{server}/accounts", a.forServer(func(r *http.Request, server managedServer) (any, error) {
		sh, err := a.shell(r.Context(), server)
		if err != nil {
			return nil, err
		}
		defer sh.Close()
		list, err := a.listAccounts(r.Context(), sh)
		views := []map[string]string{}
		for _, id := range slices.Sorted(maps.Keys(list)) {
			views = append(views, map[string]string{"id": id, "provider": list[id]})
		}
		return map[string]any{"accounts": views}, err
	}))
	a.write("POST /servers/{server}/accounts", with(a, func(ctx context.Context, _ *http.Request, server managedServer, in accountInput) (any, error) {
		return ok(a.importAccount(ctx, server, in))
	}))
	a.write("DELETE /servers/{server}/accounts/{account}", a.forServer(func(r *http.Request, server managedServer) (any, error) {
		return ok(a.removeAccount(r.Context(), server, r.PathValue("account")))
	}))
}

type exitView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Host     string `json:"host"`
	Kind     string `json:"kind"` // cascade, mrtt, vless, hy2, warp or remote-warp
	RemoteID string `json:"remote_id,omitempty"`
}

func exitViews(state exitState) []exitView {
	views := make([]exitView, len(state.Exits))
	for i, exit := range state.Exits {
		views[i] = exitView{exit.ID, exit.Name, exit.Host, orDefault(exit.Kind, "cascade"), exit.RemoteID}
	}
	return views
}

func (s exitState) profiles() []routingProfile {
	profiles := []routingProfile{}
	if s.RoutingProfiles == nil {
		return profiles
	}
	for _, profile := range *s.RoutingProfiles {
		view := routingProfile{ID: profile.ID, Name: profile.Name, Rules: []routingRule{}}
		for _, rule := range profile.Rules { // without thousands of expanded addresses
			view.Rules = append(view.Rules, routingRule{Selectors: rule.Selectors, Exit: rule.Exit})
		}
		profiles = append(profiles, view)
	}
	return profiles
}

func (a *api) networkRoutes() {
	a.read("GET /servers/{server}/exits", a.forServer(func(r *http.Request, server managedServer) (any, error) {
		state, err := a.exits(r.Context(), server)
		if err != nil {
			return nil, err
		}
		targets, err := a.routeTargets(r.Context(), server, state, r.URL.Query().Get("warps") == "1")
		if err != nil {
			return nil, err
		}
		return map[string]any{"exits": exitViews(state), "default_exit": state.Default, "targets": targets,
			"routing_profiles": state.profiles(),
			"supports":         map[string]bool{"outbounds": state.OutboundVersion > 0, "routing": state.RoutingProfiles != nil}}, nil
	}))
	a.read("GET /servers/{server}/exits/status", a.forServer(func(r *http.Request, server managedServer) (any, error) {
		sh, err := a.shell(r.Context(), server)
		if err != nil {
			return nil, err
		}
		defer sh.Close()
		state, err := loadExits(r.Context(), sh, nil)
		if err != nil {
			return nil, err
		}
		result := map[string]string{}
		for _, exit := range state.Exits {
			output, _ := runExitScript(r.Context(), sh, 30*time.Second, "status", exit.ID) // blocked is a non-zero status
			lines := strings.Split(output, "\n")
			status := strings.TrimSpace(lines[len(lines)-1])
			if status != "active" && status != "blocked" && status != "disabled" {
				status = "unknown"
			}
			result[exit.ID] = status
		}
		return map[string]any{"status": result}, nil
	}))
	a.write("PUT /servers/{server}/exits/default", with(a, func(ctx context.Context, _ *http.Request, server managedServer, in struct {
		Exit string `json:"exit"`
	}) (any, error) {
		if in.Exit == exitDirect || in.Exit == exitEntry {
			in.Exit = "" // the server itself
		}
		exit, err := a.resolveExit(ctx, server, in.Exit)
		if err != nil {
			return nil, err
		}
		sh, err := a.shell(ctx, server)
		if err != nil {
			return nil, err
		}
		defer sh.Close()
		state, err := loadExits(ctx, sh, nil)
		if err != nil {
			return nil, err
		}
		return map[string]string{"default_exit": exit}, setDefaultExit(ctx, sh, state, exit)
	}))
	a.write("POST /servers/{server}/exits", with(a, func(ctx context.Context, _ *http.Request, server managedServer, in struct {
		Type   string `json:"type"`   // server, link or warp
		Server string `json:"server"` // for server: a panel server, or "node:…"/"warp:…"
		Link   string `json:"link"`
	}) (any, error) {
		var id string
		var err error
		switch in.Type {
		case "server":
			choice := in.Server
			if !strings.Contains(choice, ":") {
				choice = "node:" + choice
			}
			id, err = a.resolveExit(ctx, server, choice)
		case "link":
			if strings.TrimSpace(in.Link) == "" {
				return nil, failure(400, "bad_request", "Укажите ссылку (link)")
			}
			id, err = a.installOutbound(ctx, server, in.Link)
		case "warp":
			id, err = a.installOutbound(ctx, server, "")
		default:
			err = failure(400, "bad_request", "type: server, link или warp")
		}
		if err != nil {
			return nil, err
		}
		return map[string]string{"id": id}, nil
	}))
	find := func(ctx context.Context, server managedServer, id string) (serverExit, error) {
		state, err := a.exits(ctx, server)
		if err != nil {
			return serverExit{}, err
		}
		exit, found := state.find(id)
		if !found {
			return exit, failure(404, "exit_not_found", "Выход не найден")
		}
		return exit, nil
	}
	a.write("POST /servers/{server}/exits/{exit}/update", a.forServer(func(r *http.Request, server managedServer) (any, error) {
		exit, err := find(r.Context(), server, r.PathValue("exit"))
		if err != nil {
			return nil, err
		}
		servers, err := a.store.servers()
		if err != nil {
			return nil, err
		}
		for _, target := range servers {
			if exit.cascade() && sameHost(target.Host, exit.Host) {
				return ok(a.updateCascade(r.Context(), server, target, exit))
			}
		}
		return nil, failure(409, "exit_server_missing", "Выходного VPS нет в списке серверов")
	}))
	a.run("POST /servers/{server}/exits/{exit}/ping", with(a, func(ctx context.Context, r *http.Request, server managedServer, in struct {
		URL string `json:"url"`
	}) (any, error) {
		exit, err := find(ctx, server, r.PathValue("exit"))
		if err != nil {
			return nil, err
		}
		ms, err := a.pingExit(ctx, server, exit.ID, in.URL)
		return map[string]int{"ms": ms}, err
	}))
	a.write("DELETE /servers/{server}/exits/{exit}", a.forServer(func(r *http.Request, server managedServer) (any, error) {
		exit, err := find(r.Context(), server, r.PathValue("exit"))
		if err != nil {
			return nil, err
		}
		return ok(a.removeOutbound(r.Context(), server, exit))
	}))

	a.write("POST /servers/{server}/routing", with(a, func(ctx context.Context, _ *http.Request, server managedServer, in routingProfile) (any, error) {
		in.ID = randomHex(4)
		return map[string]string{"id": in.ID}, a.saveRouting(ctx, server, in)
	}))
	a.write("PUT /servers/{server}/routing/{profile}", with(a, func(ctx context.Context, r *http.Request, server managedServer, in routingProfile) (any, error) {
		in.ID = r.PathValue("profile")
		return map[string]string{"id": in.ID}, a.saveRouting(ctx, server, in)
	}))
	a.write("DELETE /servers/{server}/routing/{profile}", a.forServer(func(r *http.Request, server managedServer) (any, error) {
		sh, err := a.shell(r.Context(), server)
		if err != nil {
			return nil, err
		}
		defer sh.Close()
		return ok(exitsRequest(r.Context(), sh, map[string]any{"op": "routing-delete", "routing_id": r.PathValue("profile")}, nil))
	}))

	a.run("GET /servers/{server}/local-proxy", a.forServer(func(r *http.Request, server managedServer) (any, error) {
		reply, err := a.localProxy(r.Context(), server, "", nil)
		return reply, err
	}))
	save := with(a, func(ctx context.Context, r *http.Request, server managedServer, in localProxyProfile) (any, error) {
		in.ID = r.PathValue("profile") // empty: the server creates a profile and its ID
		reply, err := a.localProxy(ctx, server, "", in)
		return reply, err
	})
	a.write("POST /servers/{server}/local-proxy", save)
	a.write("PUT /servers/{server}/local-proxy/{profile}", save)
	a.write("DELETE /servers/{server}/local-proxy/{profile}", a.forServer(func(r *http.Request, server managedServer) (any, error) {
		reply, err := a.localProxy(r.Context(), server, "/delete", map[string]string{"id": r.PathValue("profile")})
		return reply, err
	}))
	a.write("POST /servers/{server}/local-proxy/active", with(a, func(ctx context.Context, _ *http.Request, server managedServer, in struct {
		ID string `json:"id"` // empty: off
	}) (any, error) {
		reply, err := a.localProxy(ctx, server, "/activate", in)
		return reply, err
	}))

	a.read("GET /geo", func(http.ResponseWriter, *http.Request) (any, error) {
		return map[string]any{"sources": a.geo.list()}, nil
	})
	a.run("POST /geo/update", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		if err := a.geo.update(context.WithoutCancel(r.Context()), false); err != nil {
			return nil, err
		}
		return map[string]any{"sources": a.geo.list()}, nil
	})
	a.read("GET /geo/suggestions", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return map[string]any{"suggestions": a.geo.suggestions(r.URL.Query().Get("prefix"))}, nil
	})
}
