package main

import (
	"context"
	"crypto/tls"
	"net"
	"time"

	"github.com/pion/dtls/v3"
)

type firstPacket struct {
	net.PacketConn
	data []byte
	peer net.Addr
}

func (c *firstPacket) ReadFrom(dst []byte) (int, net.Addr, error) {
	if c.data == nil {
		return c.PacketConn.ReadFrom(dst)
	}
	n := copy(dst, c.data)
	c.data = nil
	return n, c.peer, nil
}

func nativeConnection(ctx context.Context, packet net.PacketConn, peer net.Addr, cert tls.Certificate, router *rawRouter) {
	defer packet.Close()
	wrapped, isWrapped := packet.(*wrapPacketConn)
	if isWrapped {
		defer wrapped.releaseCredential()
	}
	stop := context.AfterFunc(ctx, func() { packet.Close() })
	defer stop()
	if packet.SetReadDeadline(time.Now().Add(10*time.Second)) != nil {
		return
	}
	var buffer [1600]byte
	n, addr, err := packet.ReadFrom(buffer[:])
	if err != nil {
		return
	}
	if packet.SetReadDeadline(time.Time{}) != nil {
		return
	}
	first := &firstPacket{PacketConn: packet, data: buffer[:n], peer: addr}
	if isWrapped && isWrapHello(first.data) {
		first.data, first.peer, err = wrapped.acceptFreshWrap(first.data, peer)
		if err == nil {
			handleConnRaw(ctx, &directConn{pc: first, addr: peer}, router)
		}
		return
	}
	// The first packet has already passed the password-authenticated outer wrapper.
	if len(cert.Certificate) == 0 || n < 13 || buffer[0] != 22 || buffer[1] != 0xfe {
		return
	}
	conn, err := dtls.ServerWithOptions(first, peer, dtls.WithCertificates(cert),
		dtls.WithExtendedMasterSecret(dtls.RequireExtendedMasterSecret),
		dtls.WithCipherSuites(dtls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256),
		dtls.WithConnectionIDGenerator(dtls.RandomCIDGenerator(8)), dtls.WithMTU(1100),
		// The default window of 64 drops packets that a relay delivers late.
		dtls.WithReplayProtectionWindow(1024))
	if err != nil {
		return
	}
	defer conn.Close()
	handshake, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if conn.HandshakeContext(handshake) != nil {
		return
	}
	handleConnRaw(ctx, conn, router)
}
