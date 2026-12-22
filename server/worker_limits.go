// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

const maxBindingWorkers = 100

// Keep the SSH flag and the existing file so upgrades preserve link defaults.
func manageWorkerLimits(path string, input io.Reader) (any, error) {
	var request struct {
		Op        string   `json:"op"`
		Passwords []string `json:"passwords"`
		Password  string   `json:"password"`
		Provider  string   `json:"provider"`
	}
	if json.NewDecoder(io.LimitReader(input, 1<<20)).Decode(&request) != nil || len(request.Passwords) > 4096 {
		return nil, errors.New("invalid provider defaults request")
	}
	lock, err := lockServerFileWait(path+".lock", 5*time.Second)
	if err != nil {
		return nil, err
	}
	defer lock.Close()

	settings := struct {
		Defaults map[string]string `json:"defaults"`
	}{}
	raw, err := os.ReadFile(path)
	if !errors.Is(err, os.ErrNotExist) &&
		(err != nil || len(raw) > 1<<20 || json.Unmarshal(raw, &settings) != nil) {
		return nil, errors.New("invalid provider defaults file")
	}
	switch request.Op {
	case "get":
		defaults := make([]string, len(request.Passwords))
		for i, password := range request.Passwords {
			defaults[i] = settings.Defaults[wrapKeyID(password)]
		}
		return map[string]any{"defaults": defaults}, nil
	case "default":
		if request.Password == "" || len(request.Password) > 256 || (request.Provider != "vk" && request.Provider != "max") {
			return nil, errors.New("invalid default service")
		}
	default:
		return nil, errors.New("only default service configuration is supported")
	}
	if settings.Defaults == nil {
		settings.Defaults = make(map[string]string)
	}
	settings.Defaults[wrapKeyID(request.Password)] = request.Provider
	file, err := os.CreateTemp(filepath.Dir(path), ".worker-limits-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := json.NewEncoder(file).Encode(settings); err != nil {
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return nil, err
	}
	return map[string]string{"status": "ok"}, nil
}
