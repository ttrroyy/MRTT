package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/netip"
	"regexp"
	"strings"
)

type appRouting struct {
	Mode            string   `json:"apps_mode,omitempty"`
	Packages        []string `json:"packages,omitempty"`
	DomainsMode     string   `json:"domains_mode,omitempty"`
	Domains         []string `json:"domains,omitempty"`
	IPsMode         string   `json:"ips_mode,omitempty"`
	IPs             []string `json:"ips,omitempty"`
	TemplateDomains bool     `json:"template_domains,omitempty"`
}

var androidPackagePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$`)
var routingDomainPattern = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

var geoRoutingSelector = regexp.MustCompile(`^[a-z0-9_.-]{1,128}(?::[a-z0-9_.-]{1,128})?$`)

func isGeoRoutingSelector(rule, prefix string) bool {
	selector, ok := strings.CutPrefix(rule, prefix+":")
	return ok && geoRoutingSelector.MatchString(selector)
}

func appRoutingOptions(raw json.RawMessage, inherited *appRouting, template []string) (*appRouting, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return inherited, nil
	}
	var rule appRouting
	if err := json.Unmarshal(raw, &rule); err != nil {
		return nil, errors.New("неверный объект app_routing")
	}
	if rule.TemplateDomains && rule.DomainsMode != "tunnel" {
		if len(template) == 0 {
			return nil, errors.New("app_routing: template_domains требует непустой --routing-template")
		}
		seen := make(map[string]bool)
		var domains []string
		for _, host := range append(rule.Domains, template...) {
			if !seen[host] {
				domains = append(domains, host)
				seen[host] = true
			}
		}
		rule.Domains = domains
	}
	rule.TemplateDomains = false // The expanded rule is sent to the client.
	switch rule.Mode {
	case "", "all":
		rule.Mode, rule.Packages = "", nil
	case "except", "only":
		if len(rule.Packages) == 0 {
			if rule.Mode == "only" {
				return nil, errors.New("app_routing: пустой список в режиме only")
			}
			rule.Mode = ""
		}
	default:
		return nil, errors.New("app_routing: неизвестный режим приложений")
	}
	for _, name := range rule.Packages {
		if len(name) > 255 || !androidPackagePattern.MatchString(name) {
			return nil, errors.New("app_routing: неверное имя пакета Android")
		}
	}
	if !validRoutingMode(rule.DomainsMode, len(rule.Domains)) || !validRoutingMode(rule.IPsMode, len(rule.IPs)) {
		return nil, errors.New("app_routing: неверный режим маршрутизации домена или IP")
	}
	for _, host := range rule.Domains {
		if !isGeoRoutingSelector(host, "geosite") && (len(host) > 253 || !routingDomainPattern.MatchString(host)) {
			return nil, errors.New("app_routing: неверный домен")
		}
	}
	for _, ip := range rule.IPs {
		if !isGeoRoutingSelector(ip, "geoip") && !validRoutingIP(ip) {
			return nil, errors.New("app_routing: неверный IPv4, сеть или диапазон")
		}
	}
	if rule.Mode == "" && len(rule.Domains) == 0 && len(rule.IPs) == 0 {
		return nil, nil
	}
	if len(rule.wireComment()) > 32*1024-1024 {
		return nil, errors.New("app_routing: превышен размер правила")
	}
	return &rule, nil
}

func validRoutingMode(mode string, count int) bool {
	return mode == "" || mode == "direct" || mode == "tunnel" && count > 0
}

func validRoutingIP(value string) bool {
	if first, last, ok := strings.Cut(value, "-"); ok {
		start, startErr := netip.ParseAddr(first)
		end, endErr := netip.ParseAddr(last)
		return startErr == nil && endErr == nil && start.Is4() && end.Is4() && start.Compare(end) <= 0
	}
	if address, err := netip.ParseAddr(value); err == nil {
		return address.Is4()
	}
	if prefix, err := netip.ParsePrefix(value); err == nil {
		return prefix.Addr().Is4()
	}
	return false
}

func (a *appRouting) wireComment() string {
	if a == nil {
		return ""
	}
	body, _ := json.Marshal(a)
	return "\n# MRTT-APP-ROUTING " + base64.RawStdEncoding.EncodeToString(body)
}
