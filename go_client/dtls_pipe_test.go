package main

import (
	"testing"
	"time"
)

func TestDTLSPipeIsBoundedAndDropsOnDeadline(t *testing.T) {
	relaySide, dtlsSide := dtlsPipe()
	defer relaySide.Close()
	packet := make([]byte, 1000)
	if err := dtlsSide.SetWriteDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	for range 200 {
		if n, err := dtlsSide.WriteTo(packet, nil); err != nil || n != len(packet) {
			t.Fatalf("a stalled relay must not fail the session: n=%d err=%v", n, err)
		}
	}
	queued := 0
	buf := make([]byte, 2000)
	_ = relaySide.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	for {
		n, _, err := relaySide.ReadFrom(buf)
		if err != nil {
			break
		}
		queued += n
	}
	if queued == 0 || queued > dtlsPipeLimit+2*len(packet) {
		t.Fatalf("queued %d bytes, limit %d", queued, dtlsPipeLimit)
	}

	// The queue works again once the relay reads.
	_ = dtlsSide.SetWriteDeadline(time.Time{})
	_ = relaySide.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := dtlsSide.WriteTo(packet, nil); err != nil {
		t.Fatal(err)
	}
	if n, _, err := relaySide.ReadFrom(buf); err != nil || n != len(packet) {
		t.Fatalf("pipe did not recover: n=%d err=%v", n, err)
	}

	// A writer waiting on a full queue without a deadline (DTLS close_notify)
	// is released when the relay side goes away.
	blocked := make(chan error, 1)
	go func() {
		for {
			if _, err := dtlsSide.WriteTo(packet, nil); err != nil {
				blocked <- err
				return
			}
		}
	}()
	time.Sleep(100 * time.Millisecond)
	relaySide.Close()
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("the writer is still blocked after the pipe was closed")
	}
}
