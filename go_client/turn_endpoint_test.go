package main

import (
	"context"
	"errors"
	"net"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/pion/transport/v4/stdnet"
	"github.com/pion/turn/v5"
)

func TestUDPRelayDialHonorsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	conn, closer, err := dialTURNConn(ctx, turnTarget{Addr: "127.0.0.1:3478", Transport: "udp"})
	if closer != nil {
		defer closer.Close()
	}
	if conn != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled UDP dial returned conn=%v error=%v", conn, err)
	}
}

func TestVKCallsFailureKeepsContextWithoutCredentials(t *testing.T) {
	const secret = "private-test-marker"
	addr := &url.Error{Op: "Post", URL: "https://example.test/?token=" + secret, Err: context.Canceled}
	failure := &vkCallsFailure{Step: "anonymous", Kind: vkCallsFailureNetwork, HTTPStatus: 429, Err: addr}
	if text := failure.Error(); strings.Contains(text, secret) || !strings.Contains(text, "status=429") {
		t.Fatalf("unexpected error description: %q", text)
	}
	if !errors.Is(failure, context.Canceled) {
		t.Fatal("cancellation lost when wrapping the error")
	}
	failure.Err = &vkCallsVKAPIError{Code: 5, Message: secret}
	if text := failure.Error(); strings.Contains(text, secret) || !strings.Contains(text, "error_code=5") {
		t.Fatalf("unexpected provider error description: %q", text)
	}
}

