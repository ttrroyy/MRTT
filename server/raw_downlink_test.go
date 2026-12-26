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

// downlinkAges describes a worker: how long ago it registered and last spoke.
type downlinkAges struct{ since, rx time.Duration }

func agedDownlinkWorkers(ages ...downlinkAges) (*rawRouter, []*downlinkWorker) {
	r, workers := testDownlinkWorkers(make([]time.Duration, len(ages))...)
	now := time.Now()
	for i, age := range ages {
		workers[i].since = now.Add(-age.since).UnixMilli()
		workers[i].noteRx(now.Add(-age.rx))
	}
	return r, workers
}

func downlinkShare(r *rawRouter, size int) map[*downlinkWorker]int {
	r.sessions["10.0.0.2"].scanned = 0
	share := map[*downlinkWorker]int{}
	for i := 0; i < 20000; i++ {
		share[r.pickDownlinkConn("10.0.0.2", size)]++
	}
	return share
}

// The client was killed without DISCONNECT_RAW and came back at once: replies
// must not go to the workers of its previous run.
func TestRawDownlinkSkipsReplacedWorkers(t *testing.T) {
	const old, fresh = 100, 100
	var ages []downlinkAges
	for i := 0; i < old; i++ { // the last packets arrive just before the kill
		ages = append(ages, downlinkAges{time.Minute, 2*time.Second + time.Duration(i)*time.Millisecond})
	}
	for i := 0; i < fresh; i++ { // the new workers rise one by one
		since := 1500*time.Millisecond - time.Duration(i)*10*time.Millisecond
		ages = append(ages, downlinkAges{since, since})
	}
	ages[old+7].rx = 0 // the only new worker that has sent data so far
	r, workers := agedDownlinkWorkers(ages...)
	share := downlinkShare(r, 60)
	for i, w := range workers[:old] {
		if share[w] != 0 {
			t.Fatalf("%d replies went to the replaced worker %d", share[w], i)
		}
	}
	// The new workers registered before the only one that has spoken wait for
	// their own first packet; it is a keepalive at the latest.
	if len(share) != fresh-7 {
		t.Fatalf("%d new workers are used, want %d", len(share), fresh-7)
	}
	workers[old].noteRx(time.Now())
	if share = downlinkShare(r, 60); len(share) != fresh {
		t.Fatalf("%d of %d new workers are used", len(share), fresh)
	}
	for i := 1; i <= 2; i++ {
		if w := r.repeatDownlinkConn("10.0.0.2", workers[old], i); w == nil || share[w] == 0 {
			t.Fatal("a DNS copy went to a replaced worker")
		}
	}
	// A packet that was on its way when the client died changes nothing.
	workers[0].lastRx.Store(workers[old].since + 100)
	if share = downlinkShare(r, 60); len(share) != fresh {
		t.Fatalf("%d workers are used after a late packet, want %d", len(share), fresh)
	}
	// The new workers left at once: the old ones are the only way.
	for _, w := range workers[old:] {
		w.conn, _ = net.Pipe()
		w.sendCh, w.done = make(chan []byte), make(chan struct{})
		close(w.done)
		r.unregister("10.0.0.2", w)
	}
	if share = downlinkShare(r, 60); len(share) != old {
		t.Fatalf("%d of %d workers are used", len(share), old)
	}
}

// One worker of a live client reconnects during a download: the others have
// sent nothing but keepalives, one carries the acknowledgements.
func TestRawDownlinkKeepsWorkersOfOneWayDownload(t *testing.T) {
	var ages []downlinkAges
	for i := 0; i < 10; i++ {
		ages = append(ages, downlinkAges{time.Minute, 4 * time.Second})
	}
	ages[3].rx = 0
	for _, reconnected := range []time.Duration{0, 400 * time.Millisecond, time.Second, 3 * time.Second} {
		r, workers := agedDownlinkWorkers(append(ages[:10:10], downlinkAges{reconnected, reconnected})...)
		share := downlinkShare(r, 1400)
		for i, w := range workers {
			if share[w] < 20000/len(workers)/2 {
				t.Errorf("reconnected %v ago: worker %d got %d of 20000 packets", reconnected, i, share[w])
			}
		}
	}
}

// The phone sleeps after a reconnect: the newest worker serves until any of the
// others speaks, and with everyone silent for long the path is not lost.
func TestRawDownlinkSleepingAfterReplacement(t *testing.T) {
	r, workers := agedDownlinkWorkers(downlinkAges{time.Minute, 25 * time.Second},
		downlinkAges{time.Minute, 25 * time.Second}, downlinkAges{15 * time.Second, 15 * time.Second})
	if share := downlinkShare(r, 60); len(share) != 1 || share[workers[2]] == 0 {
		t.Fatal("the newest worker must be used")
	}
	workers[0].noteRx(time.Now())
	if share := downlinkShare(r, 60); len(share) != 3 {
		t.Fatalf("%d of 3 workers are used after the phone woke up", len(share))
	}
	// Everyone is silent for long, but the first two were replaced before that.
	r, workers = agedDownlinkWorkers(downlinkAges{5 * time.Minute, 3 * time.Minute}, downlinkAges{5 * time.Minute, 3 * time.Minute},
		downlinkAges{2 * time.Minute, time.Minute}, downlinkAges{2 * time.Minute, time.Minute})
	if share := downlinkShare(r, 60); len(share) != 2 || share[workers[2]] == 0 || share[workers[3]] == 0 {
		t.Fatalf("a sleeping client gets packets on %d workers, want its 2 new ones", len(share))
	}
	for _, w := range workers {
		w.noteRx(time.Now().Add(-time.Minute))
		w.since = w.lastRx.Load()
	}
	if share := downlinkShare(r, 60); share[nil] != 0 {
		t.Fatal("the path is lost")
	}
}
