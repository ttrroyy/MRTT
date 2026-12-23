package main

import (
	"net"
	"sync"
	"time"
)

var credentialConnections = struct {
	sync.Mutex
	items map[string]map[net.Conn]string
}{items: make(map[string]map[net.Conn]string)}

func trackCredentialConnection(password, deviceID string, conn net.Conn) func() {
	ownerID := wrapKeyID(password)
	credentialConnections.Lock()
	connections := credentialConnections.items[ownerID]
	if connections == nil {
		connections = make(map[net.Conn]string)
		credentialConnections.items[ownerID] = connections
	}
	connections[conn] = deviceID
	credentialConnections.Unlock()
	return func() {
		credentialConnections.Lock()
		current := credentialConnections.items[ownerID]
		delete(current, conn)
		if len(current) == 0 {
			delete(credentialConnections.items, ownerID)
		}
		credentialConnections.Unlock()
	}
}

func disconnectCredentialConnections(password string) {
	disconnectCredentialDeviceConnections(password, "")
}

func disconnectCredentialDeviceConnections(password, deviceID string) {
	ownerID := wrapKeyID(password)
	credentialConnections.Lock()
	connections := credentialConnections.items[ownerID]
	list := make([]net.Conn, 0, len(connections))
	for conn, activeDeviceID := range connections {
		if deviceID != "" && activeDeviceID != deviceID {
			continue
		}
		list = append(list, conn)
		delete(connections, conn)
	}
	if len(connections) == 0 {
		delete(credentialConnections.items, ownerID)
	}
	credentialConnections.Unlock()
	for _, conn := range list {
		conn.Close()
	}
}

// ==================== Обработка соединений ====================

// directConn — net.Conn поверх уже обфусцированного (RTP-obfs AEAD) UDP-потока
// от wrapPacketListener, без DTLS. Используется для клиентов go_client -notls.
type directConn struct {
	pc   net.PacketConn
	addr net.Addr
}

func (c *directConn) Read(b []byte) (int, error) {
	// Битые и повторные пакеты пропускает сам wrapPacketConn.ReadFrom, поэтому
	// любая ошибка здесь — это сбой или закрытие соединения. Закрытое pion
	// udp.Conn отвечает io.EOF (не net.Error) сразу, и повтор чтения занимал
	// целое ядро, пока не истекал idleTimeout.
	n, _, err := c.pc.ReadFrom(b)
	return n, err
}
func (c *directConn) Write(b []byte) (int, error)        { return c.pc.WriteTo(b, c.addr) }
func (c *directConn) Close() error                       { return c.pc.Close() }
func (c *directConn) LocalAddr() net.Addr                { return c.pc.LocalAddr() }
func (c *directConn) RemoteAddr() net.Addr               { return c.addr }
func (c *directConn) SetDeadline(t time.Time) error      { return c.pc.SetDeadline(t) }
func (c *directConn) SetReadDeadline(t time.Time) error  { return c.pc.SetReadDeadline(t) }
func (c *directConn) SetWriteDeadline(t time.Time) error { return c.pc.SetWriteDeadline(t) }

const wrapKeyLen = 32

// keepalivePong — ответ на keepalive клиента: один байт 0xFF. По нему
// клиент понимает, что поток жив (go_client/session.go, проверка живости).
var keepalivePong = []byte{0xFF}

func answerKeepalive(conn net.Conn, n int) {
	if n < 2 {
		return
	}
	// Свой срок записи: поток downlink ставит «+5 с» перед каждым пакетом, и
	// этот срок остаётся на соединении. Pion udp.Conn отклоняет любую запись
	// после истёкшего срока, поэтому на простаивающем туннеле ответы молча не
	// уходили, и клиент через 15 с тишины снимал живой поток.
	_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_, _ = conn.Write(keepalivePong)
}
