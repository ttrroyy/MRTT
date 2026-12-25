package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"
)

type vkBindingError struct {
	stage string
	err   error
}

func (e *vkBindingError) Error() string { return e.err.Error() }
func (e *vkBindingError) Unwrap() error { return e.err }

func (p *accountBindingProvider) vkLease(ctx context.Context, grant bindingGrant, account maxAccount, keep func(string)) (bindingLease, error) {
	call := account.callState(grant.callSlot)
	previousID := call.ID
	lease, err := p.vkLeaseForCall(ctx, grant, &account, &call, keep)
	if err != nil || previousID == call.ID {
		return lease, err
	}
	account.setCallState(grant.callSlot, call)
	if err := p.store.save(grant.Account, account); err != nil {
		return bindingLease{}, &vkBindingError{stage: "save", err: err}
	}
	return lease, nil
}

// vkLeaseForCall hands the cookies VK renewed to keep and puts them into account.
func (p *accountBindingProvider) vkLeaseForCall(ctx context.Context, grant bindingGrant, account *maxAccount, callState *vkCallState, keep func(string)) (_ bindingLease, err error) {
	const origin = "https://vk.ru"
	stage := "session"
	defer func() {
		if err != nil {
			err = &vkBindingError{stage: stage, err: err}
		}
	}()
	var lease bindingLease
	token := account.Token
	sessionToken := func(fresh bool) (string, error) {
		token, cookies, err := p.vkSessionToken(ctx, grant.Account, account.Cookies, fresh)
		if cookies != account.Cookies {
			account.Cookies = cookies
			keep(cookies)
		}
		return token, err
	}
	if account.Cookies != "" {
		var err error
		if token, err = sessionToken(false); err != nil {
			return lease, err
		}
	}
	callToken := func() (map[string]json.RawMessage, error) {
		return p.postProviderForm(ctx, p.vkAPI, origin, "messages.getCallToken", url.Values{
			"env": {"production"}, "access_token": {token},
		})
	}
	stage = "call-token"
	reply, err := callToken()
	if err != nil && account.Cookies != "" {
		// The cached session token expired or was revoked: one fresh one from the session.
		if fresh, e := sessionToken(true); e == nil {
			token = fresh
			reply, err = callToken()
		}
	}
	if err != nil {
		if account.Cookies == "" && strings.Contains(strings.ToLower(err.Error()), "another ip address") {
			stage = "token-ip"
			return lease, errors.New("VK: token belongs to another IP, sign in again and import the VK session")
		}
		return lease, err
	}
	stage = "calls-login"
	var authorization struct {
		Token string `json:"token"`
		API   string `json:"api_base_url"`
	}
	if json.Unmarshal(reply["response"], &authorization) != nil ||
		authorization.Token == "" || authorization.Token == token || len(authorization.Token) > 8192 {
		return lease, errors.New("VK: authenticated call authorization missing")
	}
	endpoint := p.calls
	if authorization.API != "" {
		endpoint, err = verifiedVKCallsEndpoint(authorization.API)
		if err != nil {
			return lease, err
		}
	}
	post := func(method string, values url.Values) (map[string]json.RawMessage, error) {
		return p.postProviderCalls(ctx, endpoint, origin, "CGMMEJLGDIHBABABA", method, values)
	}
	data, _ := json.Marshal(map[string]any{
		"auth_token": authorization.Token, "device_id": account.DeviceID,
		"client_type": "SDK_JS", "client_version": "1.1", "version": 3,
	})
	login, err := post("auth.anonymLogin", url.Values{"session_data": {string(data)}, "device_id": {account.DeviceID}})
	if err != nil {
		return lease, err
	}
	var sessionKey string
	if json.Unmarshal(login["session_key"], &sessionKey) != nil || sessionKey == "" {
		return lease, errors.New("VK: no authenticated Calls session")
	}
	newConversation := callState.ID == ""
	conversationID := callState.ID
	if newConversation {
		stage = "start-call"
		id := newCallID()
		payload := `{"is_video":false,"with_join_link":false,"join_by_link":false,"community_user_id":0,"caller_app_id":6287487}`
		call, err := post("vchat.startConversation", url.Values{
			"session_key": {sessionKey}, "conversationId": {id}, "protocolVersion": {"5"},
			"isVideo": {"false"}, "createJoinLink": {"false"}, "payload": {payload},
		})
		if err != nil {
			return lease, err
		}
		for _, field := range []string{"id", "conversationId"} {
			var returned string
			if json.Unmarshal(call[field], &returned) == nil && maxConversationID.MatchString(returned) {
				id = returned
				break
			}
		}
		conversationID = id
	}
	stage = "turn"
	response, err := post("vchat.getConversationParams", url.Values{
		"session_key": {sessionKey}, "conversationId": {conversationID},
	})
	if err != nil {
		return lease, err
	}
	lease = parseCallsTURNParameters(response)
	lease.ExpiresAt = min(time.Now().Add(2*time.Minute).Unix(), grant.ExpiresAt)
	if !validBindingLease(lease, grant) {
		return bindingLease{}, errors.New("VK: unusable TURN parameters")
	}
	callState.ID = conversationID
	return lease, nil
}

func verifiedVKCallsEndpoint(address string) (string, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.User != nil ||
		u.Port() != "" && u.Port() != "443" || u.Fragment != "" || u.RawQuery != "" ||
		u.Path != "" && u.Path != "/" && u.Path != "/fb.do" {
		return "", errors.New("VK: invalid Calls endpoint")
	}
	host := u.Hostname()
	if host != "ok.ru" && host != "okcdn.ru" && !strings.HasSuffix(host, ".ok.ru") && !strings.HasSuffix(host, ".okcdn.ru") {
		return "", errors.New("VK: invalid Calls host")
	}
	return "https://" + host + "/fb.do", nil
}
