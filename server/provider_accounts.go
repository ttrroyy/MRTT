package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"mrtt/internal/webcookies"
)

var maxAccountID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
var maxConversationID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

const vkCallSlots = maxBindingWorkers / 10

type vkCallState struct {
	ID         string `json:"id"`
	LastRepair int64  `json:"last_repair,omitempty"`
}

type maxAccount struct {
	Transport      string            `json:"transport"`
	Token          string            `json:"token"`
	DeviceID       string            `json:"device_id"`
	UserAgent      map[string]string `json:"user_agent"`
	ConversationID string            `json:"conversation_id"`
	GroupID        string            `json:"group_id,omitempty"`
	LastRepair     int64             `json:"last_repair,omitempty"`
	// VK only: the session cookies this VPS takes its own token with (see vk_session.go).
	Cookies string        `json:"cookies,omitempty"`
	VKCalls []vkCallState `json:"vk_calls,omitempty"`
}

func (a maxAccount) valid() bool {
	if a.Transport == "vk" {
		if len(a.VKCalls) >= vkCallSlots {
			return false
		}
		for _, call := range a.VKCalls {
			if call.ID != "" && !maxConversationID.MatchString(call.ID) {
				return false
			}
		}
		return len(a.Token) > 0 && len(a.Token) <= 8192 &&
			len(a.DeviceID) > 0 && len(a.DeviceID) <= 128 &&
			(a.ConversationID == "" || maxConversationID.MatchString(a.ConversationID)) &&
			a.GroupID == "" && len(a.UserAgent) == 0 &&
			len(a.Cookies) <= webcookies.Limit && !strings.ContainsAny(a.Cookies, "\r\n")
	}
	return a.Cookies == "" && len(a.VKCalls) == 0 && (a.Transport == "web" || a.Transport == "app") &&
		len(a.Token) > 0 && len(a.Token) <= 8192 &&
		len(a.DeviceID) > 0 && len(a.DeviceID) <= 128 &&
		len(a.UserAgent) > 0 && len(a.UserAgent) <= 32 &&
		(a.ConversationID == "" || maxConversationID.MatchString(a.ConversationID)) &&
		(a.ConversationID != "" || a.GroupID != "") && len(a.GroupID) <= 128
}

type maxAccountStore struct {
	dir  string
	aead cipher.AEAD
}

func openMAXAccountStore(dir, keyFile string) (*maxAccountStore, error) {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("MAX: account directory must exist and be private (0700)")
	}
	encoded, err := readMAXPrivateFile(keyFile, 128)
	if err != nil {
		return nil, err
	}
	key, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(string(encoded)))
	if err != nil || len(key) != 32 {
		return nil, errors.New("MAX: key file must contain 32 base64-encoded random bytes")
	}
	block, err := aes.NewCipher(key)
	clear(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return &maxAccountStore{dir, aead}, nil
}

func readMAXPrivateFile(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("MAX: expected a private regular file (0600)")
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, errors.New("MAX: cannot read account file")
	}
	return data, nil
}

func (s *maxAccountStore) lock(id string) (*os.File, error) {
	if !maxAccountID.MatchString(id) {
		return nil, errors.New("MAX: invalid account ID")
	}
	return lockServerFile(filepath.Join(s.dir, "."+id+".lock"))
}

// waitLock waits for the lock while another process or lease holds it.
func (s *maxAccountStore) waitLock(ctx context.Context, id string) (*os.File, error) {
	lock, err := s.lock(id)
	if !errors.Is(err, unix.EWOULDBLOCK) {
		return lock, err
	}
	retry := time.NewTicker(50 * time.Millisecond)
	defer retry.Stop()
	for errors.Is(err, unix.EWOULDBLOCK) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-retry.C:
			lock, err = s.lock(id)
		}
	}
	return lock, err
}

// lockToEdit waits as long as a lease may hold the account: the owner's change must not fail because of one.
func (s *maxAccountStore) lockToEdit(id string) (*os.File, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	return s.waitLock(ctx, id)
}

// renewCookies stores the newest cookies of the session in the record, unless the owner has signed in anew meanwhile.
func (p *accountBindingProvider) renewCookies(id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	lock, err := p.store.waitLock(ctx, id)
	if err != nil {
		return err
	}
	defer lock.Close()
	account, err := p.store.load(id)
	if err != nil {
		return err
	}
	newest := p.vkTokens.newest(id, account.Cookies)
	if newest == account.Cookies {
		return nil
	}
	account.Cookies = newest
	return p.store.save(id, account)
}

func (s *maxAccountStore) load(id string) (maxAccount, error) {
	var account maxAccount
	data, err := readMAXPrivateFile(filepath.Join(s.dir, id+".enc"), 32<<10)
	if err != nil {
		return account, err
	}
	plain, err := s.aead.Open(nil, nil, data, []byte("mrtt-max-account-v1:"+id))
	if err != nil {
		return account, errors.New("MAX: account cannot be decrypted")
	}
	defer clear(plain)
	if json.Unmarshal(plain, &account) != nil || !account.valid() {
		return maxAccount{}, errors.New("MAX: invalid account record")
	}
	return account, nil
}

