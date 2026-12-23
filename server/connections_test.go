package main

import (
	"errors"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"
)

// scriptedPacketConn hands out packets, then answers like a closed pion conn: io.EOF at once.
type scriptedPacketConn struct {
	net.PacketConn
	packets [][]byte
	reads   int
}

func (c *scriptedPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	c.reads++
	if c.reads > 100 {
		panic("read loop on a closed connection")
	}
	if len(c.packets) == 0 {
		return 0, &net.UDPAddr{}, io.EOF
	}
	n := copy(p, c.packets[0])
	c.packets = c.packets[1:]
	return n, &net.UDPAddr{}, nil
}

func TestDirectConnSkipsDamagedPacketsAndStopsWhenClosed(t *testing.T) {
	key := make([]byte, wrapKeyLen)
	cfg, err := NewObfsConfig("audio")
	if err != nil {
		t.Fatal(err)
	}
	out, err := NewObfsState()
	if err != nil {
		t.Fatal(err)
	}
	seal := func(text string) []byte {
		packet, err := obfsWrapPacket(key, []byte(text), cfg, out, make([]byte, 1700))
		if err != nil {
			t.Fatal(err)
		}
		return append([]byte(nil), packet...)
	}
	in, err := NewObfsState()
	if err != nil {
		t.Fatal(err)
	}
	first, second := seal("first"), seal("second")
	damaged := append([]byte(nil), second...)
	damaged[len(damaged)-1] ^= 1
	inner := &scriptedPacketConn{packets: [][]byte{first, first, damaged, {1}, second}}
	conn := &directConn{pc: &wrapPacketConn{inner: inner, key: key, selected: 1, obfsCfg: cfg, obfsWrite: in}}
	buffer := make([]byte, 1600)
	for _, want := range []string{"first", "second"} {
		n, err := conn.Read(buffer)
		if err != nil || string(buffer[:n]) != want {
			t.Fatalf("read %q, %v; want %q", buffer[:n], err, want)
		}
	}
	if _, err := conn.Read(buffer); !errors.Is(err, io.EOF) {
		t.Fatalf("closed connection: %v", err)
	}
}

func TestDeletedConfigLosesItsBindings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bindings.json")
	until := time.Now().Add(time.Hour).Unix()
	if err := writeBindingRegistry(path, bindingRegistry{Grants: map[string]bindingGrant{
		"a": {Provider: "vk", Account: "one", Peer: "p.example:1", ExpiresAt: until, PasswordID: wrapKeyID("deleted")},
		"b": {Provider: "max", Account: "two", Peer: "p.example:1", ExpiresAt: until, PasswordID: wrapKeyID("deleted")},
		"c": {Provider: "vk", Account: "one", Peer: "p.example:1", ExpiresAt: until, PasswordID: wrapKeyID("kept")},
		"d": {Provider: "vk", Account: "one", Peer: "p.example:1", ExpiresAt: until},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := revokeConfigBindings(path, "deleted"); err != nil {
		t.Fatal(err)
	}
	registry, err := readBindingRegistry(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(registry.Grants) != 2 || registry.Grants["c"].Account == "" || registry.Grants["d"].Account == "" {
		t.Fatalf("grants left: %v", registry.Grants)
	}
	if err := revokeConfigBindings("", "deleted"); err != nil {
		t.Fatal(err)
	}
	if err := revokeConfigBindings(filepath.Join(t.TempDir(), "none.json"), "deleted"); err != nil {
		t.Fatal(err)
	}
}

func TestConversationGoneSpellings(t *testing.T) {
	for message, code := range map[string]string{
		"expired": "951", "not.found.conversation": "300", "Conversation not found": "300", "conversation_gone": "300",
	} {
		if !conversationGone(code, message) {
			t.Errorf("%s %q must reopen the call", code, message)
		}
	}
	if conversationGone("300", "permission denied") || conversationGone("100", "not.found.conversation") {
		t.Error("another refusal must not reopen the call")
	}
}
