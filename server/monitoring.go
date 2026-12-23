package main

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

// recentLog keeps the last lines of the server log for the app.
type recentLog struct {
	mu    sync.Mutex
	lines []string
	next  int
}

const (
	recentLogLines    = 500
	recentLogLineSize = 1000
)

var serverLog recentLog

func captureServerLog() { log.SetOutput(io.MultiWriter(os.Stderr, &serverLog)) }

// Write receives one record per call from the log package.
func (r *recentLog) Write(p []byte) (int, error) {
	line := strings.TrimRight(string(p[:min(len(p), recentLogLineSize)]), "\r\n")
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.lines) < recentLogLines {
		r.lines = append(r.lines, line)
	} else {
		r.lines[r.next] = line
		r.next = (r.next + 1) % recentLogLines
	}
	return len(p), nil
}

func (r *recentLog) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append(append(make([]string, 0, len(r.lines)), r.lines[r.next:]...), r.lines[:r.next]...)
}

type monitorCounters struct {
	at                 time.Time
	cpuTotal, cpuIdle  uint64
	netIn, netOut      uint64
	tunnelIn, tunnelTo int64
}

type monitorRates struct {
	CPU       float64 `json:"cpu_percent"`
	NetIn     float64 `json:"net_in_bps"`
	NetOut    float64 `json:"net_out_bps"`
	TunnelIn  float64 `json:"tunnel_up_bps"`
	TunnelOut float64 `json:"tunnel_down_bps"`
}

// serverMonitor turns counters into rates between two requests of the app.
type serverMonitor struct {
	mu    sync.Mutex
	last  monitorCounters
	rates monitorRates
}

var monitor serverMonitor

func (m *serverMonitor) sample(now monitorCounters) monitorRates {
	m.mu.Lock()
	defer m.mu.Unlock()
	seconds := now.at.Sub(m.last.at).Seconds()
	switch {
	case m.last.at.IsZero() || seconds > 60:
		// The average since a visit long ago says nothing about the present.
		m.last, m.rates = now, monitorRates{}
	case seconds >= 0.5:
		rate := func(before, after uint64) float64 {
			if after < before {
				return 0
			}
			return float64(after-before) / seconds
		}
		m.rates = monitorRates{
			NetIn: rate(m.last.netIn, now.netIn), NetOut: rate(m.last.netOut, now.netOut),
			TunnelIn:  rate(uint64(m.last.tunnelIn), uint64(now.tunnelIn)),
			TunnelOut: rate(uint64(m.last.tunnelTo), uint64(now.tunnelTo)),
		}
		if total := now.cpuTotal - m.last.cpuTotal; now.cpuTotal > m.last.cpuTotal && now.cpuIdle >= m.last.cpuIdle {
			m.rates.CPU = max(0, 100*(1-float64(now.cpuIdle-m.last.cpuIdle)/float64(total)))
		}
		m.last = now
	}
	return m.rates
}

func parseCPUCounters(stat []byte) (total, idle uint64) {
	line, _, _ := bytes.Cut(stat, []byte("\n"))
	fields := strings.Fields(string(line))
	if len(fields) < 5 || fields[0] != "cpu" {
		return 0, 0
	}
	// guest time (fields 9 and 10) is already part of user time.
	for i, field := range fields[1:min(len(fields), 9)] {
		value, _ := strconv.ParseUint(field, 10, 64)
		total += value
		if i == 3 || i == 4 {
			idle += value
		}
	}
	return total, idle
}

// parseNetCounters sums the physical interfaces: tunnels carry the same bytes again.
func parseNetCounters(dev []byte) (in, out uint64) {
	for line := range strings.Lines(string(dev)) {
		name, rest, ok := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		fields := strings.Fields(rest)
		if !ok || len(fields) < 9 {
			continue
		}
		virtual := false
		for _, prefix := range []string{"lo", "mrtt", "tun", "wg", "veth", "docker", "br-", "virbr", "warp"} {
			virtual = virtual || strings.HasPrefix(name, prefix)
		}
		if virtual {
			continue
		}
		received, _ := strconv.ParseUint(fields[0], 10, 64)
		sent, _ := strconv.ParseUint(fields[8], 10, 64)
		in, out = in+received, out+sent
	}
	return in, out
}

