package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type bindingGrant struct {
	Provider string `json:"provider"`
	Account  string `json:"account"`
	// Accounts lists every account when the config has several of one provider;
	// Account stays the first of them, so an older server still issues from it.
	Accounts    []string `json:"accounts,omitempty"`
	Peer        string   `json:"peer"`
	ExpiresAt   int64    `json:"expires_at"`
	PasswordID  string   `json:"password_id,omitempty"`
	callSlot    int
	callSession string
}

// sameBinding — the grant names the same binding, whatever its term.
func (g bindingGrant) sameBinding(other bindingGrant) bool {
	return g.Provider == other.Provider && g.Peer == other.Peer && g.PasswordID == other.PasswordID &&
		slices.Equal(g.accountList(), other.accountList())
}

func (g bindingGrant) accountList() []string {
	if len(g.Accounts) != 0 {
		return g.Accounts
	}
	return []string{g.Account}
}

// accountCooldowns remembers accounts that recently failed to issue a lease, so
// the next requests start with a working one instead of waiting for them again.
type accountCooldowns struct {
	mu    sync.Mutex
	until map[string]time.Time
}

const accountCooldown = time.Minute

func (c *accountCooldowns) note(account string, failed bool, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !failed {
		delete(c.until, account)
		return
	}
	if c.until == nil {
		c.until = make(map[string]time.Time)
	}
	c.until[account] = now.Add(accountCooldown)
}

// order spreads the call slots of one client over the accounts and puts the
// accounts that failed lately last.
func (c *accountCooldowns) order(provider string, accounts []string, slot int, now time.Time) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var ready, failed []string
	for i := range accounts {
		id := accounts[(slot+i)%len(accounts)]
		if now.Before(c.until[provider+":"+id]) {
			failed = append(failed, id)
		} else {
			ready = append(ready, id)
		}
	}
	return append(ready, failed...)
}

type bindingRegistry struct {
	Sockets map[string]string       `json:"sockets"`
	Grants  map[string]bindingGrant `json:"grants"`
}

type bindingLease struct {
	Username      string   `json:"username"`
	Password      string   `json:"password"`
	URLs          []string `json:"urls"`
	ExpiresAt     int64    `json:"expires_at"`
	Workers       int      `json:"workers,omitempty"` // the most raw sessions the config may open
	FairWorkers   int      `json:"fair_workers,omitempty"`
	VKCallSlots   int      `json:"vk_call_slots,omitempty"`
	MAXLeaseSlots int      `json:"max_lease_slots,omitempty"`
	DNSDomain     string   `json:"dns_domain,omitempty"` // current MDTT domain: clients follow a change
}

// mdttDomainFile holds the MDTT domain deploy.sh configured; a client that
// still uses the previous one learns the new domain from its next lease.
var mdttDomainFile = "/etc/mdtt/current"

