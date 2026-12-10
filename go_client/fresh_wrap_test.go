package main

import (
	"bytes"
	"context"
	"net"
	"testing"
	"time"
)

func TestFreshWrapClientRetriesLostChallenge(t *testing.T) {
	t.Run("legacy peer", func(t *testing.T) { testFreshWrapClient(t, false) })
	t.Run("padding peer", func(t *testing.T) { testFreshWrapClient(t, true) })
}

func testFreshWrapClient(t *testing.T, concealed bool) {
	t.Helper()
	server, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	key, err := deriveWrapKey("test-fresh-wrap")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := NewObfsConfig("audio")
	if err != nil {
		t.Fatal(err)
	}
	writer, err := NewObfsState()
	if err != nil {
		t.Fatal(err)
	}
	conn := &obfsDirectConn{relay: client, peer: server.LocalAddr(), wrapKey: key, cfg: cfg, writeState: writer}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- conn.handshakeFreshWrap(ctx) }()
	if err := server.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	readHello := func() ([]byte, net.Addr) {
		t.Helper()
		wire := make([]byte, 200)
		n, addr, err := server.ReadFrom(wire)
		if err != nil {
			t.Fatal(err)
		}
		hello := make([]byte, 200)
		m, err := obfsUnwrapPacket(key, wire[:n], hello)
		if err != nil || m != len(wrapHelloPrefix)+wrapNonceBytes || !bytes.HasPrefix(hello[:m], []byte(wrapHelloPrefix)) {
			t.Fatalf("invalid client hello: %v", err)
		}
		return hello[len(wrapHelloPrefix):m], addr
	}
	first, _ := readHello()
	second, addr := readHello()
	if !bytes.Equal(first, second) {
		t.Fatal("retry changed the handshake nonce")
	}
	if !bytes.HasPrefix(first, []byte(wrapPaddingTag)) {
		t.Fatal("client did not offer concealed padding")
	}
	salt := append(second, bytes.Repeat([]byte{9}, wrapNonceBytes)...)
	if concealed {
		copy(salt[wrapNonceBytes:], wrapPaddingTag)
	}
	writeReply := func(salt []byte) error {
		peerWriter, err := NewObfsState()
		if err != nil {
			return err
		}
		wire, err := obfsWrapPacket(key, append([]byte(wrapReplyPrefix), salt...), cfg, peerWriter)
		if err != nil {
			return err
		}
		_, err = server.WriteTo(wire, addr)
		return err
	}
	if err := writeReply(salt); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if conn.sessionIn == nil || conn.sessionOut == nil {
		t.Fatal("missing directional ciphers after handshake")
	}
	if conn.concealedPadding != concealed {
		t.Fatalf("negotiated padding = %v, want %v", conn.concealedPadding, concealed)
	}
}
