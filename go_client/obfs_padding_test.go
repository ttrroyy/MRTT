package main

import (
	"bytes"
	"testing"
)

func TestConcealedPaddingUsesLengthBuckets(t *testing.T) {
	aead, err := getAEAD(make([]byte, wrapKeyLen))
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ObfsConfig{SSRC: 1, PayloadType: 111, PaddingMax: 24}
	state := &ObfsState{}
	wireBuf := make([]byte, 1500)
	wireSize := 0
	for _, size := range []int{1296, 1297, 1300, 1311} {
		payload := bytes.Repeat([]byte{0x45}, size)
		wire, err := sealObfsPacketTo(aead, payload, cfg, state, wireBuf, true)
		if err != nil {
			t.Fatal(err)
		}
		if wireSize == 0 {
			wireSize = len(wire)
		}
		if len(wire) != wireSize || len(wire) > size+rtpHeaderLenLegacy+aead.Overhead()+concealedPaddingBlock ||
			wire[0]&0x20 != 0 {
			t.Fatalf("unexpected wire format for %d bytes: length=%d P=%v", size, len(wire), wire[0]&0x20 != 0)
		}
		dst := make([]byte, size)
		if n, err := openObfsPacketWithPadding(aead, wire, dst, true); err != nil || n != size || !bytes.Equal(dst, payload) {
			t.Fatalf("round trip: %d bytes, %v", n, err)
		}
		wire, err = sealObfsPacketTo(aead, payload, cfg, state, wireBuf, true)
		if err != nil {
			t.Fatal(err)
		}
		wire[len(wire)-1] ^= 1
		if _, err := openObfsPacketWithPadding(aead, wire, dst, true); err == nil {
			t.Fatal("accepted a modified authenticated frame")
		}
	}
}

func BenchmarkObfsSeal(b *testing.B) {
	aead, err := getAEAD(make([]byte, wrapKeyLen))
	if err != nil {
		b.Fatal(err)
	}
	cfg := &ObfsConfig{SSRC: 1, PayloadType: 111, PaddingMax: 24}
	payload := make([]byte, 1300)
	for _, test := range []struct {
		name             string
		reuse, concealed bool
	}{
		{name: "legacy_alloc"},
		{name: "legacy_reuse", reuse: true},
		{name: "concealed_reuse", reuse: true, concealed: true},
	} {
		b.Run(test.name, func(b *testing.B) {
			state := &ObfsState{}
			var dst []byte
			if test.reuse {
				dst = make([]byte, 1500)
			}
			b.ReportAllocs()
			b.SetBytes(int64(len(payload)))
			for b.Loop() {
				if _, err := sealObfsPacketTo(aead, payload, cfg, state, dst, test.concealed); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
