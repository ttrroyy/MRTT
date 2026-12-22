package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"sync"
	"time"
)

// ==================== HTTP Control API ====================

func unbindDeviceLocked(password string, entry *PasswordEntry, deviceID string) error {
	if !passwordEntryHasDevice(entry, deviceID) {
		return nil
	}
	removeEntryDeviceBinding(entry, deviceID)
	if err := persistPasswordChangeLocked(password, entry, []string{deviceID}); err != nil {
		return err
	}
	disconnectCredentialDeviceConnections(password, deviceID)
	return nil
}

var profileChallenges = struct {
	sync.Mutex
	items    map[string]time.Time
	attempts map[string]adminAuthAttempt
}{items: make(map[string]time.Time), attempts: make(map[string]adminAuthAttempt)}

func handleAPIProfileChallenge(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"Method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}
	now := time.Now()
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	profileChallenges.Lock()
	for address, attempt := range profileChallenges.attempts {
		if now.Sub(attempt.windowStart) > time.Minute {
			delete(profileChallenges.attempts, address)
		}
	}
	attempt := profileChallenges.attempts[host]
	if attempt.windowStart.IsZero() || now.Sub(attempt.windowStart) > time.Minute {
		attempt = adminAuthAttempt{windowStart: now}
	}
	if attempt.count >= 30 {
		profileChallenges.Unlock()
		http.Error(w, `{"error":"Too many requests"}`, http.StatusTooManyRequests)
		return
	}
	attempt.count++
	profileChallenges.attempts[host] = attempt
	for value, expires := range profileChallenges.items {
		if !expires.After(now) {
			delete(profileChallenges.items, value)
		}
	}
	if len(profileChallenges.items) >= 8192 {
		profileChallenges.Unlock()
		http.Error(w, `{"error":"Too many requests"}`, http.StatusTooManyRequests)
		return
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		profileChallenges.Unlock()
		http.Error(w, `{"error":"Internal error"}`, http.StatusInternalServerError)
		return
	}
	nonce := base64.RawURLEncoding.EncodeToString(b)
	profileChallenges.items[nonce] = now.Add(time.Minute)
	profileChallenges.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"nonce": nonce})
}

func profileKeyID(password string) string {
	sum := sha256.Sum256([]byte("WDTT-PROFILE-ID-v1\x00" + password))
	return hex.EncodeToString(sum[:])
}

func authenticateProfileRequest(r *http.Request, action string) (string, string, bool) {
	deviceID := r.FormValue("device_id")
	nonce := r.FormValue("nonce")
	keyID := r.FormValue("key_id")
	proof, err := hex.DecodeString(r.FormValue("proof"))
	if deviceID == "" || nonce == "" || keyID == "" || err != nil || len(proof) != sha256.Size {
		return "", "", false
	}
	now := time.Now()
	profileChallenges.Lock()
	expires := profileChallenges.items[nonce]
	delete(profileChallenges.items, nonce)
	profileChallenges.Unlock()
	if !expires.After(now) {
		return "", "", false
	}
	dbMutex.Lock()
	defer dbMutex.Unlock()
	if db.profileKeys == nil {
		db.profileKeys = make(map[string]string, len(db.Passwords))
		for password := range db.Passwords {
			db.profileKeys[profileKeyID(password)] = password
		}
	}
	password, found := db.profileKeys[keyID]
	entry := db.Passwords[password]
	if !found || accessExpiredLocked(entry) || accessDisabledLocked(entry) {
		return "", "", false
	}
	mac := hmac.New(sha256.New, []byte(password))
	mac.Write([]byte(action + "\n" + deviceID + "\n" + nonce))
	if !hmac.Equal(proof, mac.Sum(nil)) || !expires.After(time.Now()) {
		return "", "", false
	}
	return password, deviceID, true
}

func handleAPIProfileStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"Method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}
	password, deviceID, valid := authenticateProfileRequest(r, "status")
	if !valid {
		http.Error(w, `{"error":"Unauthorized"}`, http.StatusUnauthorized)
		return
	}
	dbMutex.Lock()
	defer dbMutex.Unlock()
	entry, exists := db.Passwords[password]
	if !exists || accessExpiredLocked(entry) || accessDisabledLocked(entry) {
		http.Error(w, `{"error":"Unauthorized"}`, http.StatusUnauthorized)
		return
	}

	maxDevs := entry.MaxDevices
	if maxDevs <= 0 {
		maxDevs = 1
	}

	boundDevices := len(entry.DeviceIDs)
	if boundDevices == 0 && entry.DeviceID != "" {
		boundDevices = 1
	}

	isCurrentBound := false
	deviceID = rawDeviceKeyLocked(deviceID, password, false, entry)

	activeCount := 0
	activeDevicesMu.Lock()
	if len(entry.DeviceIDs) == 0 && entry.DeviceID != "" {
		if entry.DeviceID == deviceID {
			isCurrentBound = true
		}
		if count := activeDevices[entry.DeviceID]; count > 0 {
			activeCount = 1
		}
	} else {
		for _, id := range entry.DeviceIDs {
			if id == deviceID {
				isCurrentBound = true
			}
			if count := activeDevices[id]; count > 0 {
				activeCount++
			}
		}
	}
	activeDevicesMu.Unlock()

	resp := map[string]interface{}{
		"max_devices":      maxDevs,
		"unlimited":        entry.deviceLimit() < 0,
		"bound_devices":    boundDevices + len(subscriptionSourceSlots(entry, password)),
		"active_devices":   activeCount,
		"is_current_bound": isCurrentBound,
		"expires_at":       effectiveExpiryLocked(entry),
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

func handleAPIProfileUnbind(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"Method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}
	password, deviceID, valid := authenticateProfileRequest(r, "unbind")
	if !valid {
		http.Error(w, `{"error":"Unauthorized"}`, http.StatusUnauthorized)
		return
	}
	dbMutex.Lock()
	defer dbMutex.Unlock()
	entry, exists := db.Passwords[password]
	if !exists || accessExpiredLocked(entry) || accessDisabledLocked(entry) {
		http.Error(w, `{"error":"Unauthorized"}`, http.StatusUnauthorized)
		return
	}
	updated := *entry
	deviceID = rawDeviceKeyLocked(deviceID, password, false, entry)
	if err := unbindDeviceLocked(password, &updated, deviceID); err != nil {
		writeAdminError(w, http.StatusInternalServerError, "failed to save access database")
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(`{"success":true}`))
}
