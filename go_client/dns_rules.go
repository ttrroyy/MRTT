package main

// AdBlock и отдельный DNS для приложения или домена (только rawtun).
//
// Правила знает приложение. Ядро выделяет из TUN запросы DNS и спрашивает о
// каждом строкой в stdout:
//
//	DNS_ASK|<id>|<адрес>|<порт>|<адрес DNS>|<порт>|<домен>
//
// Ответ приходит в stdin: DNS_ANSWER|<id>|pass, DNS_ANSWER|<id>|block или
// DNS_ANSWER|<id>|dns|<сервер в виде -go-dns>. Включает это команда
// DNS_RULES|<режим>; без неё ядро DNS не трогает.

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	dnsRulesOff    = 0
	dnsRulesShared = 1 // правила одинаковы для всех приложений
	dnsRulesPerApp = 2 // ответы разные для разных приложений

	dnsAskTimeout     = 1500 * time.Millisecond
	dnsRulesResolve   = 6 * time.Second
	dnsRulesInFlight  = 256
	dnsRulesMaxChains = 32
)

// dnsRulesMode переживает переподключение TUN: его ставит приложение.
var dnsRulesMode atomic.Int32

type dnsRules struct {
	output io.Writer
	slots  chan struct{}
	// servers — DNS туннеля. К ним Android сам пробует шифрованный DNS, и
	// удачная проба увела бы запросы мимо правил.
	servers atomic.Pointer[[]netip.Addr]

	mu      sync.Mutex
	nextID  uint64
	pending map[uint64]chan string
	chains  map[string]*dnsChain
}

var tunnelDNSRules = &dnsRules{output: os.Stdout, slots: make(chan struct{}, dnsRulesInFlight),
	pending: make(map[uint64]chan string), chains: make(map[string]*dnsChain)}

func setDNSRulesMode(raw string) {
	mode, err := strconv.Atoi(raw)
	if err != nil || mode < dnsRulesOff || mode > dnsRulesPerApp {
		return
	}
	dnsRulesMode.Store(int32(mode))
}

func (r *dnsRules) setServers(csv string) {
	var servers []netip.Addr
	for value := range strings.SplitSeq(csv, ",") {
		if addr, err := netip.ParseAddr(strings.TrimSpace(value)); err == nil {
			servers = append(servers, addr)
		}
	}
	r.servers.Store(&servers)
	// Прежние соединения шли через прежний туннель.
	r.mu.Lock()
	clear(r.chains)
	r.mu.Unlock()
}

// answer принимает «<id>|<решение>» из stdin.
func (r *dnsRules) answer(line string) {
	rawID, decision, _ := strings.Cut(line, "|")
	id, err := strconv.ParseUint(rawID, 10, 64)
	if err != nil {
		return
	}
	r.mu.Lock()
	ch := r.pending[id]
	delete(r.pending, id)
	r.mu.Unlock()
	if ch != nil {
		ch <- decision
	}
}

func (r *dnsRules) ask(ctx context.Context, q dnsQuestion) string {
	ch := make(chan string, 1)
	r.mu.Lock()
	r.nextID++
	id := r.nextID
	r.pending[id] = ch
	r.mu.Unlock()
	fmt.Fprintf(r.output, "DNS_ASK|%d|%s|%d|%s|%d|%s\n", id, q.from.Addr(), q.from.Port(), q.to.Addr(), q.to.Port(), q.name)
	timer := time.NewTimer(dnsAskTimeout)
	defer timer.Stop()
	select {
	case decision := <-ch:
		return decision
	case <-timer.C:
	case <-ctx.Done():
	}
	r.mu.Lock()
	delete(r.pending, id)
	r.mu.Unlock()
	return "pass"
}

type dnsQuestion struct {
	from, to netip.AddrPort
	name     string
	end      int // конец вопроса в DNS-сообщении
}