func parseMemory(meminfo []byte) (total, available uint64) {
	for line := range strings.Lines(string(meminfo)) {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		value, _ := strconv.ParseUint(fields[1], 10, 64)
		switch fields[0] {
		case "MemTotal:":
			total = value << 10
		case "MemAvailable:":
			available = value << 10
		}
	}
	return total, available
}

func handleAdminMonitoring(w http.ResponseWriter, r *http.Request) {
	if !adminJSON(w, r, nil) {
		return
	}
	counters := monitorCounters{at: time.Now(),
		tunnelIn: atomic.LoadInt64(&totalBytesFromClient), tunnelTo: atomic.LoadInt64(&totalBytesToClient)}
	stat, _ := os.ReadFile("/proc/stat")
	counters.cpuTotal, counters.cpuIdle = parseCPUCounters(stat)
	dev, _ := os.ReadFile("/proc/net/dev")
	counters.netIn, counters.netOut = parseNetCounters(dev)
	meminfo, _ := os.ReadFile("/proc/meminfo")
	memTotal, memAvailable := parseMemory(meminfo)
	load, _ := os.ReadFile("/proc/loadavg")
	load1, _, _ := strings.Cut(string(load), " ")
	uptime, _ := os.ReadFile("/proc/uptime")
	hostUptime, _, _ := strings.Cut(string(uptime), ".")
	hostSeconds, _ := strconv.ParseInt(hostUptime, 10, 64)

	var diskTotal, diskFree uint64
	var fs unix.Statfs_t
	if unix.Statfs("/", &fs) == nil {
		diskTotal, diskFree = fs.Blocks*uint64(fs.Bsize), fs.Bavail*uint64(fs.Bsize)
	}
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)

	dbMutex.Lock()
	configs, enabled := 0, 0
	if db != nil {
		configs = len(db.Passwords)
		for _, entry := range db.Passwords {
			if entry != nil && !accessDisabledLocked(entry) && !accessExpiredLocked(entry) {
				enabled++
			}
		}
	}
	dbMutex.Unlock()
	activeDevicesMu.Lock()
	devices := len(activeDevices)
	activeDevicesMu.Unlock()

	writeAdminJSON(w, http.StatusOK, struct {
		monitorRates
		Cores         int    `json:"cpu_cores"`
		Load          string `json:"load"`
		MemTotal      uint64 `json:"mem_total"`
		MemAvailable  uint64 `json:"mem_available"`
		DiskTotal     uint64 `json:"disk_total"`
		DiskFree      uint64 `json:"disk_free"`
		HostUptime    int64  `json:"host_uptime"`
		Uptime        int64  `json:"uptime"`
		ServerMemory  uint64 `json:"server_memory"`
		Connections   int32  `json:"connections"`
		Devices       int    `json:"devices"`
		Configs       int    `json:"configs"`
		ActiveConfigs int    `json:"active_configs"`
		TunnelUp      int64  `json:"tunnel_up"`
		TunnelDown    int64  `json:"tunnel_down"`
		NAT           string `json:"nat"`
	}{
		monitor.sample(counters), runtime.NumCPU(), load1, memTotal, memAvailable, diskTotal, diskFree,
		hostSeconds, int64(time.Since(processStart).Seconds()), memory.Sys - memory.HeapReleased,
		atomic.LoadInt32(&activeConns), devices, configs, enabled, counters.tunnelIn, counters.tunnelTo, natType,
	})
}

var processStart = time.Now()

func handleAdminLog(w http.ResponseWriter, r *http.Request) {
	if !adminJSON(w, r, nil) {
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"lines": serverLog.snapshot()})
}
