package main

import (
	"context"
	"crypto/cipher"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/dtls/v3"
	"github.com/pion/dtls/v3/pkg/crypto/selfsign"
	"github.com/pion/logging"
	"github.com/pion/transport/v4/stdnet"
	"github.com/pion/turn/v5"
)

const (
	workerSendBuf      = 128
	sessionReadTimeout = 30 * time.Minute // Increased from 60s to 30min
	readBufSize        = 1600
	socketBufSize      = 625 * 1024
	keepaliveByte      = 0xFF // keepalive marker (DTLS-level или прямой obfs-кадр)
	// keepaliveInterval и режим экрана — в liveness.go.
	// keepaliveMinSize/keepaliveMaxSize: keepalive-пакет теперь не
	// фиксированного размера (было 1 байт постоянно) — случайная длина
	// 25-44 байта имитирует "тишину" OPUS в реальном звонке; постоянный
	// размер через равные интервалы — легко узнаваемый паттерн для DPI.
	keepaliveMinSize = 25
	keepaliveMaxSize = 20 // диапазон добавки к keepaliveMinSize (rand.Intn(20))
)

// obfsDirectConn — net.Conn поверх TURN relay БЕЗ DTLS.
//
// RTP-obfs (ChaCha20-Poly1305/AES-GCM AEAD, obfs.go) уже даёт полноценное
// шифрование+аутентификацию каждого пакета. DTLS поверх него был чистым
// оверхедом: self-signed сертификат с InsecureSkipVerify не добавлял
// реальной защиты, зато удваивал AEAD-обработку на пакет и требовал
// отдельного хендшейка (см. handshakeSem) на каждую из 9 воркер-сессий.
// Используется только когда tp.NoDTLS=true И useWrap=true (иначе тут вообще
// нет шифрования — тогда обязателен DTLS, см. ветку ниже).
type obfsDirectConn struct {
	relay            net.PacketConn
	peer             net.Addr
	wrapKey          []byte
	cfg              *ObfsConfig
	writeState       *ObfsState
	replay           mediaReplay
	sessionIn        cipher.AEAD
	sessionOut       cipher.AEAD
	concealedPadding bool
}

var errDTLSHandshake = errors.New("DTLS handshake failed")

var obfsWirePool = sync.Pool{New: func() any {
	buf := make([]byte, 2048)
	return &buf
}}

func (c *obfsDirectConn) Read(b []byte) (int, error) {
	buf := obfsWirePool.Get().(*[]byte)
	defer obfsWirePool.Put(buf)
	need := len(b) + obfsMaxOverhead
	if cap(*buf) < need {
		*buf = make([]byte, need)
	}
	wire := (*buf)[:need]
	for {
		n, _, err := c.relay.ReadFrom(wire)
		if err != nil {
			return 0, err
		}
		if !obfsIsRTPPacket(wire[:n]) {
			continue
		}
		var m int
		var unwrapErr error
		if c.sessionIn == nil {
			m, unwrapErr = obfsUnwrapPacket(c.wrapKey, wire[:n], b)
		} else {
			m, unwrapErr = openObfsPacketWithPadding(c.sessionIn, wire[:n], b, c.concealedPadding)
		}
		if unwrapErr != nil {
			continue
		}
		if !c.replay.accept(wire[:n], c.writeState, c.cfg.Unified) {
			continue
		}
		return m, nil
	}
}