// parseDNSQuestion разбирает обычный запрос DNS в пакете IPv4/UDP.
func parseDNSQuestion(p []byte) (q dnsQuestion, ok bool) {
	if len(p) < 28 || p[0] != 0x45 || p[9] != 17 || binary.BigEndian.Uint16(p[6:])&0x3fff != 0 ||
		binary.BigEndian.Uint16(p[22:]) != 53 || int(binary.BigEndian.Uint16(p[2:])) != len(p) ||
		int(binary.BigEndian.Uint16(p[24:])) != len(p)-20 {
		return q, false
	}
	message := p[28:]
	if len(message) < 17 || message[2]&0xf8 != 0 || binary.BigEndian.Uint16(message[4:]) != 1 {
		return q, false
	}
	var name strings.Builder
	at := 12
	for {
		if at >= len(message) {
			return q, false
		}
		size := int(message[at])
		at++
		if size == 0 {
			break
		}
		if size > 63 || at+size > len(message) || name.Len()+size > 253 {
			return q, false
		}
		if name.Len() > 0 {
			name.WriteByte('.')
		}
		for _, c := range message[at : at+size] {
			switch {
			case c >= 'A' && c <= 'Z':
				c += 'a' - 'A'
			case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_':
			default:
				// Разделители протокола и непечатные байты в строку не попадают.
				return q, false
			}
			name.WriteByte(c)
		}
		at += size
	}
	if name.Len() == 0 || at+4 > len(message) {
		return q, false
	}
	q.from = netip.AddrPortFrom(netip.AddrFrom4([4]byte(p[12:16])), binary.BigEndian.Uint16(p[20:]))
	q.to = netip.AddrPortFrom(netip.AddrFrom4([4]byte(p[16:20])), 53)
	q.name, q.end = name.String(), at+4
	return q, true
}

// encryptedDNSProbe — шифрованный DNS (DoT, DoQ, DoH3) к серверу DNS туннеля.
func (r *dnsRules) encryptedDNSProbe(p []byte) bool {
	servers := r.servers.Load()
	if servers == nil || len(p) < 24 || p[0]>>4 != 4 || p[9] != 6 && p[9] != 17 {
		return false
	}
	start := int(p[0]&15) * 4
	if start < 20 || start+4 > len(p) || binary.BigEndian.Uint16(p[6:])&0x1fff != 0 {
		return false
	}
	port := binary.BigEndian.Uint16(p[start+2:])
	if port != 853 && (port != 443 || p[9] != 17) {
		return false
	}
	to := netip.AddrFrom4([4]byte(p[16:20]))
	for _, server := range *servers {
		if server == to {
			return true
		}
	}
	return false
}

// handleDNSRules забирает пакет, если им занялись правила. false — пакет идёт
// обычным путём.
func (d *Dispatcher) handleDNSRules(packet []byte, r *dnsRules) bool {
	if r.encryptedDNSProbe(packet) {
		return true
	}
	q, ok := parseDNSQuestion(packet)
	if !ok {
		return false
	}
	select {
	case r.slots <- struct{}{}:
	default:
		return false
	}
	query := append([]byte(nil), packet...)
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer func() { <-r.slots }()
		decision := r.ask(d.ctx, q)
		if d.ctx.Err() != nil {
			return
		}
		server, own := strings.CutPrefix(decision, "dns|")
		var reply []byte
		switch {
		case decision == "block":
			reply = dnsRefusal(query[28:28+q.end], 3) // NXDOMAIN
		case own:
			ctx, cancel := context.WithTimeout(d.ctx, dnsRulesResolve)
			defer cancel()
			var err error
			if reply, err = r.resolve(ctx, d, server, query[28:]); err != nil {
				if d.ctx.Err() != nil {
					return
				}
				// Общему DNS запрос не отдаём: сервер выбран для него нарочно.
				reply = dnsRefusal(query[28:28+q.end], 2) // SERVFAIL
			}
		default:
			d.dispatchPacket(query)
			return
		}
		if dnsRulesMode.Load() == dnsRulesPerApp {
			clearDNSTTL(reply)
		}
		if _, err := d.tunFile.Write(dnsReplyPacket(query, reply, q.end)); err == nil {
			d.stats.TotalBytesDown.Add(int64(len(reply)))
		}
	}()
	return true
}

func (r *dnsRules) resolve(ctx context.Context, d *Dispatcher, server string, query []byte) ([]byte, error) {
	r.mu.Lock()
	chain := r.chains[server]
	if chain == nil {
		upstreams := buildDNSUpstreams(server, nil)
		if len(upstreams) == 0 {
			r.mu.Unlock()
			return nil, fmt.Errorf("dns: непригодный сервер %q", server)
		}
		chain = newDNSChain(server, upstreams)
		chain.dial = d.dialDNSRules
		if len(r.chains) >= dnsRulesMaxChains {
			clear(r.chains)
		}
		r.chains[server] = chain
		log.Printf("[DNS] Отдельный DNS из правил: %s", upstreams[0])
	}
	r.mu.Unlock()
	return chain.resolve(ctx, query)
}

