package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestHTTPProbeExcludesConnectionSetup(t *testing.T) {
	var requests atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer endpoint.Close()

	const dialDelay = 160 * time.Millisecond
	var dials atomic.Int32
	transport := &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		dials.Add(1)
		time.Sleep(dialDelay)
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}}
	req, err := http.NewRequest(http.MethodGet, endpoint.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	sample, err := measureHTTPProbe(req, transport)
	if err != nil {
		t.Fatal(err)
	}
	if sample.Code != http.StatusNoContent || sample.Millis < 1 ||
		time.Duration(sample.Millis)*time.Millisecond > time.Since(start)-dialDelay/2 {
		t.Fatalf("HTTP measurement included dialing: %+v, wall time %s", sample, time.Since(start))
	}
	if requests.Load() != 3 || dials.Load() != 1 {
		t.Fatalf("requests=%d, connections=%d", requests.Load(), dials.Load())
	}
}

func TestHTTPProbeMeasuresErrorStatus(t *testing.T) {
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer endpoint.Close()

	req, err := http.NewRequest(http.MethodGet, endpoint.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := measureHTTPProbe(req, &http.Transport{})
	if err != nil || result.Code != http.StatusForbidden || result.Millis < 1 {
		t.Fatalf("expected a measurable response, got %+v: %v", result, err)
	}
}

func TestHTTPProbeStopsAfterFiveSeconds(t *testing.T) {
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(9 * time.Second):
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer endpoint.Close()

	req, err := http.NewRequest(http.MethodGet, endpoint.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = measureHTTPProbe(req, &http.Transport{})
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) || elapsed < 5*time.Second || elapsed > 6500*time.Millisecond {
		t.Fatalf("expected a five-second timeout, got %v after %v", err, elapsed)
	}
}
