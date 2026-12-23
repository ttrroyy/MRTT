package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/pion/transport/v4/stdnet"
	"github.com/pion/turn/v5"
)

// Запасной путь за TURN-доступом: тот же запрос привязки идёт не по HTTPS (или
// MDTT), а на порт туннеля внутри WRAP — прямо или через гостевой TURN VK Teams.
// Протокол описан в server/binding_datagram.go.

const (
	// bindingHedgeDelay — сколько ждать обычный путь, прежде чем запускать
	// запасной параллельно с ним.
	bindingHedgeDelay = 10 * time.Second
	// bindingRelayPrefer — сколько после удачи начинать сразу с запасного пути.
	bindingRelayPrefer = 10 * time.Minute
	bindingRelayLimit  = 45 * time.Second
	bindingRepeat      = time.Second
	bindingWaitLimit   = 5 * time.Second
	bindingReplyLimit  = 30 * time.Second
)

var errBindingRelayUnsupported = errors.New("сервер не ответил на запрос через порт туннеля: нужен MRTT новее 2.6")

// bindingRelay — параметры туннеля, по которым строится запасной путь.
type bindingRelay struct {
	tp   *TurnParams
	peer *net.UDPAddr
	// direct разрешает прямой UDP до сервера. При MDTT он выключен: такой
	// профиль нарочно не обращается к адресу VPS напрямую.
	direct bool

	preferUntil time.Time
	skipUntil   time.Time
}

type bindingOutcome struct {
	resp *http.Response
	err  error
}

// request отправляет запрос привязки обычным путём, а если тот молчит или не
// работает — запасным. Вызовы за кредами идут строго по одному (requestSlot),
// поэтому поля bindingRelay не защищены отдельно; отчёты их не трогают.
func (b *turnBinding) request(ctx context.Context, payload bindingWorkerRequest) (*http.Response, error) {
	relay := b.relay
	if payload.Only || relay == nil || time.Now().Before(relay.skipUntil) {
		return b.requestHTTPS(ctx, payload)
	}
	payload.Provider, payload.Peer = b.provider, b.peer
	body, _ := json.Marshal(payload)
	viaRelay := func(ctx context.Context) (*http.Response, error) {
		ctx, cancel := context.WithTimeout(ctx, bindingRelayLimit)
		defer cancel()
		return relay.exchange(ctx, b.grant, body)
	}
	settle := func(resp *http.Response, err error) (*http.Response, error) {
		switch {
		case err == nil:
			relay.preferUntil = time.Now().Add(bindingRelayPrefer)
			log.Printf("[TURN] Ответ сервера привязки получен запасным путём (HTTP %d)", resp.StatusCode)
		case ctx.Err() == nil:
			relay.preferUntil = time.Time{}
			log.Printf("[TURN] Запасной путь к серверу привязки не сработал: %v", err)
			if errors.Is(err, errBindingRelayUnsupported) {
				relay.skipUntil = time.Now().Add(bindingRelayPrefer)
			}
		}
		return resp, err
	}
	if time.Now().Before(relay.preferUntil) {
		if resp, err := settle(viaRelay(ctx)); err == nil || ctx.Err() != nil {
			return resp, err
		}
		return b.requestHTTPS(ctx, payload)
	}

	mainCtx, stopMain := context.WithCancel(ctx)
	mainDone := make(chan bindingOutcome, 1)
	go func() {
		resp, err := b.requestHTTPS(mainCtx, payload)
		mainDone <- bindingOutcome{resp, err}
	}()
	// Тело ответа читается уже после возврата: контекст живёт до его закрытия.
	finish := func(o bindingOutcome) (*http.Response, error) {
		if o.err != nil {
			stopMain()
			return nil, o.err
		}
		o.resp.Body = &cancelBody{ReadCloser: o.resp.Body, cancel: stopMain}
		return o.resp, nil
	}
	hedge := time.NewTimer(bindingHedgeDelay)
	defer hedge.Stop()
	var mainErr error
	select {
	case o := <-mainDone:
		if o.err == nil || ctx.Err() != nil {
			return finish(o)
		}
		stopMain()
		mainErr, mainDone = o.err, nil
	case <-hedge.C:
	}

	relayCtx, stopRelay := context.WithCancel(ctx)
	defer stopRelay()
	relayDone := make(chan bindingOutcome, 1)
	go func() {
		resp, err := viaRelay(relayCtx)
		relayDone <- bindingOutcome{resp, err}
	}()
	for mainDone != nil || relayDone != nil {
		select {
		case o := <-mainDone:
			if o.err == nil {
				return finish(o)
			}
			mainErr, mainDone = o.err, nil
		case o := <-relayDone:
			if resp, err := settle(o.resp, o.err); err == nil {
				stopMain()
				if mainDone != nil {
					go func() {
						if late := <-mainDone; late.resp != nil {
							late.resp.Body.Close()
						}
					}()
				}
				return resp, nil
			}
			relayDone = nil
		}
	}
	stopMain()
	return nil, mainErr
}

type cancelBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelBody) Close() error {
	defer c.cancel()
	return c.ReadCloser.Close()
}

func (r *bindingRelay) exchange(ctx context.Context, grant string, body []byte) (*http.Response, error) {
	if r.direct {
		resp, err := r.exchangeDirect(ctx, grant, body)
		if err == nil || ctx.Err() != nil || errors.Is(err, errBindingRelayUnsupported) {
			return resp, err
		}
		log.Printf("[TURN] Прямой UDP до сервера не прошёл (%v), пробую через VK Teams", err)
	}
	return r.exchangeTeams(ctx, grant, body)
}

