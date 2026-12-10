package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.zx2c4.com/wireguard/tun"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

type netstackPackets struct {
	device tun.Device
}

func (p netstackPackets) Read(buf []byte) (int, error) {
	var sizes [1]int
	_, err := p.device.Read([][]byte{buf}, sizes[:], 0)
	return sizes[0], err
}

func (p netstackPackets) Write(buf []byte) (int, error) {
	n, err := p.device.Write([][]byte{buf}, 0)
	if n == 1 {
		return len(buf), err
	}
	return 0, err
}

func (p netstackPackets) Close() error { return p.device.Close() }

func newTunnelNetwork(address, dnsCSV, mtuString string) (tun.Device, *netstack.Net, error) {
	ip, err := netip.ParseAddr(address)
	if err != nil || !ip.Is4() {
		return nil, nil, fmt.Errorf("invalid tunnel address")
	}
	mtu, err := strconv.Atoi(mtuString)
	if err != nil || mtu < 576 || mtu > 1500 {
		return nil, nil, fmt.Errorf("invalid tunnel MTU")
	}
	var dns []netip.Addr
	for _, value := range strings.Split(dnsCSV, ",") {
		if resolver, err := netip.ParseAddr(strings.TrimSpace(value)); err == nil && resolver.Is4() {
			dns = append(dns, resolver)
		}
	}
	return netstack.CreateNetTUN([]netip.Addr{ip}, dns, mtu)
}

func runHTTPProbe(ctx context.Context, dispatcher *Dispatcher, address, dnsCSV, mtuString, target string) error {
	endpoint, err := url.Parse(target)
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil ||
		(endpoint.Scheme != "https" && endpoint.Scheme != "http") {
		return fmt.Errorf("invalid HTTP probe URL")
	}
	device, network, err := newTunnelNetwork(address, dnsCSV, mtuString)
	if err != nil {
		return err
	}
	dispatcher.AttachTUN(netstackPackets{device})
	transport := &http.Transport{DialContext: network.DialContext, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return err
	}
	client := http.Client{Timeout: 12 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	start := time.Now()
	response, err := client.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("probe returned HTTP %d", response.StatusCode)
	}
	elapsed := time.Since(start)
	_, _ = io.CopyN(io.Discard, response.Body, 512)
	fmt.Printf("PING_RESULT|%d\n", max(1, elapsed.Milliseconds()))
	return nil
}