// dialDNSRules ведёт запросы через туннель, как и остальной трафик приложений.
// Сервер в локальной сети с VPS не виден, к нему ядро обращается напрямую.
func (d *Dispatcher) dialDNSRules(ctx context.Context, network, address string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if addr, err := netip.ParseAddr(host); err == nil && (addr.IsPrivate() || addr.IsLinkLocalUnicast()) {
		return newDoHBootstrapDialer().DialContext(ctx, network, address)
	}
	proxy := d.httpProxy.Load()
	if proxy == nil {
		return nil, fmt.Errorf("dns: туннель ещё не готов")
	}
	return proxy.transport.DialContext(ctx, network, address)
}

// dnsRefusal — ответ без записей на вопрос question (заголовок и сам вопрос).
func dnsRefusal(question []byte, code byte) []byte {
	reply := append([]byte(nil), question...)
	reply[2] = 0x80 | reply[2]&1
	reply[3] = 0x80 | code
	clear(reply[6:12])
	return reply
}

// dnsReplyPacket заворачивает ответ в пакет IPv4/UDP от имени DNS туннеля.
// Не влезающий в MTU ответ отмечается обрезанным: приложение повторит его по TCP.
func dnsReplyPacket(query, reply []byte, questionEnd int) []byte {
	const maxReply = 1200
	if len(reply) > maxReply {
		reply = dnsRefusal(query[28:28+questionEnd], 0)
		reply[2] |= 0x02
	}
	packet := make([]byte, 28+len(reply))
	packet[0], packet[6], packet[8], packet[9] = 0x45, 0x40, 64, 17
	binary.BigEndian.PutUint16(packet[2:], uint16(len(packet)))
	copy(packet[12:16], query[16:20])
	copy(packet[16:20], query[12:16])
	copy(packet[20:22], query[22:24])
	copy(packet[22:24], query[20:22])
	binary.BigEndian.PutUint16(packet[24:], uint16(8+len(reply)))
	copy(packet[28:], reply)
	var sum uint32
	for i := 0; i < 20; i += 2 {
		sum += uint32(binary.BigEndian.Uint16(packet[i:]))
	}
	sum = sum&0xffff + sum>>16
	sum = sum&0xffff + sum>>16
	binary.BigEndian.PutUint16(packet[10:], ^uint16(sum))
	return packet // Нулевая сумма UDP в IPv4 означает «не считалась».
}

// clearDNSTTL обнуляет срок записей. Кэш DNS в Android общий: без этого ответ,
// полученный одним приложением, достался бы и тем, у кого правила другие.
func clearDNSTTL(message []byte) bool {
	if len(message) < 12 || message[2]&0x80 == 0 {
		return false
	}
	skipName := func(at int) int {
		for at < len(message) {
			size := int(message[at])
			switch {
			case size == 0:
				return at + 1
			case size >= 0xc0:
				return at + 2
			}
			at += 1 + size
		}
		return len(message) + 1
	}
	at := 12
	for range binary.BigEndian.Uint16(message[4:]) {
		at = skipName(at) + 4
		if at > len(message) {
			return false
		}
	}
	records := int(binary.BigEndian.Uint16(message[6:])) + int(binary.BigEndian.Uint16(message[8:])) +
		int(binary.BigEndian.Uint16(message[10:]))
	changed := false
	for range records {
		at = skipName(at)
		if at+10 > len(message) {
			break
		}
		// У OPT (41) на этом месте не срок, а флаги.
		if binary.BigEndian.Uint16(message[at:]) != 41 {
			clear(message[at+4 : at+8])
			changed = true
		}
		at += 10 + int(binary.BigEndian.Uint16(message[at+8:]))
	}
	return changed
}

// clearPacketDNSTTL делает то же с ответом DNS, пришедшим из туннеля.
func clearPacketDNSTTL(p []byte) {
	if len(p) < 40 || p[0]>>4 != 4 || p[9] != 17 || binary.BigEndian.Uint16(p[6:])&0x1fff != 0 {
		return
	}
	start := int(p[0]&15) * 4
	if start < 20 || start+20 > len(p) || binary.BigEndian.Uint16(p[start:]) != 53 {
		return
	}
	if clearDNSTTL(p[start+8:]) {
		clear(p[start+6 : start+8])
	}
}
