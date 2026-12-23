// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

type xrayLink struct {
	Kind, Name, Host string
	Outbound         map[string]any
}

var (
	uuidPattern      = regexp.MustCompile(`(?i)^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
	certHashPattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	unsupportedLinks = failure(422, "bad_link", "Ожидается ссылка VLESS, Hysteria 2 или MRTT")
)

func orDefault(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

// parseXrayLink builds an Xray outbound from a vless:// or hysteria2:// link.
func parseXrayLink(link string) (xrayLink, error) {
	bad := func(message string) (xrayLink, error) { return xrayLink{}, failure(422, "bad_link", message) }
	if len(link) > 16_384 {
		return xrayLink{}, unsupportedLinks
	}
	address, err := url.Parse(strings.TrimSpace(link))
	if err != nil {
		return bad("Некорректная ссылка исходящего")
	}
	result := xrayLink{Host: address.Hostname()}
	switch strings.ToLower(address.Scheme) {
	case "vless":
		result.Kind, result.Name = "vless", "VLESS"
	case "hy2", "hysteria2":
		result.Kind, result.Name = "hy2", "Hysteria 2"
	default:
		return xrayLink{}, unsupportedLinks
	}
	if result.Host == "" {
		return bad("В ссылке отсутствует адрес сервера")
	}
	port, err := strconv.Atoi(orDefault(address.Port(), "443"))
	if err != nil || port < 1 || port > 65535 {
		return bad("Некорректный порт")
	}
	secret := ""
	if address.User != nil {
		secret = address.User.Username()
		if password, ok := address.User.Password(); ok {
			secret += ":" + password
		}
	}
	if strings.TrimSpace(secret) == "" {
		return bad("В ссылке отсутствуют данные доступа")
	}
	if name := strings.TrimSpace(address.Fragment); name != "" {
		result.Name = shorten(name, 64)
	}
	query := address.Query()
	server := map[string]any{"address": result.Host, "port": port}
	tls := map[string]any{"serverName": orDefault(query.Get("sni"), result.Host)}
	if alpn := query.Get("alpn"); alpn != "" {
		tls["alpn"] = strings.Split(alpn, ",")
	}
	stream := map[string]any{}

	if result.Kind == "hy2" {
		if query.Get("obfs") != "" || query.Get("mport") != "" {
			return bad("Эта сборка поддерживает Hysteria 2 без obfs и смены портов")
		}
		pin := strings.ToLower(strings.ReplaceAll(query.Get("pinSHA256"), ":", ""))
		if pin != "" {
			if !certHashPattern.MatchString(pin) {
				return bad("Некорректный отпечаток сертификата Hysteria 2")
			}
			tls["pinnedPeerCertSha256"] = pin
		} else if query.Get("insecure") == "1" {
			return bad("Для Hysteria 2 укажите доверенный TLS-сертификат или его SHA-256")
		}
		if tls["alpn"] == nil {
			tls["alpn"] = []string{"h3"}
		}
		stream["network"], stream["security"], stream["tlsSettings"] = "hysteria", "tls", tls
		stream["hysteriaSettings"] = map[string]any{"version": 2, "auth": secret}
		server["version"] = 2
		result.Outbound = map[string]any{"protocol": "hysteria", "settings": server, "streamSettings": stream}
		return result, nil
	}

	if !uuidPattern.MatchString(secret) {
		return bad("Некорректный UUID в ссылке VLESS")
	}
	network := orDefault(query.Get("type"), "raw")
	if network == "tcp" {
		network = "raw"
	}
	stream["network"] = network
	switch network {
	case "raw":
		if header := query.Get("headerType"); header != "" && header != "none" {
			return bad("Этот вариант заголовка VLESS пока не поддерживается")
		}
	case "ws", "httpupgrade", "xhttp":
		settings := map[string]any{"path": orDefault(query.Get("path"), "/")}
		if host := query.Get("host"); host != "" {
			settings["host"] = host
		}
		if mode := query.Get("mode"); network == "xhttp" && mode != "" {
			settings["mode"] = mode
		}
		stream[network+"Settings"] = settings
	case "grpc":
		stream["grpcSettings"] = map[string]any{"serviceName": query.Get("serviceName"), "multiMode": query.Get("mode") == "multi"}
	default:
		return bad("Транспорт VLESS " + shorten(network, 32) + " пока не поддерживается")
	}
	security := orDefault(query.Get("security"), "none")
	stream["security"] = security
	switch security {
	case "none":
	case "tls":
		if fingerprint := query.Get("fp"); fingerprint != "" {
			tls["fingerprint"] = fingerprint
		}
		stream["tlsSettings"] = tls
	case "reality":
		if query.Get("pbk") == "" {
			return bad("Нет ключа REALITY")
		}
		stream["realitySettings"] = map[string]any{"serverName": orDefault(query.Get("sni"), result.Host),
			"fingerprint": orDefault(query.Get("fp"), "chrome"), "publicKey": query.Get("pbk"),
			"shortId": query.Get("sid"), "spiderX": query.Get("spx")}
	default:
		return bad("Неизвестный режим TLS в ссылке VLESS")
	}
	server["users"] = []any{map[string]any{"id": secret, "encryption": orDefault(query.Get("encryption"), "none"), "flow": query.Get("flow")}}
	result.Outbound = map[string]any{"protocol": "vless", "settings": map[string]any{"vnext": []any{server}}, "streamSettings": stream}
	return result, nil
}
