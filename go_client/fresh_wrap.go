package main

import (
	"bytes"
	"context"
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

func (c *obfsDirectConn) handshakeFreshWrap(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	deadlineDone := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		c.SetDeadline(time.Now())
		close(deadlineDone)
	})
	defer func() {
		if !stop() {
			<-deadlineDone
		}
		c.SetDeadline(time.Time{})
	}()
	nonce := make([]byte, wrapNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	copy(nonce, wrapPaddingTag)
	hello := append([]byte(wrapHelloPrefix), nonce...)
	expected := append([]byte(wrapReplyPrefix), nonce...)
	var reply [len(wrapReplyPrefix) + 2*wrapNonceBytes]byte
	for ctx.Err() == nil {
		retry := time.Now().Add(650 * time.Millisecond)
		if deadline.Before(retry) {
			retry = deadline
		}
		if err := c.SetDeadline(retry); err != nil {
			return err
		}
		if _, err := c.Write(hello); err != nil {
			return err
		}
		for {
			n, err := c.Read(reply[:])
			if err != nil {
				if e, ok := err.(net.Error); ok && e.Timeout() {
					break
				}
				return err
			}
			if n == len(reply) && bytes.HasPrefix(reply[:n], expected) {
				salt := reply[len(wrapReplyPrefix):]
				if err := c.useFreshWrapKeys(salt); err != nil {
					return err
				}
				c.concealedPadding = bytes.HasPrefix(salt[wrapNonceBytes:], []byte(wrapPaddingTag))
				return nil
			}
		}
	}
	return ctx.Err()
}

// Keep the salt order and key directions in sync with server/fresh_wrap.go.
func (c *obfsDirectConn) useFreshWrapKeys(salt []byte) error {
	keys, err := hkdf.Key(sha256.New, c.wrapKey, salt, wrapKeyContext, 2*wrapKeyLen)
	if err != nil {
		return err
	}
	defer clear(keys)
	out, err := chacha20poly1305.New(keys[:wrapKeyLen])
	if err != nil {
		return err
	}
	in, err := chacha20poly1305.New(keys[wrapKeyLen:])
	if err != nil {
		return err
	}
	c.sessionIn, c.sessionOut = in, out
	c.replay = replayWindow{}
	return nil
}
