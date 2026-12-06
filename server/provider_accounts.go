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
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var maxAccountID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
var maxConversationID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

type maxAccount struct {
	Transport      string            `json:"transport"`
	Token          string            `json:"token"`
	DeviceID       string            `json:"device_id"`
	UserAgent      map[string]string `json:"user_agent"`
	ConversationID string            `json:"conversation_id"`
	GroupID        string            `json:"group_id,omitempty"`
	LastRepair     int64             `json:"last_repair,omitempty"`
	// VK only: the session cookies this VPS takes its own token with (see vk_session.go).
	Cookies string `json:"cookies,omitempty"`
}

func (a maxAccount) valid() bool {
	if a.Transport == "vk" {
		return len(a.Token) > 0 && len(a.Token) <= 8192 &&
			len(a.DeviceID) > 0 && len(a.DeviceID) <= 128 &&
			(a.ConversationID == "" || maxConversationID.MatchString(a.ConversationID)) &&
			a.GroupID == "" && len(a.UserAgent) == 0 &&
			len(a.Cookies) <= 16384 && !strings.ContainsAny(a.Cookies, "\r\n")
	}
	return a.Cookies == "" && (a.Transport == "web" || a.Transport == "app") &&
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
	lock, err := s.lock(id)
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
	vkTokens vkSessionTokens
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
	lock, err := p.store.lock(grant.Account)
	if errors.Is(err, unix.EWOULDBLOCK) {
		retry := time.NewTicker(50 * time.Millisecond)
		defer retry.Stop()
		for errors.Is(err, unix.EWOULDBLOCK) {
			select {
			case <-ctx.Done():
				return lease, ctx.Err()
			case <-retry.C:
				lock, err = p.store.lock(grant.Account)
			}
		}
	}
	if err != nil {
		return lease, err
	}
	defer lock.Close()
	account, err := p.store.load(grant.Account)
	if err != nil {
		return lease, err
	}
	if (grant.Provider == "vk") != (account.Transport == "vk") {
		return lease, errors.New("TURN binding: account belongs to another provider")
	}
	var fetch func(maxAccount) (bindingLease, error)
	if grant.Provider == "vk" {
		fetch = func(a maxAccount) (bindingLease, error) { return p.vkLease(ctx, grant, a) }
	} else {
		fetch = func(a maxAccount) (bindingLease, error) {
			token, err := p.auth.callToken(ctx, a, func(rotated string) error {
				account.Token = rotated
				return p.store.save(grant.Account, account)
			})
			if err != nil {
				return lease, fmt.Errorf("%w: %w", errMAXAuthorize, err)
			}
			a.Token = account.Token
			return p.callLease(ctx, grant, a, token)
		}
	}
	lease, err = fetch(account)
	if !errors.Is(err, errCallsGone) || account.ConversationID == "" ||
		(account.Transport != "vk" && account.GroupID == "") || time.Now().Unix()-account.LastRepair < 300 {
		return lease, err
	}
	// Retain the old configuration until the provider confirms a new call.
	account.LastRepair = time.Now().Unix()
	if err := p.store.save(grant.Account, account); err != nil {
		return lease, err
	}
	repair := account
	repair.ConversationID = ""
	return fetch(repair)
}