func (s *maxAccountStore) save(id string, account maxAccount) error {
	if !account.valid() {
		return errors.New("MAX: invalid account record")
	}
	body, err := json.Marshal(account)
	if err != nil {
		return err
	}
	defer clear(body)
	if len(body) > 24<<10 {
		return errors.New("MAX: account record is too big")
	}
	file, err := os.CreateTemp(s.dir, ".max-account-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	data := s.aead.Seal(nil, nil, body, []byte("mrtt-max-account-v1:"+id))
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(s.dir, id+".enc"))
}

func (s *maxAccountStore) importAccount(id string, from io.Reader) error {
	lock, err := s.lockToEdit(id)
	if err != nil {
		return err
	}
	defer lock.Close()
	var account maxAccount
	data, err := io.ReadAll(io.LimitReader(from, 24<<10+1))
	if err != nil || len(data) > 24<<10 || json.Unmarshal(data, &account) != nil {
		return errors.New("MAX: expected one account JSON object on stdin")
	}
	defer clear(data)
	previous, err := s.load(id)
	if err == nil && (previous.Transport == "vk") != (account.Transport == "vk") {
		return errors.New("account ID already belongs to a different provider")
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return s.save(id, account)
}

type accountBindingProvider struct {
	store *maxAccountStore
	auth  maxAuthTransport
	calls string
	http  *http.Client
	vkAPI string
	// Tokens taken here from VK sessions, per account.
	vkTokens  vkSessionTokens
	vkCallsMu sync.Mutex
	vkCalls   map[string]*vkSessionCalls
	// Call tokens of MAX accounts, see maxCallToken.
	maxTokensMu sync.Mutex
	maxTokens   map[string]maxCallToken
}

// maxCallTokenReuse — how long one MAX call token serves the account's leases.
const maxCallTokenReuse = 10 * time.Minute

// maxCallToken is the last call token of an account. Every group of every client
// used to sign in to MAX anew, up to ten times per connection: a burst of logins
// into one session, each of which could break on the account's live traffic.
type maxCallToken struct {
	session, device string // the account record the token was issued to
	value           string
	until           time.Time
}

func (p *accountBindingProvider) cachedMAXToken(id string, account maxAccount) string {
	p.maxTokensMu.Lock()
	defer p.maxTokensMu.Unlock()
	cached := p.maxTokens[id]
	// The owner may have bound another session meanwhile (a separate process).
	if cached.session != account.Token || cached.device != account.DeviceID || !time.Now().Before(cached.until) {
		return ""
	}
	return cached.value
}

func (p *accountBindingProvider) keepMAXToken(id string, account maxAccount, value string) {
	p.maxTokensMu.Lock()
	defer p.maxTokensMu.Unlock()
	if value == "" {
		delete(p.maxTokens, id)
		return
	}
	if p.maxTokens == nil {
		p.maxTokens = make(map[string]maxCallToken)
	}
	p.maxTokens[id] = maxCallToken{account.Token, account.DeviceID, value, time.Now().Add(maxCallTokenReuse)}
}

type vkSessionCalls struct {
	calls [vkCallSlots]vkCallState
	// slots guards each call while its lease is fetched; the account file lock
	// is not held for that network exchange.
	slots [vkCallSlots]sync.Mutex
	used  time.Time
}

func newAccountBindingProvider(store *maxAccountStore) *accountBindingProvider {
	client := &http.Client{
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &accountBindingProvider{
		store: store, auth: maxAuthTransport{maxWebSocket, client, dialMAXApp},
		calls: "https://calls.okcdn.ru/fb.do", http: client,
		vkAPI: "https://api.vk.ru/method/messages.getCallToken?v=5.285&client_id=6287487",
	}
}

func (p *accountBindingProvider) lease(ctx context.Context, grant bindingGrant) (bindingLease, error) {
	var lease bindingLease
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	lock, err := p.store.waitLock(ctx, grant.Account)
	if err != nil {
		return lease, err
	}
	unlock := sync.OnceFunc(func() { lock.Close() })
	defer unlock()
	account, err := p.store.load(grant.Account)
	if err != nil {
		return lease, err
	}
	if (grant.Provider == "vk") != (account.Transport == "vk") {
		return lease, errors.New("TURN binding: account belongs to another provider")
	}
	if grant.callSession != "" {
		calls := p.sessionCalls(grant.callSession)
		if calls == nil {
			return lease, errors.New("VK: too many concurrent call sessions")
		}
		// This branch keeps its call in memory and writes nothing to disk, so the
		// account lock is released before the provider exchange (up to 25 s):
		// otherwise every other client of the account waited behind it.
		unlock()
		calls.slots[grant.callSlot].Lock()
		defer calls.slots[grant.callSlot].Unlock()
		call := &calls.calls[grant.callSlot]
		stored := account.Cookies
		defer func() {
			// If this fails, the next lease finds the renewed cookies in memory and stores them.
			if account.Cookies != stored {
				if err := p.renewCookies(grant.Account); err != nil {
					log.Printf("VK: renewed session is not saved yet: %v", err)
				}
			}
		}()
		keep := func(string) {} // stored above, once the exchange is over
		lease, err := p.vkLeaseForCall(ctx, grant, &account, call, keep)
		if errors.Is(err, errCallsGone) && call.ID != "" && time.Since(time.Unix(call.LastRepair, 0)) >= 5*time.Minute {
			call.ID, call.LastRepair = "", time.Now().Unix()
			return p.vkLeaseForCall(ctx, grant, &account, call, keep)
		}
		return lease, err
	}
	// persisted is the record as it is on disk. A rotated MAX token is saved
	// into it, so a rotation during the call repair below does not also write
	// the cleared conversation before the provider confirms a new call.
	persisted := account
	persisted.VKCalls = slices.Clone(account.VKCalls)
	repairPause := int64(300)
	var fetch func(maxAccount) (bindingLease, error)
	if grant.Provider == "vk" {
		fetch = func(a maxAccount) (bindingLease, error) {
			return p.vkLease(ctx, grant, a, func(cookies string) {
				account.Cookies, persisted.Cookies = cookies, cookies
				if err := p.store.save(grant.Account, persisted); err != nil {
					log.Printf("VK: renewed session is not saved yet: %v", err)
				}
			})
		}
	} else {
		// MAX ends an empty call by itself: five minutes without a repair left
		// the binding refusing every client after the second such end.
		repairPause = 60
		// MAX may renew the session token in its LOGIN reply. A client that gave
		// up meanwhile (network change, timeout) must not cancel the exchange:
		// the renewed token would be lost and the binding left with a stale one.
		if err := ctx.Err(); err != nil {
			return lease, err
		}
		deadline, _ := ctx.Deadline()
		if floor := time.Now().Add(12 * time.Second); deadline.Before(floor) {
			deadline = floor
		}
		detached, stop := context.WithDeadline(context.WithoutCancel(ctx), deadline)
		defer stop()
		ctx = detached
		fetch = func(a maxAccount) (bindingLease, error) {
			if token := p.cachedMAXToken(grant.Account, a); token != "" {
				lease, err := p.callLease(ctx, grant, a, token)
				if err == nil || errors.Is(err, errCallsGone) || ctx.Err() != nil {
					return lease, err
				}
				// The token may have expired: sign in and take a new one.
				p.keepMAXToken(grant.Account, a, "")
			}
			token, err := p.auth.callToken(ctx, a, func(rotated string) error {
				account.Token, persisted.Token = rotated, rotated
				return p.store.save(grant.Account, persisted)
			})
			if err != nil {
				return lease, fmt.Errorf("%w: %w", errMAXAuthorize, err)
			}
			a.Token = account.Token
			p.keepMAXToken(grant.Account, a, token)
			return p.callLease(ctx, grant, a, token)
		}
	}
	call := account.callState(grant.callSlot)
	lease, err = fetch(account)
	if !errors.Is(err, errCallsGone) || call.ID == "" ||
		(account.Transport != "vk" && account.GroupID == "") || time.Now().Unix()-call.LastRepair < repairPause {
		return lease, err
	}
	// Retain the old configuration until the provider confirms a new call.
	call.LastRepair = time.Now().Unix()
	account.setCallState(grant.callSlot, call)
	if err := p.store.save(grant.Account, account); err != nil {
		return lease, err
	}
	persisted = account
	persisted.VKCalls = slices.Clone(account.VKCalls)
	call.ID = ""
	account.setCallState(grant.callSlot, call)
	return fetch(account)
}

func (p *accountBindingProvider) sessionCalls(key string) *vkSessionCalls {
	p.vkCallsMu.Lock()
	defer p.vkCallsMu.Unlock()
	now := time.Now()
	for id, calls := range p.vkCalls {
		if now.Sub(calls.used) > 15*time.Minute {
			delete(p.vkCalls, id)
		}
	}
	if p.vkCalls == nil {
		p.vkCalls = make(map[string]*vkSessionCalls)
	}
	calls := p.vkCalls[key]
	if calls == nil {
		if len(p.vkCalls) >= 512 {
			return nil
		}
		calls = &vkSessionCalls{}
		p.vkCalls[key] = calls
	}
	calls.used = now
	return calls
}

func (a maxAccount) callState(slot int) vkCallState {
	if slot == 0 {
		return vkCallState{ID: a.ConversationID, LastRepair: a.LastRepair}
	}
	if slot > len(a.VKCalls) {
		return vkCallState{}
	}
	return a.VKCalls[slot-1]
}

func (a *maxAccount) setCallState(slot int, call vkCallState) {
	if slot == 0 {
		a.ConversationID, a.LastRepair = call.ID, call.LastRepair
		return
	}
	for len(a.VKCalls) < slot {
		a.VKCalls = append(a.VKCalls, vkCallState{})
	}
	a.VKCalls[slot-1] = call
}
