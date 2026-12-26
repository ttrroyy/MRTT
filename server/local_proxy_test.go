package main

import (
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A real SOCKS5 without login: CONNECT and UDP ASSOCIATE, counting what went through it.
func startTestSOCKS(t *testing.T) (int, *atomic.Int32, *atomic.Int32) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var tcpCount, udpCount atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 262)
				if _, err := io.ReadFull(c, buf[:3]); err != nil {
					return
				}
				c.Write([]byte{5, 0})
				if _, err := io.ReadFull(c, buf[:10]); err != nil {
					return
				}
				dst := netip.AddrPortFrom(netip.AddrFrom4([4]byte(buf[4:8])), binary.BigEndian.Uint16(buf[8:10]))
				if buf[1] == 1 {
					up, err := net.DialTimeout("tcp", dst.String(), 5*time.Second)
					if err != nil {
						c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
						return
					}
					defer up.Close()
					tcpCount.Add(1)
					c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
					go io.Copy(up, c)
					io.Copy(c, up)
					return
				}
				relay, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
				defer relay.Close()
				reply := []byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0}
				binary.BigEndian.PutUint16(reply[8:], uint16(relay.LocalAddr().(*net.UDPAddr).Port))
				c.Write(reply)
				out, _ := net.ListenUDP("udp4", nil)
				defer out.Close()
				var client atomic.Pointer[net.UDPAddr]
				go func() {
					b := make([]byte, 65535)
					for {
						n, from, err := out.ReadFromUDP(b)
						if err != nil {
							return
						}
						head := []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 0}
						copy(head[4:8], from.IP.To4())
						binary.BigEndian.PutUint16(head[8:], uint16(from.Port))
						if to := client.Load(); to != nil {
							relay.WriteToUDP(append(head, b[:n]...), to)
						}
					}
				}()
				go func() {
					b := make([]byte, 65535)
					for {
						n, from, err := relay.ReadFromUDP(b)
						if err != nil || n < 10 {
							return
						}
						client.Store(from)
						udpCount.Add(1)
						to := &net.UDPAddr{IP: net.IP(b[4:8]), Port: int(binary.BigEndian.Uint16(b[8:10]))}
						out.WriteToUDP(b[10:n], to)
					}
				}()
				io.Copy(io.Discard, c)
			}(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, &tcpCount, &udpCount
}

// Needs root, iptables with TPROXY and internet: MRTT_TPROXY_TEST=1.
// A network namespace stands for a client of the raw subnet; its TCP and UDP must go through the SOCKS5.
func TestLocalProxyInterceptsClientTraffic(t *testing.T) {
	if os.Getenv("MRTT_TPROXY_TEST") != "1" {
		t.Skip("MRTT_TPROXY_TEST=1 and root needed")
	}
	run := func(args ...string) string {
		out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v %s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	exec.Command("ip", "netns", "del", "mrttlp").Run()
	run("ip", "netns", "add", "mrttlp")
	t.Cleanup(func() { exec.Command("ip", "netns", "del", "mrttlp").Run() })
	run("ip", "link", "add", "mrttlp0", "type", "veth", "peer", "name", "mrttlp1")
	t.Cleanup(func() { exec.Command("ip", "link", "del", "mrttlp0").Run() })
	run("ip", "link", "set", "mrttlp1", "netns", "mrttlp")
	run("ip", "addr", "add", "10.199.0.1/24", "dev", "mrttlp0")
	run("ip", "link", "set", "mrttlp0", "up")
	run("ip", "netns", "exec", "mrttlp", "ip", "addr", "add", "10.199.0.2/24", "dev", "mrttlp1")
	run("ip", "netns", "exec", "mrttlp", "ip", "link", "set", "mrttlp1", "up")
	run("ip", "netns", "exec", "mrttlp", "ip", "route", "add", "default", "via", "10.199.0.1")

	oldIface, oldSubnet := rawIfaceName, rawSubnet
	rawIfaceName, rawSubnet = "mrttlp0", netip.MustParsePrefix("10.199.0.0/24")
	t.Cleanup(func() {
		localProxyRuntime.apply(nil)
		rawIfaceName, rawSubnet = oldIface, oldSubnet
	})
	port, tcpCount, udpCount := startTestSOCKS(t)
	if err := localProxyRuntime.apply(&localProxyProfile{ID: "t", Name: "test", Port: port}); err != nil {
		t.Fatal(err)
	}
	// No forwarding or NAT exists for 10.199.0.0/24: only the proxy can carry this traffic.
	out := run("ip", "netns", "exec", "mrttlp", "curl", "-sS", "-m", "10", "-o", "/dev/null", "-w", "%{http_code}", "http://1.1.1.1/")
	if tcpCount.Load() == 0 || !strings.HasPrefix(out, "30") && !strings.HasPrefix(out, "20") {
		t.Fatalf("TCP did not go through the SOCKS5: http %s, connects %d", out, tcpCount.Load())
	}
	query := []byte{0x12, 0x34, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 2, 'y', 'a', 2, 'r', 'u', 0, 0, 1, 0, 1}
	script := "import socket,sys;s=socket.socket(2,2);s.settimeout(5);s.sendto(bytes.fromhex(sys.argv[1]),('8.8.8.8',53));d=s.recv(512);print(len(d))"
	out = run("ip", "netns", "exec", "mrttlp", "python3", "-c", script, hexBytes(query))
	if udpCount.Load() == 0 || strings.TrimSpace(out) == "0" {
		t.Fatalf("UDP did not go through the SOCKS5: %s, datagrams %d", out, udpCount.Load())
	}
	// The VPS's own public address must not be reached through the proxy, nor past the INPUT rule.
	run("ip", "addr", "add", "198.51.100.7/32", "dev", "mrttlp0")
	host, err := net.Listen("tcp", "198.51.100.7:0")
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	var reached atomic.Int32
	go func() {
		for {
			c, err := host.Accept()
			if err != nil {
				return
			}
			reached.Add(1)
			c.Close()
		}
	}()
	if err := blockRawHostInput(rawIfaceName); err != nil {
		t.Fatal(err)
	}
	defer exec.Command("iptables", "-w", "-D", "INPUT", "-i", rawIfaceName, "-m", "mark", "!", "--mark", localProxyMark+"/"+localProxyMark,
		"-m", "comment", "--comment", "MRTT_RAW_MANAGED", "-j", "DROP").Run()
	before := tcpCount.Load()
	exec.Command("ip", "netns", "exec", "mrttlp", "curl", "-sS", "-m", "3", "http://"+host.Addr().String()+"/").Run()
	if reached.Load() != 0 || tcpCount.Load() != before {
		t.Fatalf("a client reached a service of the VPS: %d connections, %d through the SOCKS5", reached.Load(), tcpCount.Load()-before)
	}
	localProxyRuntime.apply(nil)
	if exec.Command("iptables", "-t", "mangle", "-C", "PREROUTING", "-i", "mrttlp0", "-j", localProxyChain).Run() == nil {
		t.Fatal("rules left after switching off")
	}
}

func hexBytes(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, len(b)*2)
	for _, c := range b {
		out = append(out, digits[c>>4], digits[c&15])
	}
	return string(out)
}