func TestRunSessionCancelsAnInFlightAllocation(t *testing.T) {
	server, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := RunSession(ctx, &TurnParams{}, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 56000},
			nil, "", false, nil, 1, 0, &Credentials{User: "test", Pass: "test", TurnURLs: []string{server.LocalAddr().String()}},
			"test-device", "test-password", NewStats(), nil, nil)
		done <- err
	}()
	if err := server.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := server.ReadFrom(make([]byte, 1500)); err != nil {
		t.Fatalf("no allocation request: %v", err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("allocation returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("canceled allocation did not release the session")
	}
}

func TestNormalizeTurnURLs(t *testing.T) {
	got := normalizeTurnURLs([]string{
		"turn:1.2.3.4:3478?transport=udp",
		"turns:turn.example.com:443?transport=tcp",
		"  ",
		"5.6.7.8:3478",
	})
	want := []string{"turn:1.2.3.4:3478?transport=udp", "turns:turn.example.com:443?transport=tcp", "5.6.7.8:3478"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestTurnURISchemeIgnoresCase(t *testing.T) {
	for _, uri := range []string{"turn:relay.example:3478?transport=udp", "turns:relay.example?transport=tcp"} {
		scheme, endpoint, _ := strings.Cut(uri, ":")
		lower, err := selectTurnTarget(&TurnParams{}, []string{uri}, 0)
		if err != nil {
			t.Fatal(err)
		}
		upper, err := selectTurnTarget(&TurnParams{}, []string{strings.ToUpper(scheme) + ":" + endpoint}, 0)
		if err != nil || upper != lower {
			t.Fatalf("uppercase scheme: %v, %v; want %v", upper, err, lower)
		}
	}
}

func TestParseTurnHosts(t *testing.T) {
	got := parseTurnHosts(" 1.2.3.4, 5.6.7.8:3478;[2001:db8::1]:443\n9.9.9.9 ")
	want := []string{"1.2.3.4", "5.6.7.8:3478", "[2001:db8::1]:443", "9.9.9.9"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if hosts := parseTurnHosts(""); hosts != nil {
		t.Fatalf("empty input gave %v", hosts)
	}
}

func TestNormalizeTurnTransport(t *testing.T) {
	cases := map[string]string{"": "udp", "udp": "udp", "TCP": "tcp", " tcp ": "tcp", "tls": "udp", "junk": "udp"}
	for in, want := range cases {
		if got := normalizeTurnTransport(in); got != want {
			t.Errorf("normalizeTurnTransport(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSelectTurnTarget(t *testing.T) {
	vk := []string{"1.1.1.1:3478", "2.2.2.2:3478"}

	tests := []struct {
		name    string
		tp      TurnParams
		entries []string
		idx     int
		want    turnTarget
	}{
		{
			name: "udp rotates over VK addresses",
			tp:   TurnParams{Transport: "udp"}, entries: vk, idx: 1,
			want: turnTarget{Addr: "2.2.2.2:3478", Transport: "udp"},
		},
		{
			name: "tcp",
			tp:   TurnParams{Transport: "tcp"}, entries: vk, idx: 2,
			want: turnTarget{Addr: "1.1.1.1:3478", Transport: "tcp"},
		},
		{
			name: "own hosts replace VK host, keep VK port",
			tp:   TurnParams{Hosts: []string{"9.9.9.9", "8.8.8.8"}}, entries: vk, idx: 1,
			want: turnTarget{Addr: "8.8.8.8:3478", Transport: "udp"},
		},
		{
			name: "own host port wins over -port",
			tp:   TurnParams{Hosts: []string{"9.9.9.9:19302"}, Port: "1000"}, entries: vk, idx: 0,
			want: turnTarget{Addr: "9.9.9.9:19302", Transport: "udp"},
		},
		{
			name: "-port overrides VK port",
			tp:   TurnParams{Port: "1000"}, entries: vk, idx: 0,
			want: turnTarget{Addr: "1.1.1.1:1000", Transport: "udp"},
		},
		{
			name: "provider TCP and TLS",
			tp:   TurnParams{Transport: "udp"}, entries: []string{"turns:turn.example.com?transport=tcp"},
			want: turnTarget{Addr: "turn.example.com:5349", Transport: "tcp", TLS: true},
		},
		{
			name:    "provider TLS with a pinned address",
			tp:      TurnParams{Hosts: []string{"turn.example.com@192.0.2.1:443"}},
			entries: []string{"turns:turn.example.com"},
			want:    turnTarget{Addr: "192.0.2.1:443", Transport: "tcp", TLS: true, TLSName: "turn.example.com"},
		},
		{
			name: "provider explicit UDP",
			tp:   TurnParams{Transport: "tcp"}, entries: []string{"turn:turn.example.com?transport=udp"},
			want: turnTarget{Addr: "turn.example.com:3478", Transport: "udp"},
		},
		{
			name: "own IPv6 host",
			tp:   TurnParams{Transport: "tcp", Hosts: []string{"[2001:db8::1]:443"}}, entries: vk, idx: 0,
			want: turnTarget{Addr: "[2001:db8::1]:443", Transport: "tcp"},
		},
		{
			name: "address without port gets default",
			tp:   TurnParams{}, entries: []string{"1.1.1.1"}, idx: 0,
			want: turnTarget{Addr: "1.1.1.1:3478", Transport: "udp"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := selectTurnTarget(&tt.tp, tt.entries, tt.idx)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}

	if _, err := selectTurnTarget(&TurnParams{}, nil, 0); err == nil {
		t.Fatal("expected error for empty TURN list")
	}
}

// TestTURNOverTCPRelaysData поднимает настоящий pion TURN-сервер на TCP и
// проверяет весь путь клиента со своим TURN-адресом: Allocate и обмен данными
// через relay с UDP echo-сервером.
func TestTURNOverTCPRelaysData(t *testing.T) {
	const user, pass, realm = "u", "p", "test"

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv, err := turn.NewServer(turn.ServerConfig{
		Realm: realm,
		AuthHandler: func(ra *turn.RequestAttributes) (string, []byte, bool) {
			if ra.Username != user {
				return "", nil, false
			}
			return user, turn.GenerateAuthKey(user, realm, pass), true
		},
		ListenerConfigs: []turn.ListenerConfig{{
			Listener: ln,
			RelayAddressGenerator: &turn.RelayAddressGeneratorStatic{
				RelayAddress: net.ParseIP("127.0.0.1"),
				Address:      "127.0.0.1",
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	echo, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := echo.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = echo.WriteTo(buf[:n], from)
		}
	}()

	// Адрес от "VK" заведомо мёртвый — подключение должно пойти на свой адрес.
	tp := &TurnParams{Transport: "tcp", Hosts: []string{ln.Addr().String()}}
	target, err := selectTurnTarget(tp, []string{"192.0.2.1:3478"}, 0)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, closer, err := dialTURNConn(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	defer closer.Close()

	tc, err := turn.NewClient(&turn.ClientConfig{
		STUNServerAddr: target.Addr,
		TURNServerAddr: target.Addr,
		Conn:           conn,
		Net:            new(stdnet.Net),
		Username:       user,
		Password:       pass,
		LoggerFactory:  &NullLoggerFactory{},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tc.Close()
	if err := tc.Listen(); err != nil {
		t.Fatal(err)
	}
	relay, err := tc.Allocate()
	if err != nil {
		t.Fatalf("Allocate over TCP: %v", err)
	}
	defer relay.Close()

	msg := []byte("mrtt over turn tcp")
	if _, err := relay.WriteTo(msg, echo.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	_ = relay.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 1500)
	n, _, err := relay.ReadFrom(buf)
	if err != nil {
		t.Fatalf("read echo through relay: %v", err)
	}
	if string(buf[:n]) != string(msg) {
		t.Fatalf("echo = %q, want %q", buf[:n], msg)
	}
}
