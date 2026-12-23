package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

// A client that cannot reach the HTTPS API sends the same binding request
// through the tunnel port: one datagram "BINDING:{json}" inside the encrypted
// connection. The answer is "BINDING_WAIT" at once, then the reply cut into
// "BINDING_PART:<index>/<count>:<bytes>". The client repeats the request until
// it has every part, so a lost datagram costs a repeat and not the session.
const (
	bindingDatagramPrefix = "BINDING:"
	bindingDatagramWait   = "BINDING_WAIT"
	bindingDatagramPart   = "BINDING_PART:"
	bindingPartSize       = 900
)

// bindingAPI is the /api/turn-binding handler, nil when bindings are off.
var bindingAPI atomic.Pointer[http.HandlerFunc]

type bindingDatagramRequest struct {
	Grant string          `json:"grant"`
	Body  json.RawMessage `json:"body"`
}

type bindingDatagramReply struct {
	Status int             `json:"status"`
	Stage  string          `json:"stage,omitempty"`
	Body   json.RawMessage `json:"body,omitempty"`
}

// bindingRecorder collects the handler's answer.
type bindingRecorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (r *bindingRecorder) Header() http.Header { return r.header }
func (r *bindingRecorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
}
func (r *bindingRecorder) Write(p []byte) (int, error) {
	r.WriteHeader(http.StatusOK)
	return r.body.Write(p)
}

// serveBindingDatagram answers one binding request on an authenticated tunnel
// connection. The grant is checked by the API handler exactly as over HTTPS.
func serveBindingDatagram(ctx context.Context, conn net.Conn, first string) {
	handler := bindingAPI.Load()
	if handler == nil {
		return
	}
	write := func(data []byte) bool {
		conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		_, err := conn.Write(data)
		return err == nil
	}
	if !write([]byte(bindingDatagramWait)) {
		return
	}
	var request bindingDatagramRequest
	reply := bindingDatagramReply{Status: http.StatusBadRequest}
	if json.Unmarshal([]byte(strings.TrimPrefix(first, bindingDatagramPrefix)), &request) == nil {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		r, err := http.NewRequestWithContext(ctx, http.MethodPost, "/api/turn-binding", bytes.NewReader(request.Body))
		if err != nil {
			return
		}
		r.Header.Set("Authorization", "Bearer "+request.Grant)
		recorder := &bindingRecorder{header: make(http.Header)}
		(*handler)(recorder, r)
		reply.Status = max(recorder.status, http.StatusOK)
		reply.Stage = recorder.header.Get("MRTT-VK-Stage") + recorder.header.Get("MRTT-MAX-Stage")
		if json.Valid(recorder.body.Bytes()) {
			reply.Body = recorder.body.Bytes()
		}
	}
	encoded, err := json.Marshal(reply)
	if err != nil {
		return
	}
	var parts [][]byte
	count := (len(encoded) + bindingPartSize - 1) / bindingPartSize
	for i := range count {
		chunk := encoded[i*bindingPartSize : min(len(encoded), (i+1)*bindingPartSize)]
		parts = append(parts, append(fmt.Appendf(nil, "%s%d/%d:", bindingDatagramPart, i, count), chunk...))
	}
	send := func() bool {
		for _, part := range parts {
			if !write(part) {
				return false
			}
		}
		return true
	}
	if !send() {
		return
	}
	// Requests repeated while the account was being asked are already queued:
	// answer at most one of them per interval.
	lastSent, end := time.Now(), time.Now().Add(6*time.Second)
	buf := make([]byte, 1600)
	for conn.SetReadDeadline(end) == nil {
		n, err := conn.Read(buf)
		if err != nil {
			return
		}
		if string(buf[:n]) != first || time.Since(lastSent) < 300*time.Millisecond {
			continue
		}
		if !send() {
			return
		}
		lastSent = time.Now()
	}
}
