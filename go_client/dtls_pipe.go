package main

import (
	"errors"
	"net"

	"github.com/cbeuw/connutil"
)

// dtlsPipeLimit is what one direction between DTLS and the relay may hold.
// Beyond it the writer waits, so a slow uplink moves the load to other workers
// instead of growing an unbounded queue of stale packets.
const dtlsPipeLimit = 64 << 10

func dtlsPipe() (relaySide, dtlsSide net.PacketConn) {
	a, b := connutil.LimitedAsyncPacketPipe(dtlsPipeLimit)
	return a, lossyPacketConn{b}
}

// lossyPacketConn drops a packet that could not be queued before the write
// deadline, as a network would. An error here would end a session that only
// has to wait out a stall; the liveness check decides when it is dead.
type lossyPacketConn struct{ net.PacketConn }

func (c lossyPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	n, err := c.PacketConn.WriteTo(p, addr)
	if errors.Is(err, connutil.ErrTimeout) {
		return len(p), nil
	}
	return n, err
}
