package main

import (
	"cmp"
	"slices"
	"sync"
	"time"
)

const bindingWorkerTTL = 30 * time.Second

type bindingWorkerReport struct {
	Device string `json:"worker_device,omitempty"`
	Demand int    `json:"worker_demand,omitempty"`
	Active int    `json:"worker_active,omitempty"`
	Quota  bool   `json:"worker_quota,omitempty"`
	Only   bool   `json:"worker_budget_only,omitempty"`
}

type bindingWorkerClient struct {
	key            string
	demand, active int
	lastSeen       time.Time
}

type bindingWorkerAccount struct {
	capacity int
	adjusted time.Time
	clients  map[string]bindingWorkerClient
}

type bindingWorkerBudgets struct {
	mu       sync.Mutex
	accounts map[string]*bindingWorkerAccount
}

func (b *bindingWorkerBudgets) update(account, profile string, report bindingWorkerReport, limit int, now time.Time) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.accounts == nil {
		b.accounts = make(map[string]*bindingWorkerAccount)
	}
	for id, entry := range b.accounts {
		for key, client := range entry.clients {
			if now.Sub(client.lastSeen) > bindingWorkerTTL {
				delete(entry.clients, key)
			}
		}
		if len(entry.clients) == 0 {
			delete(b.accounts, id)
		}
	}
	entry := b.accounts[account]
	if entry == nil {
		entry = &bindingWorkerAccount{capacity: maxBindingWorkers, clients: make(map[string]bindingWorkerClient)}
		b.accounts[account] = entry
	}
	key := profile + "\x00" + report.Device
	demand := min(limit, report.Demand)
	if _, exists := entry.clients[key]; !exists && len(entry.clients) >= 512 {
		return 1
	}
	entry.clients[key] = bindingWorkerClient{key, demand, min(report.Active, demand), now}

	totalActive, totalDemand := 0, 0
	clients := make([]bindingWorkerClient, 0, len(entry.clients))
	for _, client := range entry.clients {
		totalActive += client.active
		totalDemand += client.demand
		clients = append(clients, client)
	}
	if report.Quota && totalActive > 0 && now.Sub(entry.adjusted) >= 5*time.Second {
		// Respect the capacity actually observed at the provider. Keep a
		// one-worker target for each connected client that can get a slot.
		entry.capacity = max(len(clients), min(entry.capacity, totalActive))
		entry.adjusted = now
	} else if !report.Quota && totalDemand > entry.capacity && totalActive >= entry.capacity-len(clients) &&
		now.Sub(entry.adjusted) >= 15*time.Second {
		entry.capacity = min(totalDemand, entry.capacity+max(1, min(8, entry.capacity/8)))
		entry.adjusted = now
	}
	remaining := max(entry.capacity, len(clients))
	slices.SortFunc(clients, func(a, b bindingWorkerClient) int {
		if order := cmp.Compare(a.demand, b.demand); order != 0 {
			return order
		}
		return cmp.Compare(a.key, b.key)
	})
	for i, client := range clients {
		count := len(clients) - i
		share := remaining / count
		if client.demand > share {
			for j, pending := range clients[i:] {
				if pending.key == key {
					if j < remaining%count {
						share++
					}
					return min(demand, max(1, share))
				}
			}
		}
		if client.key == key {
			return demand
		}
		remaining -= client.demand
	}
	return demand
}
