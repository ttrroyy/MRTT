package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"
)

type desiredFile struct {
	path         string
	templatePath string
	last         *[sha256.Size]byte
}

func parseDesiredPasswords(data []byte, template []string) (map[string]*PasswordEntry, *appRouting, error) {
	type row struct {
		Password      string          `json:"password"`
		Name          string          `json:"name"`
		ExpiresAt     int64           `json:"expires_at"`
		VkHash        string          `json:"vk_hash"`
		IsDeactivated bool            `json:"is_deactivated"`
		Routing       json.RawMessage `json:"app_routing"`
	}
	var body struct {
		Passwords []row           `json:"passwords"`
		Routing   json.RawMessage `json:"app_routing"`
	}
	if err := json.Unmarshal(data, &body); err != nil || body.Passwords == nil {
		return nil, nil, errors.New("ожидается JSON с массивом passwords")
	}
	globalRule, err := appRoutingOptions(body.Routing, nil, template)
	if err != nil {
		return nil, nil, err
	}
	passwords := make(map[string]*PasswordEntry, len(body.Passwords))
	for i, row := range body.Passwords {
		rule, err := appRoutingOptions(row.Routing, globalRule, template)
		if err != nil {
			return nil, nil, fmt.Errorf("запись %d: %w", i+1, err)
		}
		if row.Password == "" || len(row.Password) > 256 || strings.TrimSpace(row.Password) != row.Password ||
			strings.ContainsRune(row.Password, '|') || strings.IndexFunc(row.Password, unicode.IsControl) != -1 ||
			row.ExpiresAt < 0 {
			return nil, nil, fmt.Errorf("запись %d: неверный пароль или срок действия", i+1)
		}
		if _, exists := passwords[row.Password]; exists {
			return nil, nil, fmt.Errorf("запись %d: повтор пароля", i+1)
		}
		passwords[row.Password] = &PasswordEntry{
			Label: row.Name, ExpiresAt: row.ExpiresAt, VkHash: row.VkHash, IsDeactivated: row.IsDeactivated,
			AppRouting: rule,
		}
	}
	return passwords, globalRule, nil
}

func (d *desiredFile) reload() error {
	const maxDesiredSize = 4 << 20
	file, err := os.Open(d.path)
	if err != nil {
		return err
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return errors.New("нужен обычный файл --desired")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxDesiredSize+1))
	if err != nil {
		return err
	}
	if len(data) > maxDesiredSize {
		return errors.New("файл --desired больше 4 МиБ")
	}
	var template []string
	hasher := sha256.New()
	hasher.Write(data)
	if d.templatePath != "" {
		file, err := os.Open(d.templatePath)
		if err != nil {
			return err
		}
		defer file.Close()
		if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
			return errors.New("нужен обычный файл --routing-template")
		}
		const limit = 64 << 10
		body, err := io.ReadAll(io.LimitReader(file, limit+1))
		if err != nil || len(body) > limit {
			return errors.New("не удалось прочитать --routing-template (не более 64 КиБ)")
		}
		hasher.Write([]byte{0}) // A valid desired JSON file cannot contain a raw NUL.
		hasher.Write(body)
		for _, line := range strings.Split(string(body), "\n") {
			host, _, _ := strings.Cut(line, "#")
			host = strings.ToLower(strings.TrimSpace(host))
			if host != "" {
				template = append(template, host)
			}
		}
	}
	sum := [sha256.Size]byte(hasher.Sum(nil))
	if d.last != nil && sum == *d.last {
		return nil
	}
	passwords, globalRule, err := parseDesiredPasswords(data, template)
	if err != nil {
		return err
	}

	dbMutex.Lock()
	defer dbMutex.Unlock()
	if _, exists := passwords[db.MainPassword]; exists {
		return errors.New("пароль владельца нельзя задавать через --desired")
	}
	next := *db
	next.Passwords = passwords
	next.profileKeys = nil
	next.OwnerAppRouting = globalRule
	next.Devices = make(map[string]*ClientDevice, len(db.Devices))
	for id, dev := range db.Devices {
		next.Devices[id] = dev
	}
	for password, old := range db.Passwords {
		if old == nil {
			continue
		}
		if old.SubscriptionID != "" {
			if _, duplicate := passwords[password]; duplicate {
				return errors.New("пароль подписки нельзя задавать через --desired")
			}
			passwords[password] = old
			continue
		}
		if desired := passwords[password]; desired != nil {
			updated := *old
			updated.Label = desired.Label
			updated.ExpiresAt = desired.ExpiresAt
			updated.VkHash = desired.VkHash
			updated.IsDeactivated = desired.IsDeactivated
			updated.AppRouting = desired.AppRouting
			passwords[password] = &updated
			continue
		}
		for _, id := range entryDeviceIDs(old) {
			owner, consistent := deviceOwnerIDLocked(id)
			if consistent && owner == wrapKeyID(password) {
				delete(next.Devices, id)
			}
		}
	}
	if err := saveDatabase(&next); err != nil {
		return err
	}
	old := db
	db = &next
	if err := refreshWrapKeysFromDBLocked(); err != nil {
		return err
	}
	for password := range old.Passwords {
		if entry := passwords[password]; isPasswordExpired(entry) || entry.IsDeactivated {
			disconnectCredentialConnections(password)
		}
	}
	d.last = &sum
	return nil
}
