package udpserver

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"sync"
	"time"
)

func (s *Server) startDNSTCP(ctx context.Context, listener net.Listener) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		stop := context.AfterFunc(ctx, func() { listener.Close() })
		defer stop()
		defer listener.Close()
		var clients sync.WaitGroup
		defer clients.Wait()
		slots := make(chan struct{}, 64)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			select {
			case slots <- struct{}{}:
				clients.Go(func() {
					defer func() { <-slots }()
					s.serveDNSTCP(ctx, conn)
				})
			default:
				conn.Close()
			}
		}
	}()
	return done
}

func (s *Server) serveDNSTCP(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	var size [2]byte
	for {
		if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			return
		}
		if _, err := io.ReadFull(conn, size[:]); err != nil {
			return
		}
		requestLen := int(binary.BigEndian.Uint16(size[:]))
		if requestLen < 12 {
			return
		}
		request := make([]byte, requestLen)
		if _, err := io.ReadFull(conn, request); err != nil {
			return
		}
		response := s.safeHandlePacket(request)
		if len(response) == 0 || len(response) > 65535 {
			return
		}
		if err := conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
			return
		}
		binary.BigEndian.PutUint16(size[:], uint16(len(response)))
		frame := append(size[:], response...)
		if _, err := conn.Write(frame); err != nil {
			return
		}
	}
}
