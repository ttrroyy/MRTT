package main

// Кэш кредов VK Teams на диске: приложение перезапускает клиент при каждом
// переподключении, и без него каждый раз регистрировались бы новые гости.
// Файл лежит в приватной папке приложения, права 0600.

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

type teamsStored struct {
	Creds  TurnCredentials
	Minted time.Time
}

var (
	teamsStoreMu   sync.Mutex
	teamsCacheFile string // пусто — на диск не пишем
)

func setTeamsCacheFile(path string) {
	teamsStoreMu.Lock()
	defer teamsStoreMu.Unlock()
	teamsCacheFile = path
}

// readTeamsStoreLocked: повреждённый или отсутствующий файл — пустой кэш.
func readTeamsStoreLocked() map[string]teamsStored {
	entries := map[string]teamsStored{}
	if teamsCacheFile == "" {
		return entries
	}
	raw, err := os.ReadFile(teamsCacheFile)
	if err != nil {
		return entries
	}
	if err := json.Unmarshal(raw, &entries); err != nil || entries == nil {
		return map[string]teamsStored{}
	}
	return entries
}

func writeTeamsStoreLocked(entries map[string]teamsStored) {
	if teamsCacheFile == "" {
		return
	}
	err := func() error {
		raw, err := json.Marshal(entries)
		if err != nil {
			return err
		}
		// Временный файл + rename: пинг и диагностика — отдельные процессы.
		tmp, err := os.CreateTemp(filepath.Dir(teamsCacheFile), "teams-*.tmp")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		_, err = tmp.Write(raw)
		if closeErr := tmp.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
		return os.Rename(tmp.Name(), teamsCacheFile)
	}()
	if err != nil {
		log.Printf("[VK Teams] Кэш кредов не сохранён: %v", err)
	}
}

func loadTeamsStored(cacheID int, now time.Time) (TurnCredentials, bool) {
	teamsStoreMu.Lock()
	defer teamsStoreMu.Unlock()
	e, ok := readTeamsStoreLocked()[strconv.Itoa(cacheID)]
	if !ok || now.Sub(e.Minted) > teamsReuseMaxAge || !now.Add(time.Minute).Before(e.Creds.ExpiresAt) ||
		e.Creds.Username == "" || e.Creds.Password == "" || len(e.Creds.ServerAddrs) == 0 {
		return TurnCredentials{}, false
	}
	return e.Creds, true
}

// The lock lives beside the cache because rename replaces the cache inode.
func lockTeamsStore() (*os.File, error) {
	file, err := os.OpenFile(teamsCacheFile+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	for {
		err = unix.Flock(int(file.Fd()), unix.LOCK_EX)
		if err != unix.EINTR {
			break
		}
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func saveTeamsStored(cacheID int, creds TurnCredentials) {
	teamsStoreMu.Lock()
	defer teamsStoreMu.Unlock()
	if teamsCacheFile == "" {
		return
	}
	lock, err := lockTeamsStore()
	if err != nil {
		log.Printf("[VK Teams] Не удалось заблокировать кэш: %v", err)
		return
	}
	defer lock.Close()
	entries := readTeamsStoreLocked()
	entries[strconv.Itoa(cacheID)] = teamsStored{Creds: creds, Minted: time.Now()}
	writeTeamsStoreLocked(entries)
}

func dropTeamsStored(cacheID int) {
	teamsStoreMu.Lock()
	defer teamsStoreMu.Unlock()
	if teamsCacheFile == "" {
		return
	}
	lock, err := lockTeamsStore()
	if err != nil {
		log.Printf("[VK Teams] Не удалось заблокировать кэш: %v", err)
		return
	}
	defer lock.Close()
	entries := readTeamsStoreLocked()
	key := strconv.Itoa(cacheID)
	if _, ok := entries[key]; ok {
		delete(entries, key)
		writeTeamsStoreLocked(entries)
	}
}
