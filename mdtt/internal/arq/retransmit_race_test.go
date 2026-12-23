package arq

import (
	"sync/atomic"
	"testing"
	"time"
)

// immediateSender takes every packet out of the queue before PushTXPacket
// returns, as a sender on another core may do.
type immediateSender struct {
	arq  *ARQ
	sent atomic.Int32
}

func (s *immediateSender) PushTXPacket(_ int, packetType uint8, sn uint16, fragmentID uint8, _ uint8, _ uint8, _ time.Duration, _ []byte) bool {
	s.sent.Add(1)
	s.arq.NoteTXPacketDequeued(packetType, sn, fragmentID)
	return true
}

func TestRetransmitContinuesWhenPacketIsSentImmediately(t *testing.T) {
	sender := &immediateSender{}
	a := NewARQ(1, 1, sender, nil, 1000, &testLogger{t}, Config{WindowSize: 32, RTO: 0.05, MaxRTO: 0.1})
	sender.arq = a
	a.sndBuf[0] = &arqDataItem{
		Data: []byte("tail"), CreatedAt: time.Now(), LastSentAt: time.Now().Add(-time.Second),
		Dispatched: true, CurrentRTO: 50 * time.Millisecond,
	}
	for want := int32(1); want <= 3; want++ {
		a.checkRetransmits()
		if got := sender.sent.Load(); got != want {
			t.Fatalf("sent %d times, want %d: the packet is no longer retransmitted", got, want)
		}
		a.sndBuf[0].LastSentAt = time.Now().Add(-time.Second)
	}
	if got := a.sndBuf[0].Retries; got != 3 {
		t.Fatalf("retries = %d, want 3", got)
	}
}

func TestRejectedRetransmitKeepsItsState(t *testing.T) {
	a := NewARQ(1, 1, RejectingPacketEnqueuer{}, nil, 1000, &testLogger{t}, Config{WindowSize: 32, RTO: 0.05, MaxRTO: 0.1})
	before := arqDataItem{
		Data: []byte("x"), CreatedAt: time.Now(), LastSentAt: time.Now().Add(-time.Second),
		Dispatched: true, Retries: 2, CurrentRTO: 50 * time.Millisecond, SampleEligible: true,
	}
	item := before
	a.sndBuf[0] = &item
	a.checkRetransmits()
	if !item.Dispatched || item.Retries != before.Retries || item.CurrentRTO != before.CurrentRTO ||
		!item.LastSentAt.Equal(before.LastSentAt) || !item.SampleEligible {
		t.Fatalf("a rejected retransmission changed the packet: %+v", item)
	}
}
