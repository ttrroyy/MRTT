// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// managedServer is one VPS of the panel. Local means the VPS the panel itself
// runs on: commands are executed directly instead of over SSH.
type managedServer struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Host    string `json:"host"`
	Local   bool   `json:"local"`
	Country string `json:"country"`

	SSHLogin      string `json:"ssh_login"`
	SSHPort       int    `json:"ssh_port"`
	SSHPassword   string `json:"ssh_password,omitempty"`
	SSHKey        string `json:"ssh_key,omitempty"`
	SSHPassphrase string `json:"ssh_key_passphrase,omitempty"`
	HostKey       string `json:"host_key,omitempty"`

	Port      int    `json:"port"`
	APIPort   int    `json:"api_port"`
	RawPort   int    `json:"raw_port"`
	Docker    bool   `json:"docker"`
	DNS1      string `json:"dns1"`
	DNS2      string `json:"dns2"`
	DNSDomain string `json:"dns_domain"`
	DNSKey    string `json:"dns_key,omitempty"`

	AdminToken string `json:"admin_token,omitempty"`
	CertPin    string `json:"cert_pin,omitempty"`
}

func (s managedServer) installed() bool { return s.AdminToken != "" && s.CertPin != "" }

func (s managedServer) title() string {
	if s.Name != "" {
		return s.Name
	}
	return s.Host
}

// hostOf strips brackets and an explicit port from an address.
func hostOf(address string) string {
	address = strings.TrimSpace(address)
	if strings.HasPrefix(address, "[") {
		if end := strings.IndexByte(address, ']'); end > 0 {
			return address[1:end]
		}
	}
	if strings.Count(address, ":") == 1 {
		return address[:strings.IndexByte(address, ':')]
	}
	return address
}

func bracketed(host string) string {
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}

func sameHost(a, b string) bool { return strings.EqualFold(hostOf(a), hostOf(b)) }

func isPrivateHost(host string) bool {
	address, err := netip.ParseAddr(host)
	return err == nil && (address.IsPrivate() || address.IsLoopback() || address.IsLinkLocalUnicast() ||
		address.IsUnspecified() || address.IsMulticast())
}

type store struct {
	dir string
	mu  sync.Mutex
}

type panelState struct {
	Servers []managedServer `json:"servers"`
}

func writePrivate(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writePrivateFile(path, data)
}

func writePrivateFile(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".panel-") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func (s *store) readLocked() (panelState, error) {
	var state panelState
	data, err := os.ReadFile(filepath.Join(s.dir, "servers.json"))
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	err = json.Unmarshal(data, &state)
	return state, err
}

func (s *store) servers() ([]managedServer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.readLocked()
	return state.Servers, err
}

func (s *store) server(id string) (managedServer, error) {
	servers, err := s.servers()
	if err != nil {
		return managedServer{}, err
	}
	for _, server := range servers {
		if server.ID == id {
			return server, nil
		}
	}
	return managedServer{}, failure(404, "server_not_found", "Сервер не найден")
}

// change applies edit to the stored server; a missing one is an error.
func (s *store) change(id string, edit func(*managedServer)) (managedServer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.readLocked()
	if err != nil {
		return managedServer{}, err
	}
	for i := range state.Servers {
		if state.Servers[i].ID == id {
			edit(&state.Servers[i])
			return state.Servers[i], writePrivate(filepath.Join(s.dir, "servers.json"), state)
		}
	}
	return managedServer{}, failure(404, "server_not_found", "Сервер не найден")
}

func (s *store) add(server managedServer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.readLocked()
	if err != nil {
		return err
	}
	for _, existing := range state.Servers {
		if sameHost(existing.Host, server.Host) && existing.APIPort == server.APIPort {
			return failure(409, "server_exists", "Этот сервер уже есть в списке")
		}
		if server.Local && existing.Local {
			return failure(409, "server_exists", "VPS с панелью уже есть в списке")
		}
	}
	state.Servers = append(state.Servers, server)
	return writePrivate(filepath.Join(s.dir, "servers.json"), state)
}

func (s *store) remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.readLocked()
	if err != nil {
		return err
	}
	state.Servers = slices.DeleteFunc(state.Servers, func(server managedServer) bool { return server.ID == id })
	if state.Servers == nil {
		state.Servers = []managedServer{}
	}
	return writePrivate(filepath.Join(s.dir, "servers.json"), state)
}

// Access tokens. Only their hashes are stored. The file is read on every check,
// so tokens made or revoked by "mrtt-panel token" work without a restart.
type accessToken struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Scope   string `json:"scope"` // full or read
	Hash    string `json:"hash,omitempty"`
	Created int64  `json:"created_at"`
}

func (s *store) tokens() ([]accessToken, error) {
	var tokens []accessToken
	data, err := os.ReadFile(filepath.Join(s.dir, "tokens.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	err = json.Unmarshal(data, &tokens)
	return tokens, err
}

func (s *store) createToken(name, scope string) (accessToken, string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 128 {
		return accessToken{}, "", failure(400, "bad_request", "Укажите название ключа")
	}
	if scope != "full" && scope != "read" {
		return accessToken{}, "", failure(400, "bad_request", "scope: full или read")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tokens, err := s.tokens()
	if err != nil {
		return accessToken{}, "", err
	}
	secret := "mrtt_" + randomHex(32)
	token := accessToken{ID: randomHex(6), Name: name, Scope: scope, Hash: digestHex(secret), Created: time.Now().Unix()}
	return token, secret, writePrivate(filepath.Join(s.dir, "tokens.json"), append(tokens, token))
}

func (s *store) revokeToken(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tokens, err := s.tokens()
	if err != nil {
		return err
	}
	left := slices.DeleteFunc(slices.Clone(tokens), func(token accessToken) bool { return token.ID == id })
	if len(left) == len(tokens) {
		return failure(404, "token_not_found", "Ключ не найден")
	}
	if !slices.ContainsFunc(left, func(token accessToken) bool { return token.Scope == "full" }) {
		return failure(409, "last_token", "Это последний ключ с полным доступом. Сначала создайте другой")
	}
	return writePrivate(filepath.Join(s.dir, "tokens.json"), left)
}

func randomHex(size int) string {
	data := make([]byte, size)
	rand.Read(data)
	return hex.EncodeToString(data)
}

func digestHex(value string) string {
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}
