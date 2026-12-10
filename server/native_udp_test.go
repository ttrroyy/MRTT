package main

import (
	"bytes"
	"context"
	"crypto/cipher"
	"crypto/tls"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/pion/dtls/v3"
	"github.com/pion/dtls/v3/pkg/crypto/selfsign"
)

func TestNativeUDPDispatchesWrapAndDTLS(t *testing.T) {
	cert, err := selfsign.GenerateSelfSigned()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"wrap-main", "wrap-raw", "wrap-raw-padding", "dtls"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			client, err := net.ListenPacket("udp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			var reply [16]byte
			if mode != "dtls" {
				if strings.HasPrefix(mode, "wrap-raw") {
					testFreshWrapListener(t, ctx, client, tls.Certificate{}, mode == "wrap-raw-padding")
				} else {
					testFreshWrapListener(t, ctx, client, cert, false)
				}
				return
			}
			server, err := net.ListenPacket("udp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer server.Close()
			addr := server.LocalAddr()
			go nativeConnection(ctx, server, client.LocalAddr(), cert, nil)
			dtlsClient, err := dtls.Client(client, addr, &dtls.Config{
				InsecureSkipVerify: true, ExtendedMasterSecret: dtls.RequireExtendedMasterSecret,
				CipherSuites: []dtls.CipherSuiteID{dtls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer dtlsClient.Close()
			if err := dtlsClient.HandshakeContext(ctx); err != nil {
				t.Fatal(err)
			}
			dtlsClient.SetDeadline(time.Now().Add(time.Second))
			if _, err := dtlsClient.Write([]byte("PING")); err != nil {
				t.Fatal(err)
			}
			n, err := dtlsClient.Read(reply[:])
			if err != nil || string(reply[:n]) != "PONG" {
				t.Fatalf("DTLS ping failed: %v", err)
			}
		})
	}
}

func testFreshWrapListener(t *testing.T, ctx context.Context, client net.PacketConn, cert tls.Certificate, concealed bool) {
	t.Helper()
	const password = "test-fresh-wrap"
	key, err := deriveWrapKey(password)
	if err != nil {
		t.Fatal(err)
	}
	keys := newWrapKeyStore()
	if err := keys.AddPassword(password); err != nil {
		t.Fatal(err)
	}
	defer keys.RemovePassword(password)
	listener, err := listenWrapped("raw", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}, keys)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		packet, peer, err := listener.Accept()
		if err == nil {
			nativeConnection(ctx, packet, peer, cert, nil)
		}
	}()
	if err := client.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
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
	nonce := bytes.Repeat([]byte{1}, wrapNonceBytes)
	if concealed {
		copy(nonce, wrapPaddingTag)
	}
	hello, err := obfsWrapPacket(key, append([]byte(wrapHelloPrefix), nonce...), cfg, state, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.WriteTo(hello, listener.Addr()); err != nil {
		t.Fatal(err)
	}
	var wire [200]byte
	var reply [200]byte
	n, _, err := client.ReadFrom(wire[:])
	if err != nil {
		t.Fatal(err)
	}
	m, err := obfsUnwrapPacket(key, wire[:n], reply[:])
	if err != nil || m != len(wrapReplyPrefix)+2*wrapNonceBytes ||
		!bytes.HasPrefix(reply[:m], append([]byte(wrapReplyPrefix), nonce...)) {
		t.Fatalf("invalid challenge: %v", err)
	}
	salt := reply[len(wrapReplyPrefix):m]
	if got := bytes.HasPrefix(salt[wrapNonceBytes:], []byte(wrapPaddingTag)); got != concealed {
		t.Fatalf("unexpected padding negotiation: %v", got)
	}
	out, in, err := freshWrapCiphers(key, salt)
	if err != nil {
		t.Fatal(err)
	}
	ping, err := sealObfsPacketTo(out, []byte("PING"), cfg, state, nil, concealed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.WriteTo(ping, listener.Addr()); err != nil {
		t.Fatal(err)
	}
	n, _, err = client.ReadFrom(wire[:])
	if err != nil {
		t.Fatal(err)
	}
	m, err = openObfsPacketWithPadding(in, wire[:n], reply[:], concealed)
	if err != nil || string(reply[:m]) != "PONG" {
		t.Fatalf("fresh WRAP ping failed: %v", err)
	}
}

func TestFreshWrapKeysAreScopedToSessionAndDirection(t *testing.T) {
	key := bytes.Repeat([]byte{1}, wrapKeyLen)
	clientA, serverA, err := freshWrapCiphers(key, bytes.Repeat([]byte{2}, 2*wrapNonceBytes))
	if err != nil {
		t.Fatal(err)
	}
	clientB, _, err := freshWrapCiphers(key, bytes.Repeat([]byte{3}, 2*wrapNonceBytes))
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, clientA.NonceSize())
	message := []byte("sample network frame")
	ciphertext := clientA.Seal(nil, nonce, message, nil)
	if plaintext, err := clientA.Open(nil, nonce, ciphertext, nil); err != nil || !bytes.Equal(plaintext, message) {
		t.Fatal("same session and direction must accept the message")
	}
	for _, wrong := range []cipher.AEAD{serverA, clientB} {
		if _, err := wrong.Open(nil, nonce, ciphertext, nil); err == nil {
			t.Fatal("unexpected message authentication outside its session and direction")
		}
	}
}
