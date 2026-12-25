package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"mrtt/internal/webcookies"
)

// VK binds a token to the IP that took it («access_token was given to another ip address»), so a token taken
// in the admin's browser or phone fails here. An account that carries its VK session (cookies) gets its own
// token on this VPS, the way vk.com itself does: POST login.<domain>/?act=web_token.

const vkSessionTokenTTL = 10 * time.Minute

var vkWebDomains = []string{"vk.ru", "vk.com"}

type vkSessionTokens struct {
	mu       sync.Mutex
	tokens   map[string]vkSessionToken
	inFlight map[string]chan struct{}
	// login is the act=web_token address for a domain; tests point it elsewhere.
	login func(domain string) string
}

type vkSessionToken struct {
	value string
	// stored is the session the account record held, cookies the same one as VK renewed it since.
	stored  [sha256.Size]byte
	cookies string
	at      time.Time
}

func (t vkSessionToken) of(session [sha256.Size]byte) bool {
	return t.stored == session || t.cookies != "" && sha256.Sum256([]byte(t.cookies)) == session
}

// vkSessionToken returns the token and the session's newest cookies. VK renews them in its answers as it does for
// a browser; the caller stores them when they differ from its own, or the account would end with the old ones.
func (p *accountBindingProvider) vkSessionToken(ctx context.Context, id, cookies string, fresh bool) (string, string, error) {
	cache, session := &p.vkTokens, sha256.Sum256([]byte(cookies))
	for {
		cache.mu.Lock()
		if cache.tokens == nil {
			cache.tokens = map[string]vkSessionToken{}
			cache.inFlight = map[string]chan struct{}{}
		}
		if wait := cache.inFlight[id]; wait != nil {
			cache.mu.Unlock()
			select {
			case <-wait:
				fresh = false
				continue
			case <-ctx.Done():
				return "", cookies, ctx.Err()
			}
		}
		cached := cache.tokens[id]
		if cached.of(session) {
			cookies = cached.cookies
			if !fresh && cached.value != "" && time.Since(cached.at) < vkSessionTokenTTL {
				cache.mu.Unlock()
				return cached.value, cookies, nil
			}
			// The renewed cookies stay even if VK gives no token now.
			cached.value = ""
			cache.tokens[id] = cached
		} else {
			delete(cache.tokens, id)
		}
		done := make(chan struct{})
		cache.inFlight[id] = done
		cache.mu.Unlock()
		defer func() {
			cache.mu.Lock()
			delete(cache.inFlight, id)
			close(done)
			cache.mu.Unlock()
		}()
		break
	}
	// A client that gives up meanwhile must not lose the cookies of the answer.
	ctx = context.WithoutCancel(ctx)
	var last error
	for _, domain := range vkWebDomains {
		token, renewed, err := p.vkWebToken(ctx, domain, cookies)
		if err == nil {
			cache.mu.Lock()
			cache.tokens[id] = vkSessionToken{token, session, renewed, time.Now()}
			cache.mu.Unlock()
			return token, renewed, nil
		}
		last = err
	}
	return "", cookies, last
}

func (p *accountBindingProvider) vkWebToken(ctx context.Context, domain, cookies string) (string, string, error) {
	address := "https://login." + domain + "/?act=web_token"
	if p.vkTokens.login != nil {
		address = p.vkTokens.login(domain)
	}
	form := url.Values{"version": {"1"}, "app_id": {"6287487"}, "access_token": {""}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(form.Encode()))
	if err != nil {
		return "", cookies, err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Cookie", cookies)
	request.Header.Set("Origin", "https://"+domain)
	request.Header.Set("Referer", "https://"+domain+"/")
	request.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36")
	response, err := p.http.Do(request)
	if err != nil {
		return "", cookies, errors.New("VK: web token request failed")
	}
	defer response.Body.Close()
	var answer struct {
		Data struct {
			Token string `json:"access_token"`
		} `json:"data"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&answer) != nil ||
		answer.Data.Token == "" || len(answer.Data.Token) > 8192 {
		return "", cookies, errors.New("VK: the session gave no token, sign in to VK again")
	}
	return answer.Data.Token, webcookies.Renew(cookies, response, "remixsid"), nil
}
