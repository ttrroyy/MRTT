// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Worker limits for server bindings: each VK/MAX account has a ceiling, and
// each config may have a lower one per provider. A config gets the smaller of
// the two, both in the lease it receives and in the raw sessions it may open.

const maxBindingWorkers = 100

type workerLimits struct {
	Accounts map[string]int            `json:"accounts"` // account ID -> workers
	Configs  map[string]map[string]int `json:"configs"`  // password ID -> provider -> workers
	Defaults map[string]string         `json:"defaults"` // password ID -> service the config link selects
}

var workerLimitsFile string

func (l workerLimits) limitFor(passwordID, provider, account string) int {
	limit := maxBindingWorkers
	if v := l.Accounts[account]; v > 0 && v < limit {
		limit = v
	}
	if v := l.Configs[passwordID][provider]; v > 0 && v < limit {
		limit = v
	}
	return limit
}

func readWorkerLimits(path string) (workerLimits, error) {
	limits := workerLimits{Accounts: map[string]int{}, Configs: map[string]map[string]int{}, Defaults: map[string]string{}}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) || path == "" {
		return limits, nil
	}
	if err != nil || len(raw) > 1<<20 || json.Unmarshal(raw, &limits) != nil {
		return limits, errors.New("invalid worker limits file")
	}
	if limits.Accounts == nil {
		limits.Accounts = map[string]int{}
	}
	if limits.Configs == nil {
		limits.Configs = map[string]map[string]int{}
	}
	if limits.Defaults == nil {
		limits.Defaults = map[string]string{}
	}
	return limits, nil
}

func writeWorkerLimits(path string, limits workerLimits) error {
	data, err := json.Marshal(limits)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".worker-limits-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

// manageWorkerLimits is the app's SSH entry point. Requests on stdin:
//
//	{"op":"get","passwords":[...]}                         account limits and each config's limits
//	{"op":"account","account":"id","workers":n}             0 removes the account limit
//	{"op":"config","password":"...","provider":"vk","workers":n}
func manageWorkerLimits(path string, input io.Reader) (any, error) {
	var request struct {
		Op        string   `json:"op"`
		Passwords []string `json:"passwords"`
		Password  string   `json:"password"`
		Account   string   `json:"account"`
		Provider  string   `json:"provider"`
		Workers   int      `json:"workers"`
	}
	if json.NewDecoder(io.LimitReader(input, 1<<20)).Decode(&request) != nil || len(request.Passwords) > 4096 ||
		request.Workers < 0 || request.Workers > maxBindingWorkers {
		return nil, errors.New("invalid worker limits request")
	}
	lock, err := lockServerFile(path + ".lock")
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	limits, err := readWorkerLimits(path)
	if err != nil {
		return nil, err
	}
	switch request.Op {
	case "get":
		configs := make([]map[string]int, len(request.Passwords))
		for i, password := range request.Passwords {
			configs[i] = limits.Configs[wrapKeyID(password)]
			if configs[i] == nil {
				configs[i] = map[string]int{}
			}
		}
		defaults := make([]string, len(request.Passwords))
		for i, password := range request.Passwords {
			defaults[i] = limits.Defaults[wrapKeyID(password)]
		}
		return map[string]any{"accounts": limits.Accounts, "configs": configs, "defaults": defaults, "max": maxBindingWorkers}, nil
	case "default":
		if request.Password == "" || len(request.Password) > 256 || (request.Provider != "vk" && request.Provider != "max") {
			return nil, errors.New("invalid default service")
		}
		limits.Defaults[wrapKeyID(request.Password)] = request.Provider
	case "account":
		if !maxAccountID.MatchString(request.Account) {
			return nil, errors.New("invalid account ID")
		}
		if request.Workers == 0 {
			delete(limits.Accounts, request.Account)
		} else {
			limits.Accounts[request.Account] = request.Workers
		}
	case "config":
		if request.Password == "" || len(request.Password) > 256 || (request.Provider != "vk" && request.Provider != "max") {
			return nil, errors.New("invalid config limit")
		}
		id := wrapKeyID(request.Password)
		if limits.Configs[id] == nil {
			limits.Configs[id] = map[string]int{}
		}
		if request.Workers == 0 {
			delete(limits.Configs[id], request.Provider)
		} else {
			limits.Configs[id][request.Provider] = request.Workers
		}
		if len(limits.Configs[id]) == 0 {
			delete(limits.Configs, id)
		}
	default:
		return nil, errors.New("unknown worker limits operation")
	}
	if err := writeWorkerLimits(path, limits); err != nil {
		return nil, err
	}
	return map[string]string{"status": "ok"}, nil
}

// The raw path does not see which provider carried a session, so it applies
// the limit the config last received with a binding lease.
type sessionLimit struct {
	limit   int
	expires time.Time
}

var (
	sessionLimitsMu sync.Mutex
	sessionLimits   = map[string]sessionLimit{} // password ID -> limit from the last lease
	rawSessionCount = map[string]int{}          // password ID -> open raw sessions
)

func rememberLeaseLimit(passwordID string, limit int) {
	if passwordID == "" {
		return
	}
	sessionLimitsMu.Lock()
	sessionLimits[passwordID] = sessionLimit{limit, time.Now().Add(30 * time.Minute)}
	sessionLimitsMu.Unlock()
}

// acquireRawSession counts a raw session for the config; false means the
// config already has as many sessions as its server binding allows.
func acquireRawSession(passwordID string) (func(), bool) {
	limits, err := readWorkerLimits(workerLimitsFile)
	if err != nil {
		return nil, false
	}
	configLimit := maxBindingWorkers
	for _, limit := range limits.Configs[passwordID] {
		if limit > 0 && limit < configLimit {
			configLimit = limit
		}
	}
	sessionLimitsMu.Lock()
	defer sessionLimitsMu.Unlock()
	entry, limited := sessionLimits[passwordID]
	if limited && time.Now().After(entry.expires) {
		delete(sessionLimits, passwordID)
		limited = false
	}
	if limited && entry.limit > 0 {
		configLimit = min(configLimit, entry.limit)
	}
	if rawSessionCount[passwordID] >= configLimit {
		return nil, false
	}
	rawSessionCount[passwordID]++
	return func() {
		sessionLimitsMu.Lock()
		if rawSessionCount[passwordID]--; rawSessionCount[passwordID] <= 0 {
			delete(rawSessionCount, passwordID)
		}
		sessionLimitsMu.Unlock()
	}, true
}
