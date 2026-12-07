// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// When a config has a DNS tunnel, every binding request goes through MDTT
// (mdtt/, based on MasterDnsVPN) in TCP mode: on whitelisted networks the VPS
// is never reachable over HTTPS directly. The server side
// forwards that one stream to its own binding endpoint, so the DNS tunnel only
// ever carries the pinned HTTPS exchange for TURN credentials, never traffic.

var dnsDomainPattern = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

type dnsTunnel struct {
	domain    string
	key       string
	binary    string
	resolvers []string

	mu        sync.Mutex
	endpoint  string
	announced string
}

// loadDNSTunnel reads the tunnel from the binding environment; nil when the
// config has none or the app did not ship the client.
func loadDNSTunnel(resolvers []string) (*dnsTunnel, error) {
	domain := strings.ToLower(strings.TrimSpace(os.Getenv("MRTT_BINDING_DNS_DOMAIN")))
	key := os.Getenv("MRTT_BINDING_DNS_KEY")
	os.Unsetenv("MRTT_BINDING_DNS_KEY")
	binary := os.Getenv("MRTT_DNS_TUNNEL_BIN")
	if domain == "" && key == "" {
		return nil, nil
	}
	if !dnsDomainPattern.MatchString(domain) || len(domain) > 120 || len(key) < 16 || len(key) > 128 {
		return nil, errors.New("неверные параметры MDTT в профиле")
	}
	if binary == "" {
		return nil, nil
	}
	// The app passes the resolvers chosen in Transport; otherwise the network's own.
	if chosen := os.Getenv("MRTT_DNS_TUNNEL_RESOLVERS"); chosen != "" {
		resolvers = strings.Split(chosen, ",")
	}
	return &dnsTunnel{domain: domain, key: key, binary: binary, resolvers: dnsTunnelResolvers(resolvers)}, nil
}

// dnsTunnelResolvers: the network's own resolvers first (they are what a
// whitelisted operator lets through), then Yandex as a fallback.
func dnsTunnelResolvers(network []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, address := range append(network, "77.88.8.8", "77.88.8.1") {
		host := strings.TrimSpace(address)
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if ip := net.ParseIP(host); ip == nil || ip.IsLoopback() || seen[host] {
			continue
		}
		seen[host] = true
		out = append(out, host)
	}
	return out
}

// follow reports a moved tunnel domain to the app, which stores it in the
// config; this session keeps the domain it started with (the server answers both).
func (t *dnsTunnel) follow(domain string) {
	domain = strings.ToLower(strings.TrimSpace(domain))
	t.mu.Lock()
	defer t.mu.Unlock()
	if domain == "" || domain == t.domain || domain == t.announced || !dnsDomainPattern.MatchString(domain) || len(domain) > 120 {
		return
	}
	t.announced = domain
	fmt.Printf("MRTT_DNS_DOMAIN|%s\n", domain)
	log.Printf("[MDTT] Сервер сменил домен MDTT на %s: конфиг обновится", domain)
}

// start launches the tunnel once and returns the local HTTPS endpoint that
// reaches the binding server through DNS.
func (t *dnsTunnel) start(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.endpoint != "" {
		return t.endpoint, nil
	}
	if len(t.resolvers) == 0 {
		return "", errors.New("MDTT: нет DNS-серверов")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()

	// The working directory is the app's private files dir; Android has no /tmp.
	dir, err := os.MkdirTemp(".", "mdtt-")
	if err != nil {
		return "", err
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	// The files hold the shared key only until the client has read them.
	defer os.RemoveAll(dir)
	config, _ := json.Marshal(map[string]any{
		"DOMAINS": []string{t.domain}, "DATA_ENCRYPTION_METHOD": 5, "ENCRYPTION_KEY": t.key,
		"PROTOCOL_TYPE": "TCP", "LISTEN_IP": "127.0.0.1", "LISTEN_PORT": port,
		"LOCAL_DNS_ENABLED": false, "LOCAL_DNS_CACHE_PERSIST_TO_FILE": false,
		"AUTO_SAVE_RANKED_RESOLVERS": false, "SAVE_MTU_SERVERS_TO_FILE": false, "LOG_LEVEL": "WARN",
		// One short HTTPS exchange, not a long tunnel: skip the throughput probes
		// and retry the session setup quickly, so credentials arrive in seconds.
		"MTU_TEST_RETRIES": 1, "MTU_TEST_TIMEOUT": 1.5, "MICRO_BURST_TEST_ENABLED": false,
		"RECHECK_BURST_TEST_ENABLED": false, "SESSION_INIT_RETRY_BASE_SECONDS": 0.3,
		"SESSION_INIT_RETRY_STEP_SECONDS": 0.3, "SESSION_INIT_RETRY_MAX_SECONDS": 3.0,
	})
	configPath := filepath.Join(dir, "client.json")
	resolversPath := filepath.Join(dir, "resolvers.txt")
	if err := os.WriteFile(configPath, config, 0o600); err != nil {
		return "", err
	}
	if err := os.WriteFile(resolversPath, []byte(strings.Join(t.resolvers, "\n")+"\n"), 0o600); err != nil {
		return "", err
	}
	cmd := exec.Command(t.binary, "-json", configPath, "-resolvers", resolversPath)
	cmd.Dir = dir
	setChildDeathSignal(cmd)
	output, err := cmd.StdoutPipe()
	if err != nil {
		return "", fmt.Errorf("MDTT stdout pipe: %w", err)
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("MDTT не запустился: %w", err)
	}
	address := fmt.Sprintf("127.0.0.1:%d", port)
	endpoint := "https://" + address + "/api/turn-binding"
	exited := make(chan struct{})
	go func() {
		scanner := bufio.NewScanner(output)
		for scanner.Scan() {
			if line := strings.TrimSpace(scanner.Text()); line != "" {
				log.Printf("[MDTT] %s", line)
			}
		}
		waitErr := cmd.Wait()
		close(exited)
		t.mu.Lock()
		if t.endpoint == endpoint {
			t.endpoint = ""
		}
		t.mu.Unlock()
		log.Printf("[MDTT] Процесс MDTT завершился (%v), при следующем запросе будет перезапущен", waitErr)
	}()

	deadline := time.Now().Add(20 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", address, time.Second)
		if err == nil {
			conn.Close()
			break
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			_ = cmd.Process.Kill()
			return "", errors.New("MDTT не поднялся: проверьте домен MDTT и его NS-запись")
		}
		select {
		case <-exited:
			return "", errors.New("MDTT завершился при запуске: проверьте домен MDTT и его NS-запись")
		case <-ctx.Done():
			_ = cmd.Process.Kill()
			return "", ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	log.Printf("[MDTT] Туннель для выдачи TURN поднят через %s (%d DNS-серверов)", t.domain, len(t.resolvers))
	t.endpoint = endpoint
	return t.endpoint, nil
}
