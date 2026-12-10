package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"golang.zx2c4.com/wireguard/tun"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

const httpProbeTimeout = 5 * time.Second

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
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-dispatcher.firstWorkerReady:
	}
	ctx, cancel := context.WithDeadline(ctx, dispatcher.firstWorkerAt.Add(httpProbeTimeout))
	defer cancel()
	fmt.Println("PING_READY")

	device, network, err := newTunnelNetwork(address, dnsCSV, mtuString)
	if err != nil {
		return err
	}
	dispatcher.AttachTUN(netstackPackets{device})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return err
	}
	result, err := measureHTTPProbe(req, &http.Transport{DialContext: network.DialContext})
	if err != nil {
		return err
	}
	fmt.Printf("PING_RESULT|%d\n", result.Millis)
	return nil
}

// Measure from an established connection to the first response byte.
// DNS, TURN startup and TCP/TLS handshakes aren't part of this interval.
func measureHTTPProbe(req *http.Request, underlying *http.Transport) (tunnelFetchHeader, error) {
	ctx, cancel := context.WithTimeout(req.Context(), httpProbeTimeout)
	defer cancel()
	transport := underlying.Clone()
	transport.DisableKeepAlives = false
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}

	var result tunnelFetchHeader
	var samples []int64
	var lastErr error
	for sample := range 3 {
		start := time.Now()
		var ready, firstByte atomic.Int64
		trace := &httptrace.ClientTrace{
			GotConn:              func(httptrace.GotConnInfo) { ready.Store(time.Since(start).Nanoseconds() + 1) },
			GotFirstResponseByte: func() { firstByte.Store(time.Since(start).Nanoseconds() + 1) },
		}
		response, err := client.Do(req.WithContext(httptrace.WithClientTrace(ctx, trace)))
		if err != nil {
			lastErr = err
			break
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			response.Body.Close()
			lastErr = fmt.Errorf("probe returned HTTP %d", response.StatusCode)
			break
		}
		from, to := ready.Load(), firstByte.Load()
		if from > 0 && to >= from {
			samples = append(samples, max(1, time.Duration(to-from).Milliseconds()))
			result.Code = response.StatusCode
			if title := response.Header.Get("Profile-Title"); len(title) > 0 && len(title) < 4096 {
				result.Headers = http.Header{"Profile-Title": {title}}
			}
		}
		// The zero-length default response is reusable, and a custom endpoint
		// can't make the ping download an unbounded page.
		if sample < 2 && response.ContentLength >= 0 && response.ContentLength <= 4096 {
			_, _ = io.Copy(io.Discard, response.Body)
		}
		response.Body.Close()
	}
	if len(samples) == 0 {
		if lastErr == nil {
			lastErr = fmt.Errorf("HTTP probe returned no timing samples")
		}
		return tunnelFetchHeader{}, lastErr
	}
	slices.Sort(samples)
	result.Millis = (samples[(len(samples)-1)/2] + samples[len(samples)/2]) / 2
	return result, nil
}