func (c *obfsDirectConn) Write(b []byte) (int, error) {
	var wrapped []byte
	var err error
	if c.sessionOut == nil {
		wrapped, err = obfsWrapPacket(c.wrapKey, b, c.cfg, c.writeState)
	} else {
		buf := obfsWirePool.Get().(*[]byte)
		defer obfsWirePool.Put(buf)
		wrapped, err = sealObfsPacketTo(c.sessionOut, b, c.cfg, c.writeState, *buf, c.concealedPadding)
	}
	if err != nil {
		return 0, err
	}
	if _, err := c.relay.WriteTo(wrapped, c.peer); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (c *obfsDirectConn) Close() error                       { return nil }
func (c *obfsDirectConn) LocalAddr() net.Addr                { return c.relay.LocalAddr() }
func (c *obfsDirectConn) RemoteAddr() net.Addr               { return c.peer }
func (c *obfsDirectConn) SetDeadline(t time.Time) error      { return c.relay.SetDeadline(t) }
func (c *obfsDirectConn) SetReadDeadline(t time.Time) error  { return c.relay.SetReadDeadline(t) }
func (c *obfsDirectConn) SetWriteDeadline(t time.Time) error { return c.relay.SetWriteDeadline(t) }

// handshakeSem ограничивает одновременные DTLS-рукопожатия. Было 3: на
// 18+ потоках рукопожатия шли тройками, а одно зависшее держало слот до
// таймаута. Рукопожатие — несколько пакетов через VK и одна ECDSA-подпись,
// так что 16 параллельно не нагружают даже слабый телефон.
var handshakeSem = make(chan struct{}, 16)

// dtlsHandshakeTimeout — сколько ждать рукопожатие. Через VK оно занимает
// доли секунды; если за 20 с (с повтором полётов каждые 0,5 с) не прошло —
// дальше ждать бесполезно, лучше переподключить поток. Было 50 с.
const dtlsHandshakeTimeout = 20 * time.Second

// dtlsFlightInterval — как часто DTLS повторяет потерянный полёт
// (по умолчанию в pion 1 с).
const dtlsFlightInterval = 500 * time.Millisecond

// NullLoggerFactory подавляет логи pion
type NullLoggerFactory struct{}

func (n *NullLoggerFactory) NewLogger(_ string) logging.LeveledLogger { return &NullLogger{} }

type NullLogger struct{}

func (n *NullLogger) Trace(_ string)                    {}
func (n *NullLogger) Tracef(_ string, _ ...interface{}) {}
func (n *NullLogger) Debug(_ string)                    {}
func (n *NullLogger) Debugf(_ string, _ ...interface{}) {}
func (n *NullLogger) Info(_ string)                     {}
func (n *NullLogger) Infof(_ string, _ ...interface{})  {}
func (n *NullLogger) Warn(_ string)                     {}
func (n *NullLogger) Warnf(_ string, _ ...interface{})  {}
func (n *NullLogger) Error(_ string)                    {}
func (n *NullLogger) Errorf(_ string, _ ...interface{}) {}

func RunSession(
	ctx context.Context,
	tp *TurnParams,
	peer *net.UDPAddr,
	d *Dispatcher,
	localPort string,
	getConfig bool,
	configCh chan<- string,
	sessionID, turnAttempt int,
	creds *Credentials,
	deviceID, password string,
	stats *Stats,
	allocateGate <-chan time.Time,
	onConfigDone func(bool),
) (bool, error) {
	var sessionWg, relayWg sync.WaitGroup
	defer sessionWg.Wait()
	defer relayWg.Wait()
	configDelivered := false
	var firstWrapUp uint32
	var firstWrapDown uint32
	var firstWireWrite uint32
	var firstWireRead uint32

	target, err := selectTurnTarget(tp, creds.TurnURLs, sessionID+turnAttempt)
	if err != nil {
		return false, err
	}
	turnAddr := target.Addr

	turnConn, turnConnCloser, err := dialTURNConn(ctx, target)
	if err != nil {
		return false, err
	}
	defer turnConnCloser.Close()

	log.Printf("[СЕССИЯ #%d] TURN %s (%s)", sessionID, strings.ToUpper(target.Transport), turnAddr)

	// RequestedAddressFamily
	var addrFamily turn.RequestedAddressFamily
	if peer.IP.To4() != nil {
		addrFamily = turn.RequestedAddressFamilyIPv4
	} else {
		addrFamily = turn.RequestedAddressFamilyIPv6
	}

	// Pion's default stdnet.NewNet enumerates network interfaces through
	// NETLINK_ROUTE. Some Huawei/Honor ROMs deny that operation to apps.
	// The zero-value stdnet.Net provides everything this UDP client uses
	// without performing the unnecessary interface enumeration.
	tc, err := turn.NewClient(&turn.ClientConfig{
		STUNServerAddr:         turnAddr,
		TURNServerAddr:         turnAddr,
		Conn:                   turnConn,
		Net:                    new(stdnet.Net),
		Username:               creds.User,
		Password:               creds.Pass,
		RequestedAddressFamily: addrFamily,
		LoggerFactory:          &NullLoggerFactory{},
	})
	if err != nil {
		return false, fmt.Errorf("TURN клиент: %w", err)
	}
	defer tc.Close()
	stopAllocation := context.AfterFunc(ctx, func() {
		turnConnCloser.Close()
		tc.Close()
	})
	defer stopAllocation()

	if err = tc.Listen(); err != nil {
		return false, fmt.Errorf("TURN Listen: %w", err)
	}

	// Глобальный rate-limit на сам момент TURN Allocate (не только на старт
	// горутины воркера, см. workerDelay в group.go) — не более одной новой
	// TURN-аллокации за тик по всей группе, независимо от того, сколько
	// воркеров сейчас готовы её сделать. Без этого стаггеринг старта не
	// спасает: на нестабильной сети (ретраи/задержки Allocate) несколько
	// воркеров всё равно накладываются друг на друга и вместе выжигают
	// VK-квоту (error 486) быстрее, чем должны. Тот же приём использует
	// free-turn-proxy (internal/proxy/udprelay/loop.go, общий 200ms-тикер).
	if allocateGate != nil {
		select {
		case <-allocateGate:
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}

	relay, err := tc.Allocate()
	stopAllocation()
	if ctx.Err() != nil {
		if relay != nil {
			relay.Close()
		}
		return false, ctx.Err()
	}
	if err != nil {
		if isAuthError(err) {
			handleAuthError(creds.CacheStreamID)
		}
		errStr := err.Error()
		if strings.Contains(errStr, "Quota") || hasErrorCode(errStr, "486") {
			return false, fmt.Errorf("TURN квота: %w", err)
		}
		return false, fmt.Errorf("TURN Allocate: %w", err)
	}
	defer relay.Close()

	// Reset error count on successful allocation
	getStreamCache(creds.CacheStreamID).errorCount.Store(0)

	log.Printf("[СЕССИЯ #%d] Relay: %s", sessionID, relay.LocalAddr())

	sessCtx, sessCancel := context.WithCancel(ctx)
	defer sessCancel()

	// Keepalive goroutine (TURN binding request)
	sessionWg.Add(1)
	go func() {
		defer sessionWg.Done()
		t := time.NewTicker(10 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-sessCtx.Done():
				return
			case <-t.C:
				tc.SendBindingRequest()
			}
		}
	}()

	useWrap := len(tp.WrapKey) == wrapKeyLen

	var activeConn net.Conn

	if useWrap && (tp.NoDTLS || tp.NativeSRTP == "wrap" || tp.RawMode && tp.NativeSRTP == "") {
		// ─── Прямой режим: RTP-obfs AEAD прямо поверх TURN relay, без DTLS ───
		obfsCfg, obfsErr := NewObfsConfig(tp.ObfsMode)
		if obfsErr != nil {
			return false, fmt.Errorf("RTP-obfs config: %w", obfsErr)
		}
		obfsWriteState, obfsErr := NewObfsState()
		if obfsErr != nil {
			return false, fmt.Errorf("RTP-obfs state: %w", obfsErr)
		}
		wrapped := &obfsDirectConn{
			relay:      relay,
			peer:       peer,
			wrapKey:    tp.WrapKey,
			cfg:        obfsCfg,
			writeState: obfsWriteState,
		}
		if err := wrapped.handshakeFreshWrap(sessCtx); err != nil {
			return false, fmt.Errorf("WRAP: %w", err)
		}
		activeConn = wrapped
		log.Printf("[ВОРКЕР #%d] [ПРЯМОЙ] Без DTLS, только RTP-obfs AEAD ✓", sessionID)
	} else {
		// ─── Классический режим: DTLS поверх RTP-obfs (обратная совместимость) ───
		pipeA, pipeB := dtlsPipe()
		defer pipeA.Close()
		defer pipeB.Close()

		var dtlsObfsCfg *ObfsConfig
		var obfsWriteState *ObfsState
		if useWrap {
			dtlsObfsCfg, err = NewObfsConfig(tp.ObfsMode)
			if err != nil {
				return false, fmt.Errorf("RTP-obfs config: %w", err)
			}
			obfsWriteState, err = NewObfsState()
			if err != nil {
				return false, fmt.Errorf("RTP-obfs state: %w", err)
			}
		}

		relayWg.Add(2)
		// Keep the DTLS bridge alive through the RAW disconnect handshake.
		defer func() {
			_ = pipeA.Close()
			_ = relay.SetReadDeadline(time.Now())
		}()

		// relay → pipeA (UNWRAP: strip RTP header + decrypt)
		go func() {
			defer relayWg.Done()
			defer sessCancel()
			// Max incoming: RTP header (12) + AEAD tag (16) + padding.
			readBufLen := readBufSize + obfsMaxOverhead
			buf := make([]byte, readBufLen)
			plain := make([]byte, readBufSize)
			var replay mediaReplay
			for {
				n, _, readErr := relay.ReadFrom(buf)
				if readErr != nil {
					return
				}
				payload := buf[:n]
				if useWrap {
					if !obfsIsRTPPacket(payload) {
						log.Printf("[СЕССИЯ #%d] OBFS unwrap: unexpected packet (n=%d)", sessionID, n)
						continue
					}
					m, wrapErr := obfsUnwrapPacket(tp.WrapKey, payload, plain)
					if wrapErr != nil {
						log.Printf("[СЕССИЯ #%d] OBFS unwrap: %v (n=%d)", sessionID, wrapErr, n)
						continue
					}
					if !replay.accept(payload, obfsWriteState, dtlsObfsCfg.Unified) {
						continue
					}
					payload = plain[:m]
				}
				if atomic.CompareAndSwapUint32(&firstWrapUp, 0, 1) {
					log.Printf("[СЕССИЯ #%d] [ДЕБАГ] Успешно расшифрован/получен ПЕРВЫЙ пакет от TURN Relay (%d байт)", sessionID, len(payload))
				}
				if _, writeErr := pipeA.WriteTo(payload, peer); writeErr != nil {
					return
				}
			}
		}()

		// pipeA → relay (WRAP: add RTP header + encrypt)
		go func() {
			defer relayWg.Done()
			// Nobody reads the queue after this; a full one would hold the
			// DTLS close_notify forever.
			defer pipeA.Close()
			defer sessCancel()
			b := make([]byte, readBufSize)
			wire := make([]byte, readBufSize+obfsMaxOverhead)
			for {
				n, _, readErr := pipeA.ReadFrom(b)
				if readErr != nil {
					return
				}
				out := b[:n]
				if useWrap {
					if dtlsObfsCfg != nil && obfsWriteState != nil {
						wrapped, wrapErr := obfsWrapPacketTo(tp.WrapKey, out, dtlsObfsCfg, obfsWriteState, wire)
						if wrapErr != nil {
							log.Printf("[СЕССИЯ #%d] OBFS wrap: %v", sessionID, wrapErr)
							return
						}
						out = wrapped
					}
				}
				if atomic.CompareAndSwapUint32(&firstWrapDown, 0, 1) {
					log.Printf("[СЕССИЯ #%d] [ДЕБАГ] Успешно зашифрован/отправлен ПЕРВЫЙ пакет на TURN Relay (%d байт)", sessionID, len(out))
				}
				if _, writeErr := relay.WriteTo(out, peer); writeErr != nil {
					return
				}
			}
		}()

		// DTLS с поддержкой Connection ID (без SNI)
		cert, err := selfsign.GenerateSelfSigned()
		if err != nil {
			return false, fmt.Errorf("генерация сертификата: %w", err)
		}

		// Acquire handshake semaphore
		select {
		case handshakeSem <- struct{}{}:
		case <-sessCtx.Done():
			return false, sessCtx.Err()
		}

		dtlsCfg := &dtls.Config{
			Certificates:          []tls.Certificate{cert},
			InsecureSkipVerify:    true,
			ExtendedMasterSecret:  dtls.RequireExtendedMasterSecret,
			CipherSuites:          []dtls.CipherSuiteID{dtls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256},
			ConnectionIDGenerator: dtls.OnlySendCIDGenerator(),
			MTU:                   1100,
			FlightInterval:        dtlsFlightInterval,
			// The default window of 64 drops packets that a relay delivers late.
			ReplayProtectionWindow: 1024,
			// No ServerName (SNI) — less detectable by DPI
		}

		dtlsConn, err := dtls.Client(pipeB, peer, dtlsCfg)
		if err != nil {
			<-handshakeSem
			return false, fmt.Errorf("DTLS клиент: %w", err)
		}

		hctx, hcancel := context.WithTimeout(sessCtx, dtlsHandshakeTimeout)
		log.Printf("[ВОРКЕР #%d] [DTLS] Рукопожатие (Handshake)...", sessionID)
		err = dtlsConn.HandshakeContext(hctx)
		hcancel()
		<-handshakeSem // RELEASE SEMAPHORE IMMEDIATELY AFTER HANDSHAKE

		if err != nil {
			dtlsConn.Close()
			if useWrap {
				errStr := strings.ToLower(err.Error())
				if strings.Contains(errStr, "deadline") || strings.Contains(errStr, "timeout") {
					return false, fmt.Errorf("WRAP_AUTH_TIMEOUT: DTLS timeout, пароль/WRAP не подтверждён: %w", errDTLSHandshake)
				}
			}
			return false, fmt.Errorf("DTLS хендшейк: %w: %w", errDTLSHandshake, err)
		}
		log.Printf("[ВОРКЕР #%d] [DTLS] Соединение установлено ✓", sessionID)
		activeConn = dtlsConn
	}
	defer activeConn.Close()

	deadlineApplied := make(chan struct{})
	stopConn := context.AfterFunc(sessCtx, func() {
		_ = activeConn.SetDeadline(time.Now())
		close(deadlineApplied)
	})
	defer stopConn()

	// Запрос конфига
	if tp.RawMode {
		// GETCONF_RAW also acknowledges authorization on servers predating
		// this client. Each worker waits for it before entering the dispatcher.
		wantsRouting := getConfig && configCh != nil && tp.NativeSRTP != ""
		ip, dnsCSV, mtu, rule, err := requestRawConfig(activeConn, deviceID, password, wantsRouting)
		if err != nil {
			// Сервер мог принять воркер, а потерялся только ответ: без прощания он
			// слал бы в этот поток часть трафика, пока не заметит тишину.
			var timeout net.Error
			if errors.As(err, &timeout) && timeout.Timeout() {
				if !stopConn() {
					<-deadlineApplied
				}
				closeRawWorker(activeConn, deviceID)
			}
			return false, err
		}
		if ip == "" {
			return false, errors.New("сервер ещё не подтвердил RAW-конфиг")
		}
		if getConfig && configCh != nil {
			conf := fmt.Sprintf("RAWCONF:%s|%s|%d", ip, dnsCSV, mtu)
			if rule != "" {
				conf += "|" + rule
			}
			select {
			case configCh <- conf:
				log.Printf("[ВОРКЕР #%d] RAW-конфиг получен (ip=%s)", sessionID, ip)
			default:
				log.Printf("[ВОРКЕР #%d] RAW-конфиг уже был доставлен другим воркером", sessionID)
			}
			configDelivered = true
		}
	} else if getConfig && configCh != nil {
		conf, confErr := RequestConfig(activeConn, localPort, deviceID, password)
		if confErr != nil {
			errStr := confErr.Error()
			if strings.Contains(errStr, "FATAL_AUTH") {
				return false, confErr
			}
			log.Printf("[ВОРКЕР #%d] Ошибка конфига: %v", sessionID, confErr)
		} else if conf != "" {
			select {
			case configCh <- conf:
				configDelivered = true
				log.Printf("[ВОРКЕР #%d] Конфиг получен", sessionID)
			default:
				configDelivered = true
				log.Printf("[ВОРКЕР #%d] Конфиг уже был доставлен другим воркером", sessionID)
			}
		} else {
			log.Printf("[ВОРКЕР #%d] Сервер ещё не выдал конфиг, повторим позже", sessionID)
		}
	} else {
		if authErr := SendAuth(activeConn, deviceID, password); authErr != nil {
			log.Printf("[ВОРКЕР #%d] Ошибка авторизации: %v", sessionID, authErr)
		}
	}

	if onConfigDone != nil {
		onConfigDone(configDelivered)
	}
	log.Printf("[ВОРКЕР #%d] [READY] Туннель готов к работе ✓", sessionID)

	// Регистрация в диспетчере
	slot := &WorkerSlot{
		ID:     sessionID,
		SendCh: make(chan []byte, workerSendBuf),
		PrioCh: make(chan []byte, prioBuf),
	}
	d.Register(slot)
	stats.ActiveConnections.Add(1)
	defer stats.ActiveConnections.Add(-1)

	// Proxy activeConn ↔ Dispatcher
	var proxyWg sync.WaitGroup
	proxyWg.Add(3) // +1 for keepalive goroutine
	sessionErrCh := make(chan error, 1)

	// Keepalive: prevents TURN allocation timeout and idle disconnect.
	// Пакет не пишется напрямую в activeConn (это была бы вторая горутина,
	// конкурирующая за conn с основным Writer'ом ниже) — кладётся в
	// slot.PrioCh неблокирующе, тем же путём, что и мелкие ACK-пакеты, и
	// уходит через единственную writer-горутину.
	liveness := newSessionLiveness(time.Now())
	go func() {
		defer proxyWg.Done()
		t := time.NewTicker(livenessTick)
		defer t.Stop()

		didBytes := make([]byte, 16)
		copy(didBytes, deviceID)
		planner := newLivenessPlanner(liveness, time.Now())

		for {
			select {
			case <-sessCtx.Done():
				return
			case now := <-t.C:
				st := planner.step(now, lowPowerMode.Load())
				slot.suspect.Store(st.suspect)
				if st.dead {
					log.Printf("[ВОРКЕР #%d] Сервер не отвечает %d с — поток мёртв, переподключаем", sessionID, int(st.silent.Seconds()))
					select {
					case sessionErrCh <- fmt.Errorf("поток не отвечает %d с", int(st.silent.Seconds())):
					default:
					}
					sessCancel()
					return
				}
				if !st.sendKeepalive {
					continue
				}
				size := keepaliveMinSize + rand.Intn(keepaliveMaxSize)
				pkt := getPktBuf(size)
				pkt[0] = keepaliveByte
				copy(pkt[1:17], didBytes)
				for i := 17; i < size; i++ {
					pkt[i] = keepaliveByte
				}
				select {
				case slot.PrioCh <- pkt:
				default:
					putPktBuf(pkt)
				}
			}
		}
	}()

	// Writer: dispatcher → activeConn. PrioCh (мелкие пакеты/ACK) всегда
	// проверяется первым, минуя SendCh с обычными данными — иначе ACK может
	// простоять в очереди за большим chunk'ом данных.
	go func() {
		defer proxyWg.Done()
		defer sessCancel()
		defer func() {
			for {
				select {
				case p := <-slot.PrioCh:
					putPktBuf(p)
				default:
					goto drainSend
				}
			}
		drainSend:
			for {
				select {
				case p := <-slot.SendCh:
					putPktBuf(p)
				default:
					return
				}
			}
		}()
		for {
			var pkt []byte
			var ok bool
			select {
			case pkt, ok = <-slot.PrioCh:
			default:
				select {
				case <-sessCtx.Done():
					return
				case pkt, ok = <-slot.PrioCh:
				case pkt, ok = <-slot.SendCh:
				}
			}
			if !ok {
				return
			}
			// 3с, не sessionReadTimeout (30 мин). Запись пишет в
			// UDP-сокет к TURN relay, а не читает долгоживущее соединение;
			// 30-минутный дедлайн означал, что зависшая запись (переполненный
			// сокет-буфер ОС, плохая сеть) держала бы Writer колом полчаса,
			// пока очередь SendCh/PrioCh этого воркера копится и/или дропается
			// диспетчером выше (см. readLoop в dispatcher.go).
			if sessCtx.Err() != nil {
				putPktBuf(pkt)
				return
			}
			_ = activeConn.SetWriteDeadline(time.Now().Add(3 * time.Second))
			if atomic.CompareAndSwapUint32(&firstWireWrite, 0, 1) {
				log.Printf("[ВОРКЕР #%d] [ДЕБАГ] Отправлен ПЕРВЫЙ пакет в соединение (%d байт)", sessionID, len(pkt))
			}
			_, writeErr := activeConn.Write(pkt)
			putPktBuf(pkt)
			if writeErr != nil {
				log.Printf("[ВОРКЕР #%d] Ошибка Writer: %v", sessionID, writeErr)
				select {
				case sessionErrCh <- fmt.Errorf("transport writer: %w", writeErr):
				default:
				}
				return
			}
		}
	}()

	// Reader: activeConn → dispatcher
	go func() {
		defer proxyWg.Done()
		defer sessCancel()
		b := make([]byte, 2000)
		for {
			_ = activeConn.SetReadDeadline(time.Now().Add(sessionReadTimeout))
			if sessCtx.Err() != nil {
				return
			}
			n, readErr := activeConn.Read(b)
			if readErr != nil {
				if sessCtx.Err() != nil {
					return
				}
				if ne, ok := readErr.(net.Error); ok && ne.Timeout() {
					continue
				}
				log.Printf("[ВОРКЕР #%d] Ошибка Reader: %v", sessionID, readErr)
				select {
				case sessionErrCh <- fmt.Errorf("transport reader: %w", readErr):
				default:
				}
				return
			}

			// Ответ сервера на keepalive — пульс для проверки живости.
			if n == 1 && b[0] == keepaliveByte {
				liveness.notePong(time.Now())
				slot.suspect.Store(false)
				continue
			}
			if tp.RawMode && (n < 20 || b[0]>>4 != 4) {
				continue
			}
			liveness.noteRx(time.Now())
			if slot.suspect.Load() {
				slot.suspect.Store(false)
			}

			if atomic.CompareAndSwapUint32(&firstWireRead, 0, 1) {
				log.Printf("[ВОРКЕР #%d] [ДЕБАГ] Получен ПЕРВЫЙ пакет из соединения (%d байт)", sessionID, n)
			}

			pkt := getPktBuf(n)
			copy(pkt, b[:n])
			select {
			case d.ReturnCh <- pkt:
			case <-sessCtx.Done():
				putPktBuf(pkt)
				return
			default:
				// ReturnCh полон — пакет дропается, но эта горутина не
				// блокируется. Раньше здесь не было default: если writeLoop
				// не успевал разгружать ReturnCh (например TUN.Write тормозит
				// на конкретном устройстве), Reader вставал колом на этом
				// select и переставал читать activeConn.Read() вообще — то
				// есть новые пакеты от сервера (включая реальные ответы на
				// пользовательский трафик) переставали вычитываться из
				// UDP-сокета ОС и терялись там, а не здесь. Один раз
				// заполнившийся канал убивал весь дальнейший приём для этого
				// воркера — select должен быть неблокирующим.
				putPktBuf(pkt)
			}
		}
	}()

	// Closing the relay below takes up to a second: a worker that has ended must
	// not collect packets that nobody will send.
	<-sessCtx.Done()
	d.Unregister(slot)
	proxyWg.Wait()
	if !stopConn() {
		<-deadlineApplied
	}
	if tp.RawMode {
		closeRawWorker(activeConn, deviceID)
	}
	sessCancel()
	// Pion releases the allocation by sending a zero-lifetime TURN Refresh.
	// It must run before closing the socket used to send that request.
	_ = turnConn.SetWriteDeadline(time.Now().Add(500 * time.Millisecond))
	_ = relay.Close()
	turnConnCloser.Close()
	tc.Close()
	log.Printf("[СЕССИЯ #%d] Завершена", sessionID)
	select {
	case sessionErr := <-sessionErrCh:
		return configDelivered, sessionErr
	default:
	}
	return configDelivered, nil
}

// closeRawWorker прощается с сервером. Пакет может потеряться, поэтому без ответа
// он уходит до трёх раз.
func closeRawWorker(conn net.Conn, deviceID string) {
	var reply [1600]byte
	for range 3 {
		_ = conn.SetDeadline(time.Now().Add(150 * time.Millisecond))
		if _, err := conn.Write([]byte("DISCONNECT_RAW:" + deviceID)); err != nil {
			return
		}
		// A new server acknowledges the request; an old DTLS server closes the
		// connection. Wait briefly so the bridge can send the queued packet.
		for {
			n, err := conn.Read(reply[:])
			if err == nil && string(reply[:n]) != "RAW_DISCONNECTED" {
				continue
			}
			var timeout net.Error
			if err == nil || !errors.As(err, &timeout) || !timeout.Timeout() {
				return
			}
			break
		}
	}
}

func RunPing(
	ctx context.Context,
	tp *TurnParams,
	peer *net.UDPAddr,
	creds *Credentials,
) (int64, error) {
	if len(creds.TurnURLs) == 0 {
		return 0, errors.New("нет TURN URL в учетных данных")
	}
	var lastErr error
	for index := range creds.TurnURLs {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		attemptCtx := ctx
		cancel := func() {}
		if deadline, ok := ctx.Deadline(); ok && index+1 < len(creds.TurnURLs) {
			attemptCtx, cancel = context.WithTimeout(ctx, time.Until(deadline)/time.Duration(len(creds.TurnURLs)-index))
		}
		rtt, err := runPingAt(attemptCtx, tp, peer, creds, index)
		cancel()
		if err == nil || isAuthError(err) || isQuotaErr(err) {
			return rtt, err
		}
		lastErr = err
	}
	return 0, lastErr
}

func runPingAt(ctx context.Context, tp *TurnParams, peer *net.UDPAddr, creds *Credentials, index int) (int64, error) {
	startPing := time.Now()

	target, err := selectTurnTarget(tp, creds.TurnURLs, index)
	if err != nil {
		return 0, err
	}
	turnAddr := target.Addr

	turnConn, turnConnCloser, err := dialTURNConn(ctx, target)
	if err != nil {
		return 0, err
	}
	defer turnConnCloser.Close()

	var addrFamily turn.RequestedAddressFamily
	if peer.IP.To4() != nil {
		addrFamily = turn.RequestedAddressFamilyIPv4
	} else {
		addrFamily = turn.RequestedAddressFamilyIPv6
	}

	tc, err := turn.NewClient(&turn.ClientConfig{
		STUNServerAddr:         turnAddr,
		TURNServerAddr:         turnAddr,
		Conn:                   turnConn,
		Net:                    new(stdnet.Net),
		Username:               creds.User,
		Password:               creds.Pass,
		RequestedAddressFamily: addrFamily,
		LoggerFactory:          &NullLoggerFactory{},
	})
	if err != nil {
		return 0, err
	}
	defer tc.Close()
	stop := context.AfterFunc(ctx, func() {
		turnConnCloser.Close()
		tc.Close()
	})
	defer stop()

	if err = tc.Listen(); err != nil {
		return 0, err
	}

	relay, err := tc.Allocate()
	if err != nil {
		return 0, err
	}
	defer relay.Close()

	if tp.NativeSRTP == "wrap" {
		cfg, err := NewObfsConfig(tp.ObfsMode)
		if err != nil {
			return 0, err
		}
		state, err := NewObfsState()
		if err != nil {
			return 0, err
		}
		conn := &obfsDirectConn{relay: relay, peer: peer, wrapKey: tp.WrapKey, cfg: cfg, writeState: state}
		if err := conn.handshakeFreshWrap(ctx); err != nil {
			return 0, err
		}
		if err := pingNative(conn); err != nil {
			return 0, err
		}
		return time.Since(startPing).Milliseconds(), nil
	}

	pipeA, pipeB := dtlsPipe()
	defer pipeA.Close()
	defer pipeB.Close()

	sessCtx, sessCancel := context.WithCancel(ctx)
	defer sessCancel()

	var relayWg sync.WaitGroup
	relayWg.Add(2)

	useWrap := len(tp.WrapKey) == wrapKeyLen
	var obfsCfg *ObfsConfig
	var obfsWriteState *ObfsState
	if useWrap {
		obfsCfg, err = NewObfsConfig(tp.ObfsMode)
		if err != nil {
			return 0, fmt.Errorf("RTP-obfs config: %w", err)
		}
		obfsWriteState, err = NewObfsState()
		if err != nil {
			return 0, fmt.Errorf("RTP-obfs state: %w", err)
		}
	}

	// relay → pipeA
	go func() {
		defer relayWg.Done()
		defer sessCancel()
		buf := make([]byte, readBufSize+obfsMaxOverhead)
		plain := make([]byte, readBufSize)
		var replay mediaReplay
		for {
			n, _, err := relay.ReadFrom(buf)
			if err != nil {
				return
			}
			payload := buf[:n]
			if useWrap {
				if !obfsIsRTPPacket(payload) {
					continue
				}
				m, err := obfsUnwrapPacket(tp.WrapKey, payload, plain)
				if err != nil {
					continue
				}
				if !replay.accept(payload, obfsWriteState, obfsCfg.Unified) {
					continue
				}
				payload = plain[:m]
			}
			_, _ = pipeA.WriteTo(payload, peer)
		}
	}()

	// pipeA → relay
	go func() {
		defer relayWg.Done()
		defer pipeA.Close()
		defer sessCancel()
		b := make([]byte, readBufSize)
		wire := make([]byte, readBufSize+obfsMaxOverhead)
		for {
			n, _, err := pipeA.ReadFrom(b)
			if err != nil {
				return
			}
			out := b[:n]
			if useWrap {
				wrapped, err := obfsWrapPacketTo(tp.WrapKey, out, obfsCfg, obfsWriteState, wire)
				if err != nil {
					return
				}
				out = wrapped
			}
			_, _ = relay.WriteTo(out, peer)
		}
	}()

	cert, err := selfsign.GenerateSelfSigned()
	if err != nil {
		return 0, err
	}

	dtlsCfg := &dtls.Config{
		Certificates:          []tls.Certificate{cert},
		InsecureSkipVerify:    true,
		ExtendedMasterSecret:  dtls.RequireExtendedMasterSecret,
		CipherSuites:          []dtls.CipherSuiteID{dtls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256},
		ConnectionIDGenerator: dtls.OnlySendCIDGenerator(),
		MTU:                   1100,
		FlightInterval:        dtlsFlightInterval,
		// The default window of 64 drops packets that a relay delivers late.
		ReplayProtectionWindow: 1024,
	}

	dtlsConn, err := dtls.Client(pipeB, peer, dtlsCfg)
	if err != nil {
		return 0, err
	}
	defer dtlsConn.Close()

	hctx, hcancel := context.WithTimeout(sessCtx, 15*time.Second)
	defer hcancel()

	err = dtlsConn.HandshakeContext(hctx)
	if err != nil {
		return 0, err
	}
	if tp.NativeSRTP != "" {
		if err := pingNative(dtlsConn); err != nil {
			return 0, err
		}
	}

	rtt := time.Since(startPing).Milliseconds()
	// Handshake completes -> we have a successful round trip!
	return rtt, nil
}

func pingNative(conn net.Conn) error {
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	if _, err := conn.Write([]byte("PING")); err != nil {
		return err
	}
	var buffer [64]byte
	n, err := conn.Read(buffer[:])
	if err != nil {
		return err
	}
	if string(buffer[:n]) != "PONG" {
		return errors.New("invalid MRTT ping response")
	}
	return nil
}
