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
	r, workers = testDownlinkWorkers(2 * time.Minute)
	check("a single silent worker is still the only way", workers[0], 1, workers[0])
	r, workers = testDownlinkWorkers(2*time.Minute, 2*time.Minute)
	check("all are silent: the copy follows the reply", workers[1], 1, workers[1])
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
	waitDNSRepeats(t, 0)
}

// A copy looks for its worker when it is sent, not when the reply arrives.
func TestDNSRepeatFollowsWorkerChanges(t *testing.T) {
	setDNSRepeatDelays(t, 20*time.Millisecond, 200*time.Millisecond)
	queued := func() *downlinkWorker {
		w := &downlinkWorker{sendCh: make(chan []byte, 1), done: make(chan struct{})}
		w.noteRx(time.Now())
		return w
	}
	closed, second, third := queued(), queued(), queued()
	r := &rawRouter{sessions: map[string]*rawClientSessions{"10.0.0.2": {workers: []*downlinkWorker{closed}}}}
	use := func(w *downlinkWorker) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.sessions["10.0.0.2"].workers = []*downlinkWorker{w}
	}
	wait := func(w *downlinkWorker) {
		t.Helper()
		select {
		case <-w.sendCh:
		case <-time.After(2 * time.Second):
			t.Fatal("no copy")
		}
	}
	r.repeatDNSReply("10.0.0.2", closed, []byte("reply"))
	use(second) // the first worker is gone before the first copy
	wait(second)
	use(third) // and its replacement before the second one
	wait(third)
	if len(closed.sendCh) != 0 {
		t.Fatal("a copy went to the closed worker")
	}
	waitDNSRepeats(t, 0)

	// A full queue drops the copies without blocking or leaking the counter.
	third.sendCh <- getBuf2048()
	r.repeatDNSReply("10.0.0.2", third, []byte("reply"))
	waitDNSRepeats(t, 0)
	if len(third.sendCh) != 1 {
		t.Fatal("the queue changed")
	}
}

// The slot stays taken until both copies are gone, in whatever order.
func TestDNSRepeatLimit(t *testing.T) {
	setDNSRepeatDelays(t, 300*time.Millisecond, 10*time.Millisecond)
	w := &downlinkWorker{sendCh: make(chan []byte, 8), done: make(chan struct{})}
	r := &rawRouter{sessions: map[string]*rawClientSessions{"10.0.0.2": {workers: []*downlinkWorker{w}}}}
	dnsRepeats.Store(dnsRepeatLimit - 1)
	defer dnsRepeats.Store(0)
	r.repeatDNSReply("10.0.0.2", w, []byte("last slot"))
	r.repeatDNSReply("10.0.0.2", w, []byte("over the limit"))
	if got := dnsRepeats.Load(); got != dnsRepeatLimit {
		t.Fatalf("%d replies are waiting", got)
	}
	<-w.sendCh // the later copy came first
	time.Sleep(50 * time.Millisecond)
	if got := dnsRepeats.Load(); got != dnsRepeatLimit {
		t.Fatalf("the slot is free while a copy waits: %d", got)
	}
	if got := <-w.sendCh; string(got) != "last slot" {
		t.Fatalf("got %q", got)
	}
	waitDNSRepeats(t, dnsRepeatLimit-1)
	if len(w.sendCh) != 0 {
		t.Fatal("a reply over the limit was repeated")
	}
}

func setDNSRepeatDelays(t *testing.T, first, second time.Duration) {
	old := dnsRepeatDelays
	dnsRepeatDelays[0], dnsRepeatDelays[1] = first, second
	t.Cleanup(func() { dnsRepeatDelays = old })
}

func waitDNSRepeats(t *testing.T, want int32) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); dnsRepeats.Load() != want; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d replies are waiting, want %d", dnsRepeats.Load(), want)
		}
	}
}

// The client was killed without DISCONNECT_RAW and came back at once: replies
// must not go to the workers of its previous run.
func TestRawDownlinkSkipsReplacedWorkers(t *testing.T) {
	now := time.Now()
	r := &rawRouter{sessions: map[string]*rawClientSessions{}}
	add := func(since, rx time.Duration) *downlinkWorker {
		local, remote := net.Pipe()
		t.Cleanup(func() { remote.Close() })
		w := r.register("10.0.0.2", local, "test")
		t.Cleanup(func() { r.unregister("10.0.0.2", w) })
		w.since = now.Add(-since).UnixMilli()
		w.noteRx(now.Add(-rx))
		cs := r.sessions["10.0.0.2"]
		cs.newest = 0
		for _, worker := range cs.workers {
			cs.newest = max(cs.newest, worker.since)
		}
		return w
	}
	used := func() map[*downlinkWorker]bool {
		seen := map[*downlinkWorker]bool{}
		for i := 0; i < 1000; i++ {
			seen[r.pickDownlinkConn("10.0.0.2", 60)] = true
		}
		return seen
	}
	var old []*downlinkWorker
	for i := 0; i < 100; i++ {
		old = append(old, add(time.Minute, 4*time.Second+time.Duration(i)*time.Millisecond))
	}
	// Four seconds of silence are normal between keepalives.
	if n := len(used()); n != 100 {
		t.Fatalf("%d of 100 live workers are used", n)
	}
	first, second := add(3*time.Second, 3*time.Second), add(time.Second, time.Second)
	third := add(1500*time.Millisecond, 0)
	seen := used()
	if len(seen) != 2 || !seen[second] || !seen[third] {
		t.Fatalf("%d workers are used, want the two fresh ones", len(seen))
	}
	if w := r.repeatDownlinkConn("10.0.0.2", second, 1); w != third {
		t.Fatal("a DNS copy went to a replaced worker")
	}
	// A worker that speaks again is alive, whenever it was registered.
	first.noteRx(now)
	old[0].noteRx(now)
	if seen = used(); len(seen) != 4 || !seen[first] || !seen[old[0]] {
		t.Fatalf("%d workers are used, want 4", len(seen))
	}
	// The new workers left: the others are used as before.
	r.unregister("10.0.0.2", first)
	r.unregister("10.0.0.2", second)
	r.unregister("10.0.0.2", third)
	if n := len(used()); n != 100 {
		t.Fatalf("%d of 100 workers are used after the new ones left", n)
	}
}

// The phone sleeps after a reconnect: all are silent, the newest still serves.
func TestRawDownlinkSleepingAfterReplacement(t *testing.T) {
	r, workers := testDownlinkWorkers(25*time.Second, 15*time.Second)
	cs := r.sessions["10.0.0.2"]
	workers[1].since = workers[1].lastRx.Load()
	cs.newest = workers[1].since
	for i := 0; i < 100; i++ {
		if r.pickDownlinkConn("10.0.0.2", 60) != workers[1] {
			t.Fatal("the newest worker must be used")
		}
	}
	workers[0].noteRx(time.Now().Add(-2 * time.Minute))
	workers[1].noteRx(time.Now().Add(-time.Minute))
	cs.newest = workers[1].lastRx.Load()
	for i := 0; i < 100; i++ {
		if r.pickDownlinkConn("10.0.0.2", 60) == nil {
			t.Fatal("the path is lost")
		}
	}
}
