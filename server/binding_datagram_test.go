package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBindingRequestOverTheTunnelPort(t *testing.T) {
	var calls atomic.Int32
	long := strings.Repeat("x", 2*bindingPartSize)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer secret" || string(body) != `{"provider":"vk"}` {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("MRTT-VK-Stage", "turn")
		json.NewEncoder(w).Encode(map[string]string{"username": long})
	})
	bindingAPI.Store(&handler)
	defer bindingAPI.Store(nil)

	client, server := net.Pipe()
	defer client.Close()
	const message = `BINDING:{"grant":"secret","body":{"provider":"vk"}}`
	go func() {
		defer server.Close()
		serveBindingDatagram(context.Background(), server, message)
	}()
	client.SetDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 2048)
	read := func() string {
		t.Helper()
		n, err := client.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		if n > 1100 {
			t.Fatalf("datagram of %d bytes does not fit a tunnel packet", n)
		}
		return string(buf[:n])
	}
	if got := read(); got != bindingDatagramWait {
		t.Fatalf("no immediate acknowledgement: %q", got)
	}
	whole := func() string {
		var joined string
		for i := range 3 {
			_, chunk, ok := strings.Cut(strings.TrimPrefix(read(), bindingDatagramPart), ":")
			if !ok {
				t.Fatalf("part %d is malformed", i)
			}
			joined += chunk
		}
		return joined
	}
	first := whole()
	var reply bindingDatagramReply
	if err := json.Unmarshal([]byte(first), &reply); err != nil || reply.Status != 200 || reply.Stage != "turn" ||
		!strings.Contains(string(reply.Body), long) {
		t.Fatalf("reply %+v, %v", reply, err)
	}
	// A repeated request means a part was lost: the same reply, no second lease.
	time.Sleep(350 * time.Millisecond)
	if _, err := client.Write([]byte(message)); err != nil {
		t.Fatal(err)
	}
	if again := whole(); again != first || calls.Load() != 1 {
		t.Fatalf("the repeat was served anew, calls %d", calls.Load())
	}
}
