package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func testDNSQueryPacket(t *testing.T, name string) []byte {
	t.Helper()
	message := dnsmessage.Message{Header: dnsmessage.Header{ID: 77, RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName(name), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}}}
	payload, err := message.Pack()
	if err != nil {
		t.Fatal(err)
	}
	packet := make([]byte, 28+len(payload))
	packet[0], packet[8], packet[9] = 0x45, 64, 17
	binary.BigEndian.PutUint16(packet[2:], uint16(len(packet)))
	copy(packet[12:], net.IPv4(10, 70, 0, 2).To4())
	copy(packet[16:], net.IPv4(8, 8, 8, 8).To4())
	binary.BigEndian.PutUint16(packet[20:], 40000)
	binary.BigEndian.PutUint16(packet[22:], 53)
	binary.BigEndian.PutUint16(packet[24:], uint16(8+len(payload)))
	copy(packet[28:], payload)
	return packet
}

type testTUN struct{ written chan []byte }

func (testTUN) Read([]byte) (int, error) { return 0, io.EOF }
func (d testTUN) Write(p []byte) (int, error) {
	d.written <- bytes.Clone(p)
	return len(p), nil
}
func (testTUN) Close() error { return nil }

func TestDNSRulesDecideEachQuestion(t *testing.T) {
	dns, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer dns.Close()
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := dns.ReadFrom(buf)
			if err != nil {
				return
			}
			var reply dnsmessage.Message
			if reply.Unpack(buf[:n]) != nil {
				return
			}
			reply.Response = true
			reply.Answers = []dnsmessage.Resource{{
				Header: dnsmessage.ResourceHeader{Name: reply.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 300},
				Body:   &dnsmessage.AResource{A: [4]byte{192, 0, 2, 1}},
			}}
			packed, _ := reply.Pack()
			dns.WriteTo(packed, from)
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	asked, output := io.Pipe()
	rules := &dnsRules{output: output, slots: make(chan struct{}, 4), pending: map[uint64]chan string{}, chains: map[string]*dnsChain{}}
	server := "custom:" + dns.LocalAddr().String()
	chain := newDNSChain(server, buildDNSUpstreams(server, nil))
	rules.chains[server] = chain
	go func() {
		buf := make([]byte, 512)
		for {
			n, err := asked.Read(buf)
			if err != nil {
				return
			}
			fields := strings.Split(strings.TrimSpace(string(buf[:n])), "|")
			if len(fields) != 7 || strings.Join(fields[2:6], "|") != "10.70.0.2|40000|8.8.8.8|53" {
				t.Errorf("question %q", fields)
			}
			decision := map[string]string{"ads.example.test": "block", "own.example.test": "dns|" + server}[fields[6]]
			if decision == "" {
				decision = "pass"
			}
			rules.answer(fields[1] + "|" + decision)
		}
	}()

	previous := dnsRulesMode.Load()
	dnsRulesMode.Store(dnsRulesPerApp)
	defer dnsRulesMode.Store(previous)
	tun := testTUN{make(chan []byte, 1)}
	worker := &WorkerSlot{SendCh: make(chan []byte, 1), PrioCh: make(chan []byte, 1)}
	d := &Dispatcher{ctx: ctx, tunFile: tun, stats: NewStats(), started: time.Now(), workers: []*WorkerSlot{worker}}
	defer d.wg.Wait()

	next := func(name string) (reply dnsmessage.Message, packet []byte) {
		t.Helper()
		if !d.handleDNSRules(testDNSQueryPacket(t, name), rules) {
			t.Fatalf("%s bypassed the rules", name)
		}
		select {
		case packet = <-tun.written:
		case <-time.After(5 * time.Second):
			t.Fatalf("no reply for %s", name)
		}
		if err := reply.Unpack(packet[28:]); err != nil || reply.ID != 77 || !reply.Response {
			t.Fatalf("reply for %s: %+v, %v", name, reply.Header, err)
		}
		return reply, packet
	}
	blocked, packet := next("Ads.example.test.")
	if blocked.RCode != dnsmessage.RCodeNameError || len(blocked.Answers) != 0 {
		t.Fatalf("blocked name answered %+v", blocked)
	}
	if !net.IP(packet[12:16]).Equal(net.IPv4(8, 8, 8, 8)) || !net.IP(packet[16:20]).Equal(net.IPv4(10, 70, 0, 2)) ||
		binary.BigEndian.Uint16(packet[20:]) != 53 || binary.BigEndian.Uint16(packet[22:]) != 40000 {
		t.Fatal("the reply is not addressed to the application")
	}
	var sum uint32
	for i := 0; i < 20; i += 2 {
		sum += uint32(binary.BigEndian.Uint16(packet[i:]))
	}
	if sum = sum&0xffff + sum>>16; sum != 0xffff {
		t.Fatalf("header checksum %x", sum)
	}
	own, _ := next("own.example.test.")
	if len(own.Answers) != 1 || own.Answers[0].Header.TTL != 0 {
		t.Fatalf("own DNS answered %+v", own.Answers)
	}

	other := testDNSQueryPacket(t, "other.example.test.")
	if !d.handleDNSRules(other, rules) {
		t.Fatal("the question was not taken")
	}
	select {
	case sent := <-worker.PrioCh:
		if !bytes.Equal(sent, other) {
			t.Fatal("the passed question changed")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the passed question did not reach the tunnel")
	}
}

func TestDNSRulesLeaveOtherPacketsAlone(t *testing.T) {
	rules := &dnsRules{slots: make(chan struct{}, 1), chains: map[string]*dnsChain{}}
	rules.setServers("8.8.8.8, 1.1.1.1")
	probe := testDNSQueryPacket(t, "example.test.")
	for _, c := range []struct {
		port     uint16
		protocol byte
		dropped  bool
	}{{853, 6, true}, {853, 17, true}, {443, 17, true}, {443, 6, false}, {53, 6, false}} {
		binary.BigEndian.PutUint16(probe[22:], c.port)
		probe[9] = c.protocol
		if got := rules.encryptedDNSProbe(probe); got != c.dropped {
			t.Errorf("port %d protocol %d: dropped %v", c.port, c.protocol, got)
		}
	}
	elsewhere := testDNSQueryPacket(t, "example.test.")
	binary.BigEndian.PutUint16(elsewhere[22:], 853)
	elsewhere[19] = 9
	if rules.encryptedDNSProbe(elsewhere) {
		t.Error("encrypted DNS of another server is dropped")
	}
	broken := testDNSQueryPacket(t, "a|b.test.")
	if _, ok := parseDNSQuestion(broken); ok {
		t.Error("a name with the protocol separator was accepted")
	}
	whole := testDNSQueryPacket(t, "example.test.")
	for size := range whole {
		parseDNSQuestion(whole[:size])
		clearDNSTTL(whole[:size])
		clearPacketDNSTTL(bytes.Clone(whole[:size]))
	}
}

func TestDNSRulesAskGivesUp(t *testing.T) {
	rules := &dnsRules{output: io.Discard, pending: map[uint64]chan string{}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := rules.ask(ctx, dnsQuestion{name: "example.test"}); got != "pass" {
		t.Fatalf("got %q", got)
	}
	rules.answer(fmt.Sprintf("%d|block", rules.nextID))
	if len(rules.pending) != 0 {
		t.Fatal("an abandoned question is still waiting")
	}
}
