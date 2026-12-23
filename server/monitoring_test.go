package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestMonitorCountersAndRates(t *testing.T) {
	total, idle := parseCPUCounters([]byte("cpu  10 0 20 60 10 0 0 0 5 0\ncpu0 1 1 1 1\n"))
	if total != 100 || idle != 70 {
		t.Fatalf("cpu %d/%d", idle, total)
	}
	in, out := parseNetCounters([]byte("Inter-|   Receive\n face |bytes\n    lo: 9 0 0 0 0 0 0 0 9 0\n" +
		"  eth0: 100 1 0 0 0 0 0 0 200 1 0 0 0 0 0 0\n mrtt0: 7 0 0 0 0 0 0 0 7 0\n  ens4:5 1 0 0 0 0 0 0 6 1\n"))
	if in != 105 || out != 206 {
		t.Fatalf("network %d/%d", in, out)
	}
	if total, free := parseMemory([]byte("MemTotal:  2048 kB\nMemFree: 1 kB\nMemAvailable: 1024 kB\n")); total != 2<<20 || free != 1<<20 {
		t.Fatalf("memory %d/%d", free, total)
	}

	var m serverMonitor
	start := time.Now()
	first := monitorCounters{at: start, cpuTotal: 100, cpuIdle: 70, netIn: 1000}
	if got := m.sample(first); got != (monitorRates{}) {
		t.Fatalf("rates without a baseline: %+v", got)
	}
	next := monitorCounters{at: start.Add(2 * time.Second), cpuTotal: 300, cpuIdle: 120, netIn: 5000}
	got := m.sample(next)
	if got.CPU != 75 || got.NetIn != 2000 {
		t.Fatalf("rates %+v", got)
	}
	// A second viewer right after the first sees the same numbers.
	next.at = next.at.Add(100 * time.Millisecond)
	if again := m.sample(next); again != got {
		t.Fatalf("a close request spoiled the rates: %+v", again)
	}
}

func TestRecentLogKeepsTheLastLines(t *testing.T) {
	var r recentLog
	for i := range recentLogLines + 3 {
		fmt.Fprintf(&r, "line %d\n", i)
	}
	lines := r.snapshot()
	if len(lines) != recentLogLines || lines[0] != "line 3" || lines[len(lines)-1] != fmt.Sprintf("line %d", recentLogLines+2) {
		t.Fatalf("%d lines, %q … %q", len(lines), lines[0], lines[len(lines)-1])
	}
}

func TestMonitoringNeedsTheAdminToken(t *testing.T) {
	setAdminAPIToken("monitoring-test")
	defer setAdminAPIToken("")
	for _, handler := range []http.HandlerFunc{handleAdminMonitoring, handleAdminLog} {
		request := httptest.NewRequest(http.MethodGet, "/admin/monitoring", nil)
		request.RemoteAddr = "192.0.2.77:1000"
		denied := httptest.NewRecorder()
		handler(denied, request)
		request.Header.Set("Authorization", "Bearer monitoring-test")
		allowed := httptest.NewRecorder()
		handler(allowed, request)
		if denied.Code != http.StatusUnauthorized || allowed.Code != http.StatusOK {
			t.Fatalf("without token %d, with token %d", denied.Code, allowed.Code)
		}
	}
}
