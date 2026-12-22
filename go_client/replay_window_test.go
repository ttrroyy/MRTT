package main

import (
	"encoding/binary"
	"math/rand"
	"testing"
)

func replayTestPacket(count uint64, step uint32) []byte {
	const initSeq, initTs = uint16(65000), uint32(0xffff0000)
	wire := make([]byte, 12)
	binary.BigEndian.PutUint16(wire[2:4], initSeq+uint16(count))
	binary.BigEndian.PutUint32(wire[4:8], initTs+uint32(count)*step+uint32(count>>16))
	binary.BigEndian.PutUint32(wire[8:12], 7)
	return wire
}

func TestReplayWindowMatchesExactHistory(t *testing.T) {
	for _, step := range []uint32{960, 3000} {
		rng := rand.New(rand.NewSource(int64(step)))
		var w replayWindow
		seen := make(map[uint64]bool)
		highest := uint64(0)
		inTime := uint64(replayWindowSpan)/uint64(step) - 2
		for i := 0; i < 300000; i++ {
			count := highest + 1
			switch rng.Intn(20) {
			case 0: // reordered or repeated
				count = highest - min(highest, uint64(rng.Intn(int(inTime))))
			case 1:
				count = highest + uint64(rng.Intn(300))
			}
			if rng.Intn(20000) == 0 { // the network was gone for a while
				count = highest + uint64(rng.Intn(200000))
			}
			if got := w.accept(replayTestPacket(count, step)); got == seen[count] {
				t.Fatalf("step %d, packet %d (highest %d): accepted=%v, seen before=%v", step, count, highest, got, seen[count])
			}
			seen[count] = true
			highest = max(highest, count)
		}
		if w.accept(replayTestPacket(highest-3*inTime, step)) {
			t.Fatal("a packet older than the window was accepted")
		}
	}
}

func TestReplayWindowSurvivesFullSequenceCycleLoss(t *testing.T) {
	for _, gap := range []uint64{4200, 32768, 40000, 65535, 65536, 65537, 131072} {
		var w replayWindow
		for i := uint64(0); i < 5000; i++ {
			w.accept(replayTestPacket(i, 960))
		}
		for i := 5000 + gap; i < 10000+gap; i++ {
			wire := replayTestPacket(i, 960)
			if !w.accept(wire) || w.accept(wire) {
				t.Fatalf("gap %d: packet %d must be accepted exactly once", gap, i)
			}
		}
		if w.accept(replayTestPacket(4999, 960)) {
			t.Fatalf("gap %d: an old packet was accepted again", gap)
		}
	}
}

func TestReplayWindowRejectsAnotherStream(t *testing.T) {
	var w replayWindow
	if !w.accept(replayTestPacket(1, 960)) {
		t.Fatal("the first packet must be accepted")
	}
	other := replayTestPacket(2, 960)
	other[11] ^= 1
	if w.accept(other) || w.accept(other[:11]) {
		t.Fatal("a packet of another stream or a short one was accepted")
	}
}
