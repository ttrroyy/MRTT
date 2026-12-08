package main

import (
	"context"
	"encoding/binary"
	"net"
	"os"
	"sort"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/turn/v5"
)

// Optional local benchmark. Start the server inside an isolated network namespace
// with --no-nat, --listen-raw 127.0.0.1:<port> and --password local-benchmark-only.
// Set MRTT_RAW_BENCH_GATEWAY to the --tun-addr host when it differs from 10.77.66.1.
func TestRawVPSLoopback(t *testing.T) {
	rawPort := os.Getenv("MRTT_RAW_BENCH_PORT")
	if rawPort == "" {
		t.Skip("requires a local raw server in an isolated namespace")
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil || port < 1 || port > 65535 {
		t.Fatal("invalid MRTT_RAW_BENCH_PORT")
	}
	const password = "local-benchmark-only"
	peer := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}
	turnAddr := startTestTURN(t)
	socket, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	client, err := turn.NewClient(&turn.ClientConfig{
		Conn: socket, TURNServerAddr: turnAddr, STUNServerAddr: turnAddr,
		Username: "u", Password: "p",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.Listen(); err != nil {
		t.Fatal(err)
	}
	relay, err := client.Allocate()
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()
	key, err := deriveWrapKey(password)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := NewObfsConfig("audio")
	if err != nil {
		t.Fatal(err)
	}
	state, err := NewObfsState()
	if err != nil {
		t.Fatal(err)
	}
	conn := &obfsDirectConn{relay: relay, peer: peer, wrapKey: key, cfg: cfg, writeState: state}
	if err := conn.handshakeFreshWrap(context.Background()); err != nil {
		t.Fatal(err)
	}
	address, _, mtu, err := RequestRawConfig(conn, "vps-throughput-test", password)
	if err != nil || address == "" || mtu < 1200 {
		t.Fatalf("raw config received: address=%t mtu=%d error=%v", address != "", mtu, err)
	}

	gatewayText := os.Getenv("MRTT_RAW_BENCH_GATEWAY")
	if gatewayText == "" {
		gatewayText = "10.77.66.1"
	}
	gatewayIP := net.ParseIP(gatewayText).To4()
	if gatewayIP == nil {
		t.Fatal("invalid MRTT_RAW_BENCH_GATEWAY")
	}
	gateway := [4]byte(gatewayIP)
	echo, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IP(gateway[:])})
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	var received atomic.Int64
	go func() {
		buffer := make([]byte, 1300)
		for {
			n, addr, err := echo.ReadFromUDP(buffer)
			if err != nil {
				return
			}
			if n == 32 {
				_, _ = echo.WriteToUDP(buffer[:n], addr)
			} else {
				received.Add(int64(n))
			}
		}
	}()
	sendToEcho := func(size int) []byte {
		src := [4]byte(net.ParseIP(address).To4())
		packet := ipv4Packet(17, src, gateway, 36000, uint16(echo.LocalAddr().(*net.UDPAddr).Port), 28+size)
		binary.BigEndian.PutUint16(packet[24:26], uint16(8+size))
		var sum uint32
		for i := 0; i < 20; i += 2 {
			sum += uint32(binary.BigEndian.Uint16(packet[i : i+2]))
		}
		for sum>>16 > 0 {
			sum = (sum & 0xFFFF) + sum>>16
		}
		binary.BigEndian.PutUint16(packet[10:12], ^uint16(sum))
		return packet
	}
	latency := make([]time.Duration, 0, 50)
	ping := sendToEcho(32)
	reply := make([]byte, 1400)
	for i := 0; i < cap(latency); i++ {
		start := time.Now()
		if _, err := conn.Write(ping); err != nil {
			t.Fatal(err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, err := conn.Read(reply)
		if err != nil || n != len(ping) {
			t.Fatalf("echo %d: size=%d, error=%v", i, n, err)
		}
		latency = append(latency, time.Since(start))
	}
	sort.Slice(latency, func(i, j int) bool { return latency[i] < latency[j] })

	const payload = 1100
	bulk := sendToEcho(payload)
	for _, packetsPerTick := range []int{1, 2} {
		ticker := time.NewTicker(time.Millisecond)
		start := time.Now()
		base := received.Load()
		var sent int64
		for time.Since(start) < 2*time.Second {
			<-ticker.C
			for i := 0; i < packetsPerTick; i++ {
				if _, err := conn.Write(bulk); err != nil {
					ticker.Stop()
					t.Fatal(err)
				}
				sent += payload
			}
		}
		ticker.Stop()
		elapsed := time.Since(start).Seconds()
		time.Sleep(150 * time.Millisecond)
		delivered := received.Load() - base
		if delivered == 0 {
			t.Fatal("no bulk traffic delivered")
		}
		t.Logf("local raw uplink: %.2f Mbit/s sent, %.2f Mbit/s delivered (%.1f%%)",
			float64(sent)*8/elapsed/1e6, float64(delivered)*8/elapsed/1e6, float64(delivered)*100/float64(sent))
	}
	t.Logf("local TURN and one raw relay: RTT p50=%s p95=%s", latency[len(latency)/2], latency[len(latency)*95/100])
}
