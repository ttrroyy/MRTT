// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"context"
	"net/http"
	"slices"
	"strings"
)

// A subscription is one record per VPS ("fragment") under a common ID. One of
// the servers, the authority, counts its devices for all of them
// (AccessSubscriptions.kt in the app).

type admission struct {
	Endpoint string `json:"endpoint,omitempty"` // empty on the authority
	Pin      string `json:"pin,omitempty"`
	Token    string `json:"token"`
}

type fragment struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Enabled    bool              `json:"enabled"`
	Accounts   map[string]string `json:"accounts"`
	Provider   string            `json:"provider"`
	GroupID    string            `json:"group_id"`
	MaxDevices int               `json:"max_devices"`
	ExpiresAt  *int64            `json:"expires_at"`
	Admission  *admission        `json:"admission"`
	Nodes      []string          `json:"nodes"`
	Members    []adminPassword   `json:"members"`
	Devices    []string          `json:"devices"`
}

func (f fragment) sources() []string {
	sources := []string{}
	for _, member := range f.Members {
		sources = append(sources, member.Source)
	}
	return sources
}

func (f fragment) endpoint() string {
	if f.Admission == nil {
		return ""
	}
	return f.Admission.Endpoint
}

func (f fragment) token() string {
	if f.Admission != nil && f.Admission.Token != "" {
		return f.Admission.Token
	}
	return randomHex(32)
}

func (f fragment) request(op string) map[string]any {
	list := f.Accounts
	if list == nil {
		list = map[string]string{}
	}
	return map[string]any{"op": op, "id": f.ID, "name": f.Name, "sources": f.sources(), "accounts": list,
		"provider": orDefault(f.Provider, "vk"), "enabled": f.Enabled, "group_id": f.GroupID}
}

// address is how servers name each other in subscriptions.
func (s managedServer) address() string {
	return bracketed(hostOf(s.Host)) + ":" + itoa(s.APIPort)
}

