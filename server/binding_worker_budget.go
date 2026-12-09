package main

import (
	"cmp"
	"slices"
	"sync"
	"time"
)

const (
	bindingWorkerTTL        = 15 * time.Second
	bindingWorkerPeakWindow = 25 * time.Second
)

type bindingWorkerReport struct {
	Device string `json:"worker_device,omitempty"`
	Demand int    `json:"worker_demand,omitempty"`
	Active int    `json:"worker_active,omitempty"`
	Quota  bool   `json:"worker_quota,omitempty"`
	Only   bool   `json:"worker_budget_only,omitempty"`
}

type bindingWorkerClient struct {
	key          string
	demand, peak int
	lastSeen     time.Time
	peakAt       time.Time
}

type bindingWorkerAccount struct {
	capacity  int
	adjusted  time.Time
	lastQuota time.Time
	clients   map[string]bindingWorkerClient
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
		entry = &bindingWorkerAccount{adjusted: now, clients: make(map[string]bindingWorkerClient)}
		b.accounts[account] = entry
	}
	key := profile + "\x00" + report.Device
	demand := min(limit, report.Demand)
	if _, exists := entry.clients[key]; !exists && len(entry.clients) >= 512 {
		return demand
	}
	client := entry.clients[key]
	client.key, client.demand, client.lastSeen = key, demand, now
	active := min(report.Active, demand)
	if active >= client.peak || now.Sub(client.peakAt) >= bindingWorkerPeakWindow {
		client.peak, client.peakAt = active, now
	}
	entry.clients[key] = client

	totalPeak, totalDemand := 0, 0
	clients := make([]bindingWorkerClient, 0, len(entry.clients))
	for _, client := range entry.clients {
		if now.Sub(client.peakAt) < bindingWorkerPeakWindow {
			totalPeak += min(client.peak, client.demand)
		}
		totalDemand += client.demand
		clients = append(clients, client)
	}
	if report.Quota {
		entry.lastQuota = now
		if totalPeak > 0 && now.Sub(entry.adjusted) >= 5*time.Second {
			// A loss or ramp-up in one report does not measure relay capacity.
			entry.capacity = max(len(clients), totalPeak)
			entry.adjusted = now
		}
	} else if entry.capacity > 0 && totalDemand > entry.capacity && now.Sub(entry.lastQuota) >= 15*time.Second &&
		now.Sub(entry.adjusted) >= 15*time.Second {
		entry.capacity = min(totalDemand, entry.capacity+max(1, min(8, entry.capacity/8)))
		entry.adjusted = now
	}
	if len(clients) == 1 || entry.capacity == 0 {
		return demand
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
