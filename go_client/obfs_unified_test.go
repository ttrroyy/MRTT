package main

import (
	"bytes"
	"testing"
)

func TestUnifiedRTPNegotiatesAndRejectsDuplicatePackets(t *testing.T) {
	cfg, err := NewObfsConfig("unified")
	if err != nil {
		t.Fatal(err)
	}
	state, err := NewObfsState()
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, wrapKeyLen)
	large, small := make([]byte, 900), make([]byte, 80)
	send := func(payload []byte) []byte {
		t.Helper()
		wire, err := obfsWrapPacket(key, payload, cfg, state)
		if err != nil {
			t.Fatal(err)
		}
		plain := make([]byte, len(payload))
		n, err := obfsUnwrapPacket(key, wire, plain)
		if err != nil || n != len(payload) || !bytes.Equal(plain, payload) {
			t.Fatalf("packet did not round trip: n=%d err=%v", n, err)
		}
		return wire
	}
	first := send(large)
	if first[1]&0x7f != 111 || first[1]&0x80 == 0 {
		t.Fatal("require a legacy audio packet with the capability marker")
	}
	var replay mediaReplay
	unmarked := bytes.Clone(first)
	unmarked[1] &^= 0x80
	if !replay.accept(unmarked, state, true) || state.dual.Load() {
		t.Fatal("a legacy peer enabled video")
	}
	if !replay.accept(send(small), state, true) || !state.dual.Load() {
		t.Fatal("the peer did not negotiate the dual mode")
	}
	video, audio := send(large), send(small)
	if video[1]&0x7f != 96 || audio[1]&0x7f != 111 || bytes.Equal(video[8:12], audio[8:12]) {
		t.Fatal("expected independent audio and video RTP streams")
	}
	if !replay.accept(video, state, true) || !replay.accept(audio, state, true) ||
		replay.accept(video, state, true) || replay.accept(audio, state, true) {
		t.Fatal("both streams must accept fresh packets and reject repeats")
	}
}
