package main

import (
	"bytes"
	"encoding/binary"
	"net"
	"testing"
	"time"
)

func testDownlinkWorkers(ages ...time.Duration) (*rawRouter, []*downlinkWorker) {
	now := time.Now()
	workers := make([]*downlinkWorker, len(ages))
	for i, age := range ages {
		workers[i] = &downlinkWorker{}
		workers[i].noteRx(now.Add(-age))
	}
	r := &rawRouter{sessions: map[string]*rawClientSessions{"10.0.0.2": {workers: append([]*downlinkWorker(nil), workers...)}}}
	return r, workers
}

// После сна клиент поднимает новые потоки, а старые, умершие без
// DISCONNECT_RAW, ещё висят до idleTimeout: downlink на них идти не должен.
func TestRawDownlinkSkipsSilentWorkers(t *testing.T) {
	r, workers := testDownlinkWorkers(2*time.Minute, time.Second, 45*time.Second, 2*time.Second)
	for i := 0; i < 1000; i++ {
		w := r.pickDownlinkConn("10.0.0.2", 1400)
		if w == workers[0] || w == workers[2] {
			t.Fatalf("packet %d went to a silent worker", i)
		}
	}
}

// Молчат все (телефон спит): пакеты идут по кругу, как раньше.
func TestRawDownlinkAllSilentKeepsRoundRobin(t *testing.T) {
	r, workers := testDownlinkWorkers(time.Minute, time.Minute)
	seen := map[*downlinkWorker]bool{}
	for i := 0; i < 200; i++ {
		seen[r.pickDownlinkConn("10.0.0.2", 60)] = true
	}
	if !seen[workers[0]] || !seen[workers[1]] {
		t.Fatal("all-silent client must still get downlink on every worker")
	}
}

func TestRawDownlinkSpreadsOverLiveWorkers(t *testing.T) {
	r, workers := testDownlinkWorkers(time.Second, 3*time.Second, 10*time.Second)
	seen := map[*downlinkWorker]int{}
	for i := 0; i < 300; i++ {
		seen[r.pickDownlinkConn("10.0.0.2", 60)]++
	}
	for i, w := range workers {
		if seen[w] == 0 {
			t.Fatalf("live worker %d got no downlink", i)
		}
	}
}

func testUDPReply(port uint16, payload []byte) []byte {
	pkt := make([]byte, 28, 28+len(payload))
	pkt[0], pkt[9] = 0x45, 17
	copy(pkt[12:], []byte{1, 1, 1, 1, 10, 0, 0, 2})
	binary.BigEndian.PutUint16(pkt[20:], port)
	binary.BigEndian.PutUint16(pkt[22:], 40000)
	binary.BigEndian.PutUint16(pkt[24:], uint16(8+len(payload)))
	return append(pkt, payload...)
}

func TestIsDNSReply(t *testing.T) {
	reply := []byte{1, 2, 0x81, 0x80, 0, 1, 0, 1, 0, 0, 0, 0, 0}
	query := append([]byte(nil), reply...)
	query[2] = 1
	for name, test := range map[string]struct {
		pkt  []byte
		want bool
	}{
		"reply":           {testUDPReply(53, reply), true},
		"other port":      {testUDPReply(443, reply), false},
		"query flag":      {testUDPReply(53, query), false},
		"not DNS":         {testUDPReply(53, bytes.Repeat([]byte{0xff}, 1200)), false},
		"truncated":       {testUDPReply(53, reply)[:30], false},
		"shorter than IP": {testUDPReply(53, reply)[:20], false},
	} {
		if got := isDNSReply(test.pkt); got != test.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestDNSRepeatUsesOtherLiveWorkers(t *testing.T) {
	r, workers := testDownlinkWorkers(time.Second, 2*time.Minute, time.Second, time.Second)
	check := func(name string, first *downlinkWorker, attempt int, want *downlinkWorker) {
		t.Helper()
		if got := r.repeatDownlinkConn("10.0.0.2", first, attempt); got != want {
			t.Error(name)
		}
	}
	check("the first copy must skip a silent worker", workers[0], 1, workers[2])
	check("the second copy takes the next worker", workers[0], 2, workers[3])
	check("the search must wrap around", workers[3], 1, workers[0])
	check("a closed worker is replaced by a live one", &downlinkWorker{}, 1, workers[0])
	check("the address now belongs to another device", &downlinkWorker{deviceID: "other"}, 1, nil)

	r, workers = testDownlinkWorkers(time.Second)
	check("a single worker repeats by itself", workers[0], 2, workers[0])
	delete(r.sessions, "10.0.0.2")
	check("nobody to send to", workers[0], 1, nil)
}

func TestDNSReplyIsRepeated(t *testing.T) {
	r := &rawRouter{sessions: map[string]*rawClientSessions{}}
	first, second := make(chan []byte, 4), make(chan []byte, 4)
	var workers []*downlinkWorker
	for _, got := range []chan []byte{first, second} {
		local, remote := net.Pipe()
		defer remote.Close()
		go func() {
			buf := make([]byte, 2048)
			for {
				n, err := remote.Read(buf)
				if err != nil {
					return
				}
				got <- append([]byte(nil), buf[:n]...)
			}
		}()
		w := r.register("10.0.0.2", local, "test")
		defer r.unregister("10.0.0.2", w)
		workers = append(workers, w)
	}
	pkt := testUDPReply(53, []byte{1, 2, 0x81, 0x80, 0, 1, 0, 1, 0, 0, 0, 0, 0})
	want := append([]byte(nil), pkt...)
	r.repeatDNSReply("10.0.0.2", workers[0], pkt)
	clear(pkt) // the TUN reader reuses its buffer at once
	// The first copy goes through the other worker; with two workers so does
	// the second one.
	for range dnsRepeatDelays {
		select {
		case got := <-second:
			if !bytes.Equal(got, want) {
				t.Fatal("the copy differs from the reply")
			}
		case <-first:
			t.Fatal("the copy went through the same worker")
		case <-time.After(2 * time.Second):
			t.Fatal("no copy")
		}
	}
	for deadline := time.Now().Add(time.Second); dnsRepeats.Load() != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the repeat counter leaks")
		}
	}
}
