package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestBindingDatagramCollectsPartsAndRepeats(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	go func() {
		buf := make([]byte, 2048)
		for try := 0; ; try++ {
			n, err := server.Read(buf)
			if err != nil {
				return
			}
			if string(buf[:n]) != "BINDING:{}" {
				return
			}
			if try == 0 {
				server.Write([]byte("BINDING_WAIT"))
				server.Write([]byte("BINDING_PART:1/2:world"))
				continue // The first part is lost until the client repeats.
			}
			server.Write([]byte("BINDING_PART:0/2:hello "))
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	reply, err := askBindingDatagram(ctx, client, []byte("BINDING:{}"))
	if err != nil || string(reply) != "hello world" {
		t.Fatalf("reply %q, %v", reply, err)
	}
}

func TestBindingDatagramReportsAnOlderServer(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	go func() {
		buf := make([]byte, 2048)
		for {
			if _, err := server.Read(buf); err != nil {
				return
			}
		}
	}()
	_, err := askBindingDatagram(context.Background(), client, []byte("BINDING:{}"))
	if !errors.Is(err, errBindingRelayUnsupported) {
		t.Fatalf("got %v", err)
	}
}

// The whole path: HTTPS refused, the request goes to the tunnel port and the
// refusal reported there reaches the user as usual.
func TestBindingUsesTheTunnelPortWhenHTTPSIsBlocked(t *testing.T) {
	server, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	key, err := deriveWrapKey("test-binding-relay")
	if err != nil {
		t.Fatal(err)
	}
	go serveTestWrap(server, key, func(request string) []string {
		if !strings.Contains(request, `"grant":"g"`) || !strings.Contains(request, `"provider":"vk"`) {
			return nil
		}
		return []string{"BINDING_WAIT", `BINDING_PART:0/1:{"status":502,"stage":"start-call"}`}
	})
	closed, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	endpoint := "https://" + closed.Addr().String() + "/api/turn-binding"
	closed.Close()
	b, err := newTestBinding(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	b.relay = &bindingRelay{tp: &TurnParams{WrapKey: key, ObfsMode: "audio"}, peer: server.LocalAddr().(*net.UDPAddr), direct: true}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_, _, _, err = b.requestCallCredentials(ctx, false, 0)
	if err == nil || err.Error() != vkBindingRefusal("start-call").Error() {
		t.Fatalf("got %v", err)
	}
	if !time.Now().Before(b.relay.preferUntil) {
		t.Fatal("the working path is not remembered")
	}
}

func newTestBinding(endpoint string) (*turnBinding, error) {
	return &turnBinding{provider: "vk", endpoint: endpoint, grant: "g", peer: "vpn.test:56000",
		client: &http.Client{Timeout: 2 * time.Second}, requestSlot: make(chan struct{}, 1)}, nil
}

// serveTestWrap is the server end of one WRAP session.
func serveTestWrap(packets net.PacketConn, key []byte, answer func(string) []string) {
	wire, plain := make([]byte, 2048), make([]byte, 2048)
	n, addr, err := packets.ReadFrom(wire)
	if err != nil {
		return
	}
	m, err := obfsUnwrapPacket(key, wire[:n], plain)
	if err != nil {
		return
	}
	salt := append(bytes.Clone(plain[len(wrapHelloPrefix):m]), bytes.Repeat([]byte{9}, wrapNonceBytes)...)
	cfg, _ := NewObfsConfig("audio")
	state, _ := NewObfsState()
	reply, err := obfsWrapPacket(key, append([]byte(wrapReplyPrefix), salt...), cfg, state)
	if err != nil {
		return
	}
	packets.WriteTo(reply, addr)
	conn := &obfsDirectConn{relay: packets, peer: addr, wrapKey: key, cfg: cfg, writeState: state}
	if conn.useFreshWrapKeys(salt) != nil {
		return
	}
	conn.sessionIn, conn.sessionOut = conn.sessionOut, conn.sessionIn
	for {
		n, err := conn.Read(plain)
		if err != nil {
			return
		}
		for _, message := range answer(string(plain[:n])) {
			conn.Write([]byte(message))
		}
	}
}
