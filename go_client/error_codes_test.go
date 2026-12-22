package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestErrorCodesIgnorePorts(t *testing.T) {
	port := "write udp 10.0.0.2:48612->203.0.113.1:14010: network is unreachable"
	if hasErrorCode(port, "486") || hasErrorCode(port, "401") || isAuthError(errors.New(port)) {
		t.Fatal("порт принят за код ошибки TURN")
	}
	if !hasErrorCode("Allocate error response (error 486: Allocation Quota Reached)", "486") ||
		!isAuthError(errors.New("error 401")) {
		t.Fatal("настоящий код ошибки не найден")
	}
	for _, text := range []string{"error_code=9000", "map[error_code:9000 error_msg:x]", "error_code=5 error_code: 9000"} {
		if !hasVKErrorCode(text, "9000") {
			t.Fatalf("код не найден: %q", text)
		}
	}
	for _, text := range []string{"dial 127.0.0.1:9000: connection refused", "error_code=90001", "error_code=5 port 9000"} {
		if hasVKErrorCode(text, "9000") {
			t.Fatalf("ложный код: %q", text)
		}
	}
	if status, _ := classifyHashCheckError(errors.New("dial udp 127.0.0.1:9000: i/o timeout")); status != "network" {
		t.Fatalf("сетевая ошибка названа %q", status)
	}
}

func TestPendingTUNDispatcherClockRuns(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := NewDispatcherPendingTUN(ctx, NewStats())
	if since := time.Since(d.started); since < 0 || since > time.Minute {
		t.Fatalf("время диспетчера стоит: %v", since)
	}
}
