package main

import (
	"fmt"
	"net"
	"strings"
	"testing"
)

func TestRequestConfigReassemblesDatagramsOutOfOrder(t *testing.T) {
	local, peer := net.Pipe()
	defer local.Close()
	defer peer.Close()
	body := "[Interface]\n" + strings.Repeat("x", 1800)
	go func() {
		buf := make([]byte, 4096)
		if _, err := peer.Read(buf); err != nil {
			return
		}
		fmt.Fprintf(peer, "WGCONF2|2|3|%s", body[1600:])
		fmt.Fprintf(peer, "WGCONF2|0|3|%s", body[:800])
		fmt.Fprintf(peer, "WGCONF2|0|3|%s", body[:800])
		fmt.Fprintf(peer, "WGCONF2|1|3|%s", body[800:1600])
	}()
	got, err := RequestConfig(local, "9000", "test-device", "test-password")
	if err != nil || got != body {
		t.Fatalf("configuration reassembly failed: %v", err)
	}
}

func TestNativeRawConfigKeepsPanelRouting(t *testing.T) {
	local, peer := net.Pipe()
	defer local.Close()
	defer peer.Close()
	rule := strings.Repeat("a", 1000)
	config := "RAWCONF:10.70.0.2|1.1.1.1|1300|" + rule
	go func() {
		buf := make([]byte, 4096)
		n, err := peer.Read(buf)
		if err != nil {
			return
		}
		if string(buf[:n]) != "GETCONF_RAW:device|password|app-routing2" {
			_ = peer.Close()
			return
		}
		fmt.Fprintf(peer, "WGCONF2|1|2|%s", config[800:])
		fmt.Fprintf(peer, "WGCONF2|0|2|%s", config[:800])
	}()
	ip, dns, mtu, gotRule, err := requestRawConfig(local, "device", "password", true)
	if err != nil || ip != "10.70.0.2" || dns != "1.1.1.1" || mtu != 1300 || gotRule != rule {
		t.Fatalf("failed to parse native configuration: %v", err)
	}
}

func TestRawConfigRetriesMissingFragment(t *testing.T) {
	local, peer := net.Pipe()
	defer local.Close()
	defer peer.Close()
	rule := strings.Repeat("a", 900)
	config := "RAWCONF:10.70.0.2|1.1.1.1|1300|" + rule
	go func() {
		defer peer.Close()
		buf := make([]byte, 4096)
		if _, err := peer.Read(buf); err != nil {
			return
		}
		fmt.Fprintf(peer, "WGCONF2|1|2|%s", config[800:])
		n, err := peer.Read(buf)
		if err != nil || string(buf[:n]) != "GETCONF_RAW_RETRY" {
			return
		}
		fmt.Fprintf(peer, "WGCONF2|0|2|%s", config[:800])
	}()
	_, _, _, gotRule, err := requestRawConfig(local, "device", "password", true)
	if err != nil || gotRule != rule {
		t.Fatalf("configuration retry: %v", err)
	}
}

func TestRawWorkerLimitIsRetryable(t *testing.T) {
	local, peer := net.Pipe()
	defer local.Close()
	go func() {
		defer peer.Close()
		buf := make([]byte, 4096)
		if _, err := peer.Read(buf); err == nil {
			peer.Write([]byte("DENIED:worker_limit"))
		}
	}()
	_, _, _, err := RequestRawConfig(local, "device", "password")
	if err == nil || strings.Contains(err.Error(), "FATAL_AUTH") {
		t.Fatalf("expected a retryable worker-limit error, got %v", err)
	}
}

func TestRawConfigRetriesLostFirstReply(t *testing.T) {
	local, peer := net.Pipe()
	defer local.Close()
	defer peer.Close()
	go func() {
		defer peer.Close()
		buf := make([]byte, 128)
		n, err := peer.Read(buf)
		if err != nil {
			return
		}
		initial := string(buf[:n])
		n, err = peer.Read(buf)
		if err == nil && string(buf[:n]) == initial {
			peer.Write([]byte("RAWCONF:10.70.0.2|1.1.1.1|1300"))
		}
	}()
	ip, _, _, err := RequestRawConfig(local, "device", "password")
	if err != nil || ip != "10.70.0.2" {
		t.Fatalf("configuration retry: %q, %v", ip, err)
	}
}
