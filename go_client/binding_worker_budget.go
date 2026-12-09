package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

type bindingWorkerRequest struct {
	Provider string `json:"provider"`
	Peer     string `json:"peer"`
	Device   string `json:"worker_device,omitempty"`
	Demand   int    `json:"worker_demand,omitempty"`
	Active   int    `json:"worker_active,omitempty"`
	Quota    bool   `json:"worker_quota,omitempty"`
	Only     bool   `json:"worker_budget_only,omitempty"`
}

type bindingClientBudget struct {
	// Immutable after loading the profile.
	device string
	demand int
	stats  atomic.Pointer[Stats]
	quota  atomic.Bool

	mu      sync.Mutex
	limit   int
	logged  time.Time
	changed chan struct{}
	running map[int]context.CancelFunc
}

func (b *bindingClientBudget) report(only bool) bindingWorkerRequest {
	request := bindingWorkerRequest{Device: b.device, Demand: b.demand, Only: only}
	if stats := b.stats.Load(); stats != nil {
		request.Active = min(b.demand, int(stats.ActiveConnections.Load()))
	}
	if only {
		request.Quota = b.quota.Swap(false)
	}
	return request
}

func (b *bindingClientBudget) negotiated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.limit > 0
}

func (b *bindingClientBudget) apply(limit int) {
	if limit < 1 || limit > 100 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit == limit {
		return
	}
	b.limit = limit
	if b.changed != nil {
		close(b.changed)
		b.changed = nil
	}
	for id, cancel := range b.running {
		if id > limit {
			cancel()
		}
	}
	if now := time.Now(); now.Sub(b.logged) >= workerLimitLogInterval {
		b.logged = now
		log.Printf("[ПОТОКИ] Выделено для устройства %d.", limit)
	}
}

func (b *bindingClientBudget) acquire(ctx context.Context, id int) (context.Context, func()) {
	for ctx.Err() == nil {
		b.mu.Lock()
		if b.limit == 0 || id <= b.limit {
			sctx, cancel := context.WithCancel(ctx)
			if b.running == nil {
				b.running = make(map[int]context.CancelFunc)
			}
			b.running[id] = cancel
			b.mu.Unlock()
			return sctx, func() {
				cancel()
				b.mu.Lock()
				delete(b.running, id)
				b.mu.Unlock()
			}
		}
		if b.changed == nil {
			b.changed = make(chan struct{})
		}
		changed := b.changed
		b.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-changed:
		}
	}
	return ctx, func() {}
}

func (b *turnBinding) watchWorkerBudget(ctx context.Context, stats *Stats) {
	b.workers.stats.Store(stats)
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if !b.workers.negotiated() {
			continue
		}
		request := b.workers.report(true)
		heartbeat, cancel := context.WithTimeout(ctx, 10*time.Second)
		response, err := b.request(heartbeat, request)
		if err == nil {
			var result struct {
				Workers     int `json:"workers"`
				FairWorkers int `json:"fair_workers"`
			}
			if response.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(response.Body, 512)).Decode(&result) == nil &&
				result.FairWorkers > 0 && result.Workers > 0 {
				b.workers.apply(min(result.FairWorkers, result.Workers))
				request.Quota = false
			}
			response.Body.Close()
		}
		cancel()
		if request.Quota {
			b.workers.quota.Store(true)
		}
	}
}
