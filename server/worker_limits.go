// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"encoding/json"
	"errors"
	"io"
	"iter"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// The RAW wire format identifies a profile by password. The lease advertises
// the same ceiling as RAW admission, and every profile has its own counter.

const maxBindingWorkers = 100

type workerLimits struct {
	Accounts map[string]int            `json:"accounts"` // account ID -> workers
	Configs  map[string]map[string]int `json:"configs"`  // password ID -> provider -> workers
	Defaults map[string]string         `json:"defaults"` // password ID -> service the config link selects
}

var (
	workerLimitsFile   string
	workerBindingsFile string
)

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

func (l workerLimits) profileLimit(passwordID string, grants iter.Seq[bindingGrant], now int64) int {
	limit := maxBindingWorkers
	for provider := range l.Configs[passwordID] {
		limit = min(limit, l.limitFor(passwordID, provider, ""))
	}
	for grant := range grants {
		if grant.PasswordID == passwordID && grant.ExpiresAt > now {
			limit = min(limit, l.limitFor(passwordID, grant.Provider, grant.Account))
		}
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

var rawSessionLimits = struct {
	sync.Mutex
	path   string
	info   os.FileInfo
	grants map[string][]bindingGrant
}{}

func configuredWorkerGrants(path, passwordID string) ([]bindingGrant, error) {
	if path == "" {
		return nil, nil
	}
	rawSessionLimits.Lock()
	defer rawSessionLimits.Unlock()
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if path != rawSessionLimits.path || rawSessionLimits.info == nil ||
		!os.SameFile(info, rawSessionLimits.info) || info.Size() != rawSessionLimits.info.Size() ||
		!info.ModTime().Equal(rawSessionLimits.info.ModTime()) {
		registry, err := readBindingRegistry(path)
		if err != nil {
			return nil, err
		}
		grants := make(map[string][]bindingGrant)
		for _, grant := range registry.Grants {
			grants[grant.PasswordID] = append(grants[grant.PasswordID], grant)
		}
		rawSessionLimits.path, rawSessionLimits.info, rawSessionLimits.grants = path, info, grants
	}
	return rawSessionLimits.grants[passwordID], nil
}

var (
	sessionLimitsMu sync.Mutex
	rawSessionCount = map[string]int{} // password ID -> open raw sessions
)

// acquireRawSession counts a raw session for the config; false means the
// config already has as many sessions as its server binding allows.
func acquireRawSession(passwordID string) (func(), bool) {
	limits, err := readWorkerLimits(workerLimitsFile)
	if err != nil {
		return nil, false
	}
	var grants []bindingGrant
	if len(limits.Accounts) != 0 {
		grants, err = configuredWorkerGrants(workerBindingsFile, passwordID)
		if err != nil {
			return nil, false
		}
	}
	configLimit := limits.profileLimit(passwordID, slices.Values(grants), time.Now().Unix())
	sessionLimitsMu.Lock()
	defer sessionLimitsMu.Unlock()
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
