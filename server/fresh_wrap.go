package main

import (
	"bytes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"net"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
)

const (
	wrapHelloPrefix = "MRTT-WRAP2-H"
	wrapReplyPrefix = "MRTT-WRAP2-R"
	wrapNonceBytes  = 32
	wrapKeyContext  = "MRTT-WRAP2:client-to-server|server-to-client"
	wrapPaddingTag  = "WRP2PAD1"
)

// Keep the salt order and key directions in sync with go_client/fresh_wrap.go.
func freshWrapCiphers(key, salt []byte) (cipher.AEAD, cipher.AEAD, error) {
	keys, err := hkdf.Key(sha256.New, key, salt, wrapKeyContext, 2*wrapKeyLen)
	if err != nil {
		return nil, nil, err
	}
	defer zeroBytes(keys)
	fromClient, err := chacha20poly1305.New(keys[:wrapKeyLen])
	if err != nil {
		return nil, nil, err
	}
	toClient, err := chacha20poly1305.New(keys[wrapKeyLen:])
	return fromClient, toClient, err
}

func isWrapHello(packet []byte) bool {
	return len(packet) == len(wrapHelloPrefix)+wrapNonceBytes && bytes.HasPrefix(packet, []byte(wrapHelloPrefix))
}

func isRawGreeting(packet []byte) bool {
	return bytes.Equal(packet, []byte("PING")) || bytes.HasPrefix(packet, []byte("GETCONF_RAW:")) ||
		bytes.HasPrefix(packet, []byte("AUTH:"))
}

// The hello is authenticated by the profile key. The server commits to the
// fresh key pair only after receiving the first application message under it.
func (c *wrapPacketConn) acceptFreshWrap(hello []byte, peer net.Addr) ([]byte, net.Addr, error) {
	salt := make([]byte, 2*wrapNonceBytes)
	copy(salt, hello[len(wrapHelloPrefix):])
	if _, err := rand.Read(salt[wrapNonceBytes:]); err != nil {
		return nil, nil, err
	}
	concealedPadding := bytes.HasPrefix(salt[:wrapNonceBytes], []byte(wrapPaddingTag))
	if concealedPadding {
		copy(salt[wrapNonceBytes:], wrapPaddingTag)
	}
	in, out, err := freshWrapCiphers(c.key, salt)
	if err != nil {
		return nil, nil, err
	}
	reply := append([]byte(wrapReplyPrefix), salt...)
	if err := c.SetDeadline(time.Now().Add(7 * time.Second)); err != nil {
		return nil, nil, err
	}
	defer c.SetDeadline(time.Time{})
	if _, err := c.WriteTo(reply, peer); err != nil {
		return nil, nil, err
	}
	var wire [1700]byte
	plain := make([]byte, 1600)
	for {
		n, addr, err := c.inner.ReadFrom(wire[:])
		if err != nil {
			return nil, nil, err
		}
		packet := wire[:n]
		if m, err := openObfsPacketWithPadding(in, packet, plain, concealedPadding); err == nil {
			if !isRawGreeting(plain[:m]) {
				continue
			}
			c.sessionIn, c.sessionOut = in, out
			c.concealedPadding = concealedPadding
			c.replay = mediaReplay{}
			c.replay.accept(packet, c.obfsWrite, true)
			return plain[:m], addr, nil
		}
		// A lost challenge can be requested again on the same connection.
		if m, err := obfsUnwrapPacket(c.key, packet, plain); err == nil &&
			bytes.Equal(plain[:m], hello) && c.replay.accept(packet, c.obfsWrite, true) {
			if _, err := c.WriteTo(reply, peer); err != nil {
				return nil, nil, err
			}
		}
	}
}