func currentMDTTDomain() string {
	raw, err := os.ReadFile(mdttDomainFile)
	if err != nil || len(raw) > 128 {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func readBindingRegistry(path string) (bindingRegistry, error) {
	var registry bindingRegistry
	file, err := os.Open(path)
	if err != nil {
		return registry, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return registry, errors.New("реестр привязок должен быть закрытым обычным файлом")
	}
	const maxRegistry = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(file, maxRegistry+1))
	if err != nil || len(raw) > maxRegistry || json.Unmarshal(raw, &registry) != nil ||
		registry.Grants == nil {
		return registry, errors.New("неверный реестр привязок TURN")
	}
	for provider, socket := range registry.Sockets {
		if (provider != "vk" && provider != "max") || !filepath.IsAbs(socket) {
			return registry, errors.New("неверный адаптер привязки TURN")
		}
	}
	return registry, nil
}

var (
	errAccountBusy  = errors.New("account is busy")
	errInvalidLease = errors.New("unusable TURN parameters")
)

const (
	// leasesPerAccount bounds the provider exchanges of one account at a time.
	leasesPerAccount = 4
	// leaseWait — how long a request waits for a place. Phones that share an
	// account often start together; a refusal costs each of them three seconds.
	leaseWait = 2 * time.Second
)

func turnBindingHandler(path string, accountProvider *accountBindingProvider) http.HandlerFunc {
	requestAdmission := make(chan struct{}, 128)
	requestSlots := make(chan struct{}, 48)
	var accountMu sync.Mutex
	inFlight := make(map[string]int)
	var budgets bindingWorkerBudgets
	var cooldowns accountCooldowns
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		encoded, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		secret, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
		if !ok || err != nil || len(secret) != 32 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		select {
		case requestAdmission <- struct{}{}:
			defer func() { <-requestAdmission }()
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		registry, err := readBindingRegistry(path)
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		digest := sha256.Sum256(secret)
		grant, exists := registry.Grants[hex.EncodeToString(digest[:])]
		now := time.Now().Unix()
		if !exists || grant.Account == "" || grant.Peer == "" || grant.ExpiresAt <= now || !grant.passwordActive() {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(5 * time.Second))
		var request struct {
			Provider    string `json:"provider"`
			Peer        string `json:"peer"`
			CallSlot    int    `json:"call_slot,omitempty"`
			CallSession string `json:"call_session,omitempty"`
			bindingWorkerReport
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&request) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if grant.Provider != request.Provider || grant.Peer != request.Peer {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		socket := registry.Sockets[grant.Provider]
		if request.CallSlot < 0 || request.CallSlot >= vkCallSlots ||
			request.CallSlot > 0 && grant.Provider == "max" && (socket != "" || accountProvider == nil) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if request.CallSession != "" {
			decoded, err := base64.RawURLEncoding.Strict().DecodeString(request.CallSession)
			if grant.Provider != "vk" || err != nil || len(decoded) != 16 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
		}
		// Configs with the same set of accounts share their worker budget.
		account := grant.Provider + ":" + strings.Join(grant.accountList(), ",")
		profile := hex.EncodeToString(digest[:])
		report := request.bindingWorkerReport
		hasReport := report.Device != "" && len(report.Device) <= 96 && report.Demand > 0 &&
			report.Demand <= maxBindingWorkers && report.Active >= 0 && report.Active <= report.Demand
		if report.Only {
			if !hasReport {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			share := report.Demand
			if grant.Provider == "max" {
				share = budgets.update(account, profile, report, maxBindingWorkers, time.Now())
			}
			writeAdminJSON(w, http.StatusOK, map[string]int{
				"workers":      maxBindingWorkers,
				"fair_workers": share,
			})
			return
		}
		// Lightweight budget heartbeats must still reach the server while all
		// provider lease requests are in flight.
		select {
		case requestSlots <- struct{}{}:
			defer func() { <-requestSlots }()
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if socket == "" && (grant.Provider != "max" && grant.Provider != "vk" || accountProvider == nil) {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		var lease bindingLease
		issue := func(id string, last bool) error {
			key := grant.Provider + ":" + id
			accountMu.Lock()
			if inFlight[key] >= leasesPerAccount {
				accountMu.Unlock()
				return errAccountBusy
			}
			inFlight[key]++
			accountMu.Unlock()
			defer func() {
				accountMu.Lock()
				if inFlight[key]--; inFlight[key] == 0 {
					delete(inFlight, key)
				}
				accountMu.Unlock()
			}()
			providerGrant := grant
			providerGrant.Account = id
			if socket != "" {
				lease, err = requestBindingLease(r.Context(), socket, providerGrant)
				return err
			}
			// MAX fetches a fresh lease per group for the same conversation.
			if grant.Provider == "vk" {
				providerGrant.callSlot = request.CallSlot
			}
			if request.CallSession != "" {
				providerGrant.callSession = id + ":" + profile + ":" + request.CallSession
			}
			ctx := r.Context()
			if !last {
				// The client waits 30 s in all: a silent account must leave time for the next one.
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 12*time.Second)
				defer cancel()
			}
			lease, err = accountProvider.lease(ctx, providerGrant)
			if err == nil && !validBindingLease(lease, grant) {
				err = errInvalidLease
			}
			return err
		}
		order := cooldowns.order(grant.Provider, grant.accountList(), request.CallSlot, time.Now())
		var refusal error
		for waitUntil := time.Now().Add(leaseWait); ; {
			var busy []string
			for i, id := range order {
				err = issue(id, i == len(order)-1)
				if err == nil {
					cooldowns.note(grant.Provider+":"+id, false, time.Now())
					break
				}
				if r.Context().Err() != nil {
					break
				}
				if errors.Is(err, errAccountBusy) {
					busy = append(busy, id)
					continue
				}
				refusal = err
				if len(order) > 1 {
					cooldowns.note(grant.Provider+":"+id, true, time.Now())
					fmt.Fprintf(os.Stderr, "%s account %s issued no TURN: %v\n", strings.ToUpper(grant.Provider), id, err)
				}
			}
			// The accounts left are taken by other requests: wait for a place.
			if err == nil || len(busy) == 0 || r.Context().Err() != nil || time.Now().After(waitUntil) {
				break
			}
			order = busy
			select {
			case <-r.Context().Done():
			case <-time.After(50 * time.Millisecond):
			}
		}
		if errors.Is(err, errAccountBusy) && refusal == nil {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if err != nil && refusal != nil {
			err = refusal
		}
		if errors.Is(err, errInvalidLease) {
			err = nil // Reported below as the "turn" stage.
		}
		if errors.Is(err, errMAXLogin) {
			w.WriteHeader(http.StatusConflict)
			return
		}
		if err != nil || !validBindingLease(lease, grant) {
			if grant.Provider == "vk" {
				stage := "turn"
				var vkErr *vkBindingError
				switch {
				case errors.Is(err, errCallsGone):
					stage = "call-missing"
				case errors.As(err, &vkErr):
					stage = vkErr.stage
				case err != nil:
					stage = "adapter"
				}
				w.Header().Set("MRTT-VK-Stage", stage)
			}
			if grant.Provider == "max" {
				stage := "turn"
				switch {
				case errors.Is(err, errMAXSocket):
					stage = "socket"
				case errors.Is(err, errMAXInit):
					stage = "init"
				case errors.Is(err, errMAXSession):
					stage = "login"
				case errors.Is(err, errMAXCallToken):
					stage = "call-token"
				case errors.Is(err, errMAXAuthorize):
					stage = "calls-login"
				case errors.Is(err, errMAXStartCall):
					stage = "call"
				case errors.Is(err, errCallsGone):
					stage = "call-missing"
				}
				w.Header().Set("MRTT-MAX-Stage", stage)
			}
			// Error text names the refused step only; tokens never enter these errors.
			fmt.Fprintf(os.Stderr, "%s binding failed: %v\n", strings.ToUpper(grant.Provider), err)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		current, err := readBindingRegistry(path)
		fresh := current.Grants[hex.EncodeToString(digest[:])]
		// The same binding with a new term (the admin extended or shortened the
		// config meanwhile) keeps its lease under the current term; a replaced
		// account, peer or config, a revoked grant or a moved socket does not.
		if err != nil || !fresh.sameBinding(grant) ||
			current.Sockets[grant.Provider] != socket || time.Now().Unix() >= fresh.ExpiresAt || !fresh.passwordActive() {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		lease.ExpiresAt = min(lease.ExpiresAt, fresh.ExpiresAt)
		if !validBindingLease(lease, fresh) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		lease.Workers = maxBindingWorkers
		if hasReport {
			lease.FairWorkers = report.Demand
			if grant.Provider == "max" {
				lease.FairWorkers = budgets.update(account, profile, report, maxBindingWorkers, time.Now())
			}
		}
		lease.DNSDomain = currentMDTTDomain()
		if socket == "" {
			if grant.Provider == "max" {
				lease.MAXLeaseSlots = vkCallSlots
			} else {
				lease.VKCallSlots = vkCallSlots
			}
		}
		writeAdminJSON(w, http.StatusOK, lease)
	}
}

func (grant bindingGrant) passwordActive() bool {
	if grant.PasswordID == "" {
		return true
	} // Existing grants are still revoked through the registry.
	dbMutex.Lock()
	defer dbMutex.Unlock()
	if db == nil {
		return false
	}
	if db.MainPassword != "" && wrapKeyID(db.MainPassword) == grant.PasswordID {
		return true
	}
	for password, entry := range db.Passwords {
		if wrapKeyID(password) == grant.PasswordID {
			// Subscription members keep ExpiresAt 0: their term and on/off state
			// come from the subscription and its source config.
			return entry != nil && !accessExpiredLocked(entry) && !accessDisabledLocked(entry)
		}
	}
	return false
}

func requestBindingLease(ctx context.Context, socket string, grant bindingGrant) (bindingLease, error) {
	var lease bindingLease
	transport := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}
	client := &http.Client{
		Transport: transport, Timeout: 8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	body, _ := json.Marshal(map[string]string{"provider": grant.Provider, "account": grant.Account, "peer": grant.Peer})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://adapter/lease", bytes.NewReader(body))
	if err != nil {
		return lease, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return lease, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return lease, errors.New("адаптер не выдал TURN-доступ")
	}
	const maxLease = 16 << 10
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxLease+1))
	if err != nil || len(raw) > maxLease || json.Unmarshal(raw, &lease) != nil {
		return lease, errors.New("адаптер выдал некорректный TURN-доступ")
	}
	return lease, nil
}

func validBindingLease(lease bindingLease, grant bindingGrant) bool {
	now := time.Now().Unix()
	if len(lease.Username) == 0 || len(lease.Username) > 512 || len(lease.Password) == 0 ||
		len(lease.Password) > 512 || len(lease.URLs) == 0 || len(lease.URLs) > 8 ||
		lease.ExpiresAt <= now+10 || lease.ExpiresAt > now+600 || lease.ExpiresAt > grant.ExpiresAt {
		return false
	}
	for _, address := range lease.URLs {
		scheme, _, hasScheme := strings.Cut(address, ":")
		if !hasScheme || (!strings.EqualFold(scheme, "turn") && !strings.EqualFold(scheme, "turns")) || len(address) > 512 {
			return false
		}
	}
	return true
}