func (r *bindingRelay) exchangeDirect(ctx context.Context, grant string, body []byte) (*http.Response, error) {
	socket, err := net.ListenUDP("udp", nil)
	if err != nil {
		return nil, err
	}
	defer socket.Close()
	return r.ask(ctx, socket, grant, body)
}

// exchangeTeams идёт через отдельный гостевой relay: адрес VK обычно открыт и
// там, где недоступен сам VPS. Аккаунт для этого не нужен.
func (r *bindingRelay) exchangeTeams(ctx context.Context, grant string, body []byte) (*http.Response, error) {
	creds, err := fetchTeamsCredentials(ctx, teamsLinkPlaceholder, 0)
	if err != nil {
		return nil, fmt.Errorf("гостевой TURN: %w", err)
	}
	target, err := selectTurnTarget(r.tp, creds.ServerAddrs, 0)
	if err != nil {
		return nil, err
	}
	conn, closer, err := dialTURNConn(ctx, target)
	if err != nil {
		return nil, err
	}
	defer closer.Close()
	family := turn.RequestedAddressFamilyIPv4
	if r.peer.IP.To4() == nil {
		family = turn.RequestedAddressFamilyIPv6
	}
	client, err := turn.NewClient(&turn.ClientConfig{
		STUNServerAddr: target.Addr, TURNServerAddr: target.Addr, Conn: conn, Net: new(stdnet.Net),
		Username: creds.Username, Password: creds.Password,
		RequestedAddressFamily: family, LoggerFactory: &NullLoggerFactory{},
	})
	if err != nil {
		return nil, err
	}
	defer client.Close()
	stop := context.AfterFunc(ctx, func() {
		closer.Close()
		client.Close()
	})
	defer stop()
	if err := client.Listen(); err != nil {
		return nil, err
	}
	relayed, err := client.Allocate()
	if err != nil {
		if isAuthError(err) {
			// Сохранённые креды больше не годятся: следующая попытка возьмёт новые.
			dropTeamsStored(getCacheID(0))
		}
		return nil, fmt.Errorf("гостевой TURN Allocate: %w", err)
	}
	defer relayed.Close()
	return r.ask(ctx, relayed, grant, body)
}

// ask проводит WRAP-рукопожатие и передаёт запрос. Датаграммы теряются, поэтому
// запрос повторяется, пока не соберутся все части ответа.
func (r *bindingRelay) ask(ctx context.Context, packets net.PacketConn, grant string, body []byte) (*http.Response, error) {
	cfg, err := NewObfsConfig(r.tp.ObfsMode)
	if err != nil {
		return nil, err
	}
	state, err := NewObfsState()
	if err != nil {
		return nil, err
	}
	conn := &obfsDirectConn{relay: packets, peer: r.peer, wrapKey: r.tp.WrapKey, cfg: cfg, writeState: state}
	if err := conn.handshakeFreshWrap(ctx); err != nil {
		return nil, fmt.Errorf("WRAP: %w", err)
	}
	encoded, err := json.Marshal(struct {
		Grant string          `json:"grant"`
		Body  json.RawMessage `json:"body"`
	}{grant, body})
	if err != nil {
		return nil, err
	}
	message := append([]byte("BINDING:"), encoded...)
	reply, err := askBindingDatagram(ctx, conn, message)
	if err != nil {
		return nil, err
	}
	var result struct {
		Status int             `json:"status"`
		Stage  string          `json:"stage"`
		Body   json.RawMessage `json:"body"`
	}
	if json.Unmarshal(reply, &result) != nil || result.Status < 200 || result.Status > 599 {
		return nil, errors.New("неверный ответ сервера привязки")
	}
	header := make(http.Header)
	if result.Stage != "" {
		header.Set("MRTT-VK-Stage", result.Stage)
		header.Set("MRTT-MAX-Stage", result.Stage)
	}
	return &http.Response{StatusCode: result.Status, Header: header, Body: io.NopCloser(bytes.NewReader(result.Body))}, nil
}

func askBindingDatagram(ctx context.Context, conn net.Conn, message []byte) ([]byte, error) {
	started := time.Now()
	accepted := false
	var parts [][]byte
	missing := 0
	buf := make([]byte, readBufSize)
	for nextSend := started; ; {
		now := time.Now()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !accepted && now.Sub(started) > bindingWaitLimit {
			return nil, errBindingRelayUnsupported
		}
		if now.Sub(started) > bindingReplyLimit {
			return nil, errors.New("сервер привязки не прислал ответ")
		}
		if !now.Before(nextSend) {
			if _, err := conn.Write(message); err != nil {
				return nil, err
			}
			nextSend = now.Add(bindingRepeat)
		}
		if err := conn.SetReadDeadline(nextSend); err != nil {
			return nil, err
		}
		n, err := conn.Read(buf)
		if err != nil {
			var timeout net.Error
			if errors.As(err, &timeout) && timeout.Timeout() {
				continue
			}
			return nil, err
		}
		text := string(buf[:n])
		if text == "BINDING_WAIT" {
			accepted = true
			continue
		}
		rest, ok := strings.CutPrefix(text, "BINDING_PART:")
		if !ok {
			continue
		}
		position, chunk, ok := strings.Cut(rest, ":")
		var index, count int
		if _, err := fmt.Sscanf(position, "%d/%d", &index, &count); !ok || err != nil ||
			count < 1 || count > 32 || index < 0 || index >= count || parts != nil && len(parts) != count {
			continue
		}
		accepted = true
		if parts == nil {
			parts, missing = make([][]byte, count), count
		}
		if parts[index] == nil {
			parts[index] = []byte(chunk)
			if missing--; missing == 0 {
				return bytes.Join(parts, nil), nil
			}
		}
	}
}
