// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"rsc.io/qr"
)

// Links have the format of the app (LegacyMrttLink.kt). The key is public:
// it only keeps the text of a link from being readable at a glance.
var linkKey = sha256.Sum256([]byte("mrtt-chiper-key"))

const defaultAPIPort = 56002

func linkCipher() cipher.AEAD {
	block, _ := aes.NewCipher(linkKey[:])
	aead, _ := cipher.NewGCM(block)
	return aead
}

func sealLink(text string) string {
	aead := linkCipher()
	nonce := make([]byte, aead.NonceSize())
	rand.Read(nonce)
	return base64.RawURLEncoding.EncodeToString(aead.Seal(nonce, nonce, []byte(text), nil))
}

func openLink(payload string) (string, error) {
	payload = strings.TrimRight(payload, "=")
	data, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		data, err = base64.RawStdEncoding.DecodeString(payload)
	}
	aead := linkCipher()
	if err != nil || len(data) < aead.NonceSize() {
		return "", errors.New("bad link")
	}
	text, err := aead.Open(nil, data[:aead.NonceSize()], data[aead.NonceSize():], nil)
	return string(text), err
}

// serverAccess lets the app get TURN without a direct connection to the VPS.
func serverAccess(server managedServer, provider string) string {
	if server.CertPin == "" {
		return ""
	}
	access := struct {
		Pin      string `json:"pin"`
		Port     int    `json:"bp,omitempty"`
		Provider string `json:"prov,omitempty"`
		Domain   string `json:"dns,omitempty"`
		Key      string `json:"dk,omitempty"`
	}{Pin: server.CertPin}
	if server.APIPort != defaultAPIPort {
		access.Port = server.APIPort
	}
	if provider == "vk" || provider == "max" {
		access.Provider = provider
	}
	if server.DNSDomain != "" && server.DNSKey != "" {
		access.Domain, access.Key = server.DNSDomain, server.DNSKey
	}
	data, _ := json.Marshal(access)
	return string(data)
}

func shortRunes(text string, limit int) string { return shorten(text, limit) }

func profileLink(server managedServer, config adminPassword, provider string) string {
	host := hostOf(server.Host)
	name := config.Label
	if name == "" {
		name = "MRTT " + host
	}
	fields := [][2]string{{"v", "2"}, {"name", shortRunes(name, 100)}, {"host", bracketed(host)},
		{"peer", strconv.Itoa(server.Port)}, {"password", config.Password}, {"client", "9000"}, {"workers", "9"}}
	if config.DiagKey != "" {
		fields = append(fields, [2]string{"dk", config.DiagKey})
	}
	if access := serverAccess(server, provider); access != "" {
		fields = append(fields, [2]string{"sa", access})
	}
	parts := make([]string, len(fields))
	for i, field := range fields {
		parts[i] = field[0] + "=" + url.QueryEscape(field[1])
	}
	return "mrtt://" + sealLink("connect?"+strings.Join(parts, "&"))
}

type namedLink struct {
	Name string `json:"name"`
	Link string `json:"link"`
}

func subscriptionLink(name string, links []namedLink) string {
	if len(links) == 0 || len(links) > 1000 {
		return ""
	}
	for i := range links {
		links[i].Name = shortRunes(links[i].Name, 100)
	}
	data, _ := json.Marshal(struct {
		Version int         `json:"v"`
		Name    string      `json:"name"`
		Links   []namedLink `json:"links"`
	}{1, shortRunes(name, 100), links})
	link := "mrttsub://" + sealLink(string(data))
	if len(link) > 512_000 {
		return ""
	}
	return link
}

type importedProfile struct{ Name, Host, Peer, Password string }

func parseProfileLink(link string) (importedProfile, error) {
	invalid := failure(400, "bad_link", "Некорректная ссылка MRTT")
	link = strings.TrimSpace(link)
	if len(link) < 7 || len(link) > 16_384 || !strings.EqualFold(link[:7], "mrtt://") {
		return importedProfile{}, invalid
	}
	text, err := openLink(link[7:])
	if err != nil {
		return importedProfile{}, invalid
	}
	fields := map[string]string{}
	for _, field := range strings.FieldsFunc(strings.TrimPrefix(text, "connect?"), func(r rune) bool { return r == '&' }) {
		key, value, ok := strings.Cut(field, "=")
		decoded, err := url.QueryUnescape(value)
		if !ok || err != nil {
			return importedProfile{}, invalid
		}
		fields[key] = decoded
	}
	host := hostOf(fields["host"])
	port, err := strconv.Atoi(fields["peer"])
	if (fields["v"] != "2" && fields["v"] != "3") || host == "" || err != nil || port < 1 || port > 65535 {
		return importedProfile{}, invalid
	}
	name := fields["name"]
	if strings.TrimSpace(name) == "" {
		name = "MRTT " + host
	}
	return importedProfile{Name: name, Host: host, Peer: net.JoinHostPort(host, strconv.Itoa(port)), Password: fields["password"]}, nil
}

// qrSVG draws a link as a QR code; a link that does not fit returns an error.
func qrSVG(text string) (string, error) {
	code, err := qr.Encode(text, qr.L)
	if err != nil {
		return "", failure(422, "qr_too_long", "Ссылка слишком длинная для QR-кода")
	}
	var path strings.Builder
	for y := range code.Size {
		for x := 0; x < code.Size; x++ {
			start := x
			for x < code.Size && code.Black(x, y) {
				x++
			}
			if x > start {
				fmt.Fprintf(&path, "M%d %dh%dv1h-%dz", start+4, y+4, x-start, x-start)
			}
		}
	}
	size := code.Size + 8
	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges">`+
		`<path fill="#fff" d="M0 0h%dv%dH0z"/><path d="%s"/></svg>`, size, size, size, size, path.String()), nil
}
