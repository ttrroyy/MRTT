package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"
)

// Local service requests share the existing RAW session. Only replies matching
// packets emitted by the in-process stack are passed to it.
type tunnelFetchProxy struct {
	packets netstackPackets
	mu      sync.Mutex
	flows   map[fetchFlow]time.Time
}

type fetchFlow struct {
	remote                uint32
	remotePort, localPort uint16
	protocol              byte
}

func fetchPacketFlow(packet []byte, incoming bool) (fetchFlow, bool) {
	if len(packet) < 24 || packet[0]>>4 != 4 || packet[9] != 6 && packet[9] != 17 ||
		binary.BigEndian.Uint16(packet[6:8])&0x1fff != 0 {
		return fetchFlow{}, false
	}
	start := int(packet[0]&15) * 4
	if start < 20 || start+4 > len(packet) {
		return fetchFlow{}, false
	}
	from, to := binary.BigEndian.Uint16(packet[start:]), binary.BigEndian.Uint16(packet[start+2:])
	if incoming {
		return fetchFlow{binary.BigEndian.Uint32(packet[12:16]), from, to, packet[9]}, true
	}
	return fetchFlow{binary.BigEndian.Uint32(packet[16:20]), to, from, packet[9]}, true
}

func (p *tunnelFetchProxy) receive(packet []byte) bool {
	flow, ok := fetchPacketFlow(packet, true)
	if !ok {
		return false
	}
	p.mu.Lock()
	expires := p.flows[flow]
	p.mu.Unlock()
	if time.Now().After(expires) {
		return false
	}
	_, _ = p.packets.Write(packet)
	return true
}

func startTunnelFetch(ctx context.Context, d *Dispatcher, address, dnsCSV, mtu, socket string) error {
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	if err := os.Chmod(socket, 0600); err != nil {
		listener.Close()
		return err
	}
	device, network, err := newTunnelNetwork(address, dnsCSV, mtu)
	if err != nil {
		listener.Close()
		return err
	}
	proxy := &tunnelFetchProxy{packets: netstackPackets{device}, flows: make(map[fetchFlow]time.Time)}
	d.httpProxy.Store(proxy)
	context.AfterFunc(ctx, func() {
		listener.Close()
		d.httpProxy.Store(nil)
		proxy.packets.Close()
	})
	go func() {
		buffer := make([]byte, 2048)
		nextCleanup := time.Now()
		for {
			n, err := proxy.packets.Read(buffer)
			if err != nil {
				return
			}
			packet := buffer[:n]
			flow, ok := fetchPacketFlow(packet, false)
			if !ok {
				continue
			}
			now := time.Now()
			proxy.mu.Lock()
			if now.After(nextCleanup) {
				maps.DeleteFunc(proxy.flows, func(_ fetchFlow, deadline time.Time) bool { return now.After(deadline) })
				nextCleanup = now.Add(time.Minute)
			}
			proxy.flows[flow] = now.Add(90 * time.Second)
			proxy.mu.Unlock()
			d.stats.TotalBytesUp.Add(int64(n))
			d.dispatchPacket(packet)
		}
	}()
	client := &http.Client{
		Timeout:       4 * time.Minute,
		Transport:     &http.Transport{DialContext: network.DialContext, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	slots := make(chan struct{}, 4)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			select {
			case slots <- struct{}{}:
				go func() {
					defer func() { <-slots }()
					serveTunnelFetch(ctx, client, conn)
				}()
			default:
				conn.Close()
			}
		}
	}()
	return nil
}

type tunnelFetchHeader struct {
	Code    int         `json:"code"`
	Headers http.Header `json:"headers,omitempty"`
	Error   string      `json:"error,omitempty"`
	Millis  int64       `json:"milliseconds,omitempty"`
}

func serveTunnelFetch(ctx context.Context, client *http.Client, conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(4 * time.Minute))
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	var input struct {
		URL    string
		Accept string
		Agent  string
		Probe  bool
		Limit  int64
	}
	enc := json.NewEncoder(conn)
	reader := bufio.NewReaderSize(conn, 8192)
	line, err := reader.ReadSlice('\n')
	if err != nil || json.Unmarshal(line, &input) != nil {
		_ = enc.Encode(tunnelFetchHeader{Error: "invalid request"})
		return
	}
	endpoint, err := url.Parse(input.URL)
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil ||
		(endpoint.Scheme != "https" && !(input.Probe && endpoint.Scheme == "http")) {
		_ = enc.Encode(tunnelFetchHeader{Error: "invalid request URL"})
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		_ = enc.Encode(tunnelFetchHeader{Error: "invalid request URL"})
		return
	}
	req.Header.Set("Accept", input.Accept)
	req.Header.Set("User-Agent", input.Agent)
	if input.Probe {
		transport, ok := client.Transport.(*http.Transport)
		if !ok {
			_ = enc.Encode(tunnelFetchHeader{Error: "HTTP probe requires the tunnel transport"})
			return
		}
		result, err := measureHTTPProbe(req, transport)
		if err != nil {
			// A wrapped URL error contains the configured endpoint and its query.
			// Report the underlying error without including that URL in the log.
			cause := err
			if urlErr, ok := err.(*url.Error); ok {
				cause = urlErr.Err
			}
			fmt.Printf("[HTTP] Не удалось измерить задержку через туннель (%T).\n", cause)
			result.Error = "HTTP probe through MRTT failed"
		}
		_ = enc.Encode(result)
		return
	}
	response, err := client.Do(req)
	if err != nil {
		_ = enc.Encode(tunnelFetchHeader{Error: "HTTP request through MRTT failed"})
		return
	}
	defer response.Body.Close()
	header := tunnelFetchHeader{Code: response.StatusCode}
	header.Headers = make(http.Header)
	for _, name := range []string{"Location", "Profile-Title", "Content-Length"} {
		if value := response.Header.Get(name); value != "" && len(value) < 4096 {
			header.Headers.Set(name, value)
		}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_ = enc.Encode(header)
		return
	}
	limit := input.Limit
	if limit <= 0 || limit > 128*1024*1024 {
		limit = 2 * 1024 * 1024
	}
	if response.ContentLength > limit {
		_ = enc.Encode(tunnelFetchHeader{Error: "HTTP response is too large"})
		return
	}
	if err := enc.Encode(header); err != nil {
		return
	}

	buffer := make([]byte, 16*1024)
	var size [4]byte
	var total int64
	for {
		n, readErr := response.Body.Read(buffer)
		if n > 0 {
			total += int64(n)
			if total > limit {
				return
			}
			binary.BigEndian.PutUint32(size[:], uint32(n))
			if _, err := conn.Write(size[:]); err != nil {
				return
			}
			if _, err := conn.Write(buffer[:n]); err != nil {
				return
			}
		}
		if readErr == io.EOF {
			clear(size[:])
			_, _ = conn.Write(size[:])
			return
		}
		if readErr != nil {
			return
		}
	}
}