// The server answers a change with the whole new list.
func (p *panel) fragments(ctx context.Context, server managedServer, body map[string]any) ([]fragment, error) {
	method := http.MethodPost
	var payload any = body
	if body == nil {
		method, payload = http.MethodGet, nil
	}
	var reply struct {
		Subscriptions []fragment `json:"subscriptions"`
	}
	if err := p.admin(ctx, server, method, "/admin/subscriptions", payload, &reply); err != nil {
		return nil, err
	}
	slices.SortFunc(reply.Subscriptions, func(a, b fragment) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return reply.Subscriptions, nil
}

func findFragment(list []fragment, id string) (fragment, bool) {
	index := slices.IndexFunc(list, func(f fragment) bool { return f.ID == id })
	if index < 0 {
		return fragment{}, false
	}
	return list[index], true
}

type nodeFragment struct {
	server managedServer
	fragment
}

func (p *panel) linked(ctx context.Context, server managedServer, own fragment) ([]nodeFragment, error) {
	servers, err := p.store.servers()
	if err != nil {
		return nil, err
	}
	var peers []managedServer
	for _, address := range own.Nodes {
		if address == server.address() {
			continue
		}
		index := slices.IndexFunc(servers, func(s managedServer) bool { return s.address() == address })
		if index < 0 {
			return nil, failure(409, "node_missing", "VPS "+address+" отсутствует в списке")
		}
		peers = append(peers, servers[index])
	}
	lists, failures := make([][]fragment, len(peers)), make([]error, len(peers))
	parallel(len(peers), func(i int) { lists[i], failures[i] = p.fragments(ctx, peers[i], nil) })
	result := []nodeFragment{{server, own}}
	for i, peer := range peers {
		if failures[i] != nil {
			return nil, failure(502, "node_unavailable", peer.title()+": "+failures[i].Error())
		}
		if found, ok := findFragment(lists[i], own.ID); ok {
			result = append(result, nodeFragment{peer, found})
		}
	}
	return result, nil
}

func (p *panel) subscription(ctx context.Context, server managedServer, id string) ([]nodeFragment, error) {
	list, err := p.fragments(ctx, server, nil)
	if err != nil {
		return nil, err
	}
	own, ok := findFragment(list, id)
	if !ok {
		return nil, failure(404, "subscription_not_found", "Подписка не найдена")
	}
	return p.linked(ctx, server, own)
}

// applyDefaults binds the subscription's keys to its accounts, and to the
// accounts of the source configs for services it does not set.
func (p *panel) applyDefaults(ctx context.Context, server managedServer, sub fragment) error {
	if len(sub.Members) == 0 {
		return nil
	}
	sh, err := p.shell(ctx, server)
	if err != nil {
		return err
	}
	defer sh.Close()
	inherited, err := loadBindings(ctx, sh, sub.sources())
	if err != nil {
		return err
	}
	providers, err := loadProviders(ctx, sh, sub.sources())
	if err != nil {
		return err
	}
	own := splitAccounts(sub.Accounts)
	for i, member := range sub.Members {
		list := accounts{}
		for _, source := range []accounts{inherited[i], own} {
			for provider, ids := range source {
				if len(ids) != 0 {
					list[provider] = ids
				}
			}
		}
		provider := sub.Provider
		if len(own[provider]) == 0 {
			if len(list[providers[i]]) != 0 {
				provider = providers[i]
			} else if len(list[provider]) == 0 {
				for _, other := range []string{"vk", "max"} {
					if len(list[other]) != 0 {
						provider = other
					}
				}
			}
		}
		if err := bindAccounts(ctx, sh, server, member.Password, list, bindingDays(member.ExpiresAt)); err != nil {
			return err
		}
		if err := setProvider(ctx, sh, member.Password, orDefault(provider, "vk")); err != nil {
			return err
		}
	}
	return nil
}

type subscriptionServer struct {
	Configs  []string `json:"configs"`
	Accounts accounts `json:"accounts"`
}

type subscriptionInput struct {
	Name       string                        `json:"name"`
	MaxDevices int                           `json:"max_devices"`
	Days       *int                          `json:"days"`
	Provider   string                        `json:"provider"`
	Exit       *string                       `json:"exit"` // of the configs on the server in the URL
	Servers    map[string]subscriptionServer `json:"servers"`
}

func (in *subscriptionInput) validate() error {
	in.Name = strings.TrimSpace(in.Name)
	in.Provider = orDefault(in.Provider, "vk")
	if in.Name == "" || len([]rune(in.Name)) > 100 {
		return failure(400, "bad_request", "Укажите название подписки: до 100 символов")
	}
	if in.MaxDevices < 0 || in.MaxDevices > 10000 {
		return failure(400, "bad_request", "max_devices: от 0 (без лимита) до 10000")
	}
	if in.Days != nil && (*in.Days < 0 || *in.Days > 365) {
		return failure(400, "bad_request", "days: от 0 (без собственного срока) до 365")
	}
	if in.Provider != "vk" && in.Provider != "max" {
		return failure(400, "bad_request", "provider: vk или max")
	}
	selected := false
	for _, node := range in.Servers {
		selected = selected || len(node.Configs) != 0
		if err := node.Accounts.validate(); err != nil {
			return err
		}
	}
	if !selected {
		return failure(400, "bad_request", "Выберите хотя бы один конфиг")
	}
	return nil
}

// saveSubscription creates (empty id) or changes a subscription on all its servers.
func (p *panel) saveSubscription(ctx context.Context, server managedServer, id string, in subscriptionInput) (string, error) {
	if err := in.validate(); err != nil {
		return "", err
	}
	initial := fragment{ID: id}
	var current []nodeFragment
	if id == "" {
		initial.ID, initial.Enabled = newUUID(), true
	} else {
		var err error
		if current, err = p.subscription(ctx, server, id); err != nil {
			return "", err
		}
		initial = current[0].fragment
	}
	authority := server
	if endpoint := initial.endpoint(); endpoint != "" {
		index := slices.IndexFunc(current, func(n nodeFragment) bool { return n.server.address() == endpoint })
		if index < 0 {
			return "", failure(409, "node_missing", "VPS с устройствами подписки недоступен")
		}
		authority = current[index].server
	}
	nodes := []managedServer{authority}
	servers, err := p.store.servers()
	if err != nil {
		return "", err
	}
	known := 0
	for _, node := range servers {
		if part, ok := in.Servers[node.ID]; ok {
			known++
			if node.ID != authority.ID && len(part.Configs) != 0 {
				nodes = append(nodes, node)
			}
		}
	}
	if known != len(in.Servers) {
		return "", failure(404, "server_not_found", "Сервер подписки не найден")
	}
	// Read every list before the first change.
	sources := make([][]adminPassword, len(nodes))
	addresses := make([]string, len(nodes))
	for i, node := range nodes {
		addresses[i] = node.address()
		entries, err := p.passwords(ctx, node)
		if err != nil {
			return "", failure(502, "node_unavailable", node.title()+": "+err.Error())
		}
		for _, config := range in.Servers[node.ID].Configs {
			index := slices.IndexFunc(entries, func(e adminPassword) bool { return configID(e.Password) == config })
			if index < 0 {
				return "", failure(404, "config_not_found", node.title()+": конфиг "+shorten(config, 32)+" не найден")
			}
			sources[i] = append(sources[i], adminPassword{Source: entries[index].Password})
		}
	}
	if in.Exit != nil {
		exit, err := p.resolveExit(ctx, server, *in.Exit)
		if err != nil {
			return "", err
		}
		in.Exit = &exit
	}

	shared := initial.Admission != nil || len(nodes) > 1
	token := initial.token()
	expiry := int64(0)
	for i, node := range nodes {
		updated := initial
		updated.GroupID = ""
		if index := slices.IndexFunc(current, func(n nodeFragment) bool { return n.server.ID == node.ID }); index >= 0 {
			updated = current[index].fragment
		}
		updated.Name, updated.Provider = in.Name, in.Provider
		updated.Accounts, updated.Members = joinAccounts(in.Servers[node.ID].Accounts), sources[i]
		request := updated.request("save")
		request["max_devices"], request["nodes"] = in.MaxDevices, addresses
		if shared {
			access := admission{Token: token}
			if node.ID != authority.ID {
				access.Endpoint, access.Pin = authority.address(), authority.CertPin
			}
			request["admission"] = access
		}
		if node.ID != authority.ID {
			request["shared_expiry"] = expiry
		} else if in.Days != nil {
			request["days"] = *in.Days
		}
		list, err := p.fragments(ctx, node, request)
		if err != nil {
			return "", failure(502, "partly_saved", node.title()+": "+err.Error())
		}
		saved, ok := findFragment(list, initial.ID)
		if !ok {
			return "", failure(502, "server_error", node.title()+": сервер не сохранил подписку")
		}
		if node.ID == authority.ID && saved.ExpiresAt != nil {
			expiry = *saved.ExpiresAt
		}
		if err := p.applyDefaults(ctx, node, saved); err != nil {
			return "", failure(502, "partly_saved", node.title()+": аккаунты подписки не применены: "+err.Error())
		}
		if node.ID == server.ID && in.Exit != nil && len(saved.Members) != 0 {
			if err := p.setSubscriptionExit(ctx, node, saved, *in.Exit); err != nil {
				return "", failure(502, "partly_saved", node.title()+": выход подписки не применён: "+err.Error())
			}
		}
		if saved.Enabled != initial.Enabled {
			saved.Enabled = initial.Enabled
			if _, err := p.fragments(ctx, node, saved.request("enable")); err != nil {
				return "", failure(502, "partly_saved", node.title()+": "+err.Error())
			}
		}
	}
	for _, old := range current {
		if !slices.ContainsFunc(nodes, func(n managedServer) bool { return n.ID == old.server.ID }) {
			if _, err := p.fragments(ctx, old.server, old.request("delete")); err != nil {
				return "", failure(502, "partly_saved", old.server.title()+": "+err.Error())
			}
		}
	}
	return initial.ID, nil
}

func (p *panel) setSubscriptionExit(ctx context.Context, server managedServer, sub fragment, exit string) error {
	sh, err := p.shell(ctx, server)
	if err != nil {
		return err
	}
	defer sh.Close()
	passwords := make([]string, len(sub.Members))
	for i, member := range sub.Members {
		passwords[i] = member.Password
	}
	return setConfigExits(ctx, sh, passwords, exit)
}

func (p *panel) enableSubscription(ctx context.Context, server managedServer, id string, enabled bool) error {
	return p.eachFragment(ctx, server, id, func(node nodeFragment) error {
		node.Enabled = enabled
		_, err := p.fragments(ctx, node.server, node.request("enable"))
		return err
	})
}

func (p *panel) deleteSubscription(ctx context.Context, server managedServer, id string) error {
	return p.eachFragment(ctx, server, id, func(node nodeFragment) error {
		_, err := p.fragments(ctx, node.server, node.request("delete"))
		return err
	})
}

func (p *panel) eachFragment(ctx context.Context, server managedServer, id string, change func(nodeFragment) error) error {
	parts, err := p.subscription(ctx, server, id)
	if err != nil {
		return err
	}
	// The server of the URL goes last: if another one fails, the list of
	// servers is still there for the next attempt.
	slices.Reverse(parts)
	for _, part := range parts {
		if err := change(part); err != nil {
			return failure(502, "partly_saved", part.server.title()+": "+err.Error())
		}
	}
	return nil
}

// bindSubscriptions gives all subscriptions of the server the same accounts there.
func (p *panel) bindSubscriptions(ctx context.Context, server managedServer, list accounts, provider string) (bulkResult, error) {
	result := bulkResult{Failed: map[string]string{}}
	if err := (configInput{Accounts: &list, Provider: &provider}).validate(); err != nil {
		return result, err
	}
	subscriptions, err := p.fragments(ctx, server, nil)
	if err != nil {
		return result, err
	}
	result.Total = len(subscriptions)
	for _, sub := range subscriptions {
		err := p.eachFragment(ctx, server, sub.ID, func(node nodeFragment) error {
			if node.server.ID == server.ID {
				node.Accounts = joinAccounts(list)
			}
			node.Provider = provider
			if err := p.applyDefaults(ctx, node.server, node.fragment); err != nil {
				return err
			}
			_, err := p.fragments(ctx, node.server, node.request("defaults"))
			return err
		})
		if err != nil {
			result.Failed[sub.Name] = err.Error()
			continue
		}
		result.Applied++
	}
	return result, nil
}

// removeServerSubscriptions takes a server out of its subscriptions; if it was
// the authority, another server takes the device list over.
func (p *panel) removeServerSubscriptions(ctx context.Context, deleted managedServer, _ []managedServer) error {
	list, err := p.fragments(ctx, deleted, nil)
	if err != nil {
		return err
	}
	for _, sub := range list {
		parts, err := p.linked(ctx, deleted, sub)
		if err != nil {
			return err
		}
		remaining := slices.DeleteFunc(parts[1:], func(n nodeFragment) bool { return len(n.Members) == 0 && n.endpoint() != "" })
		index := -1
		if len(remaining) != 0 {
			index = 0
			if endpoint := sub.endpoint(); endpoint != "" {
				index = slices.IndexFunc(remaining, func(n nodeFragment) bool { return n.server.address() == endpoint })
			}
		}
		if index >= 0 {
			remaining[0], remaining[index] = remaining[index], remaining[0]
			authority := remaining[0].server
			addresses, devices := []string{}, slices.Clone(sub.Devices)
			for _, node := range remaining {
				addresses = append(addresses, node.server.address())
				devices = append(devices, node.Devices...)
			}
			slices.Sort(devices)
			devices = slices.Compact(devices)
			token := sub.token()
			for i, node := range remaining {
				request := sub.request("admission")
				access := admission{Token: token}
				if i == 0 {
					request["admitted_devices"] = devices
				} else {
					access.Endpoint, access.Pin = authority.address(), authority.CertPin
				}
				request["admission"], request["nodes"] = access, addresses
				if _, err := p.fragments(ctx, node.server, request); err != nil {
					return failure(502, "cleanup_failed", node.server.title()+": "+err.Error())
				}
			}
		}
		if _, err := p.fragments(ctx, deleted, sub.request("delete")); err != nil {
			return err
		}
	}
	return nil
}

type subscriptionView struct {
	ID         string                 `json:"id"`
	Name       string                 `json:"name"`
	Enabled    bool                   `json:"enabled"`
	Provider   string                 `json:"provider"`
	MaxDevices int                    `json:"max_devices"`
	ExpiresAt  int64                  `json:"expires_at"`
	Devices    []string               `json:"devices"`
	Configs    int                    `json:"configs"`
	Servers    []subscriptionNodeView `json:"servers,omitempty"`
	Link       string                 `json:"link,omitempty"`
}

type subscriptionNodeView struct {
	ServerID string   `json:"server_id"`
	Name     string   `json:"name"`
	Host     string   `json:"host"`
	Configs  []string `json:"configs"`
	Accounts accounts `json:"accounts"`
}

func (f fragment) view() subscriptionView {
	view := subscriptionView{ID: f.ID, Name: f.Name, Enabled: f.Enabled, Provider: orDefault(f.Provider, "vk"),
		MaxDevices: f.MaxDevices, Devices: f.Devices, Configs: len(f.Members)}
	if view.Devices == nil {
		view.Devices = []string{}
	}
	if f.ExpiresAt != nil {
		view.ExpiresAt = *f.ExpiresAt
	}
	return view
}

func (p *panel) subscriptionDetails(ctx context.Context, server managedServer, id string) (subscriptionView, error) {
	parts, err := p.subscription(ctx, server, id)
	if err != nil {
		return subscriptionView{}, err
	}
	view := parts[0].view()
	providers := make([][]string, len(parts))
	parallel(len(parts), func(i int) { // without them a link names the subscription's own service
		if sh, err := p.shell(ctx, parts[i].server); err == nil {
			defer sh.Close()
			passwords := make([]string, len(parts[i].Members))
			for j, member := range parts[i].Members {
				passwords[j] = member.Password
			}
			providers[i], _ = loadProviders(ctx, sh, passwords)
		}
	})
	var links []namedLink
	view.Configs = 0
	for i, part := range parts {
		view.Devices = append(view.Devices, part.Devices...)
		view.Configs += len(part.Members)
		node := subscriptionNodeView{part.server.ID, part.server.Name, part.server.Host, []string{}, splitAccounts(part.Accounts)}
		for j, member := range part.Members {
			node.Configs = append(node.Configs, configID(member.Source))
			provider := part.Provider
			if j < len(providers[i]) && providers[i][j] != "" {
				provider = providers[i][j]
			}
			links = append(links, namedLink{member.Label, profileLink(part.server, member, provider)})
		}
		view.Servers = append(view.Servers, node)
	}
	slices.Sort(view.Devices)
	view.Devices = slices.Compact(view.Devices)
	view.Link = subscriptionLink(view.Name, links)
	return view, nil
}
