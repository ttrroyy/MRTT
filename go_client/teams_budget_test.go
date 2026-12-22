package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	tlsclient "github.com/bogdanfinn/tls-client"
)

func TestTeamsPostTellsUnsentFromUnanswered(t *testing.T) {
	post, err := newTeamsPostWith(tlsclient.WithInsecureSkipVerify())
	if err != nil {
		t.Fatal(err)
	}
	send := func(url string) error {
		_, _, err := post(context.Background(), url, "application/json", "{}", nil)
		return err
	}

	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()
	if err := send("https://" + closed.Addr().String()); !errors.Is(err, errTeamsNotSent) {
		t.Fatalf("закрытый порт: %v", err)
	}

	noTLS, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer noTLS.Close()
	go func() {
		for {
			conn, err := noTLS.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()
	if err := send("https://" + noTLS.Addr().String()); !errors.Is(err, errTeamsNotSent) {
		t.Fatalf("обрыв до TLS: %v", err)
	}

	for _, http2 := range []bool{false, true} {
		reached := make(chan struct{}, 8)
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			reached <- struct{}{}
			panic(http.ErrAbortHandler) // запрос принят, ответа нет
		}))
		server.EnableHTTP2 = http2
		server.StartTLS()
		err := send(server.URL)
		server.Close()
		if len(reached) == 0 {
			t.Fatalf("http2=%v: запрос не дошёл: %v", http2, err)
		}
		if err == nil || errors.Is(err, errTeamsNotSent) {
			t.Fatalf("http2=%v: принятый запрос назван неотправленным: %v", http2, err)
		}
	}
}

func TestTeamsBudgetIgnoresUnsentRequests(t *testing.T) {
	good := fakeTeams(t, time.Now(), goodTurnReply())
	broken := func(string) error { return nil }
	withFakeSource(t, func(ctx context.Context, url, ct, body string, h map[string]string) (map[string]interface{}, string, error) {
		if err := broken(url); err != nil {
			return nil, "", err
		}
		return good(ctx, url, ct, body, h)
	})
	fetch := func() error {
		teamsLastFetch = time.Time{}
		_, err := fetchTeamsCredentials(context.Background(), teamsLinkPlaceholder, 0)
		return err
	}
	unsent := fmt.Errorf("%w: %w", errTeamsNotSent, errors.New("i/o timeout"))

	broken = func(string) error { return unsent }
	for i := 0; i < teamsBudget; i++ {
		if fetch() == nil {
			t.Fatal("want error")
		}
	}
	if len(teamsRecent) != 0 {
		t.Fatalf("обрывы связи потратили лимит: %d", len(teamsRecent))
	}
	broken = func(url string) error { // гость создан, связь пропала позже
		if url == teamsOKURL {
			return unsent
		}
		return nil
	}
	if fetch() == nil || len(teamsRecent) != teamsAttempts {
		t.Fatalf("созданные гости не посчитаны: %d", len(teamsRecent))
	}
	teamsRecent = nil
	broken = func(string) error { return io.ErrUnexpectedEOF } // ответ потерян
	if fetch() == nil || len(teamsRecent) != teamsAttempts {
		t.Fatalf("запросы без ответа не посчитаны: %d", len(teamsRecent))
	}
	broken = func(string) error { return nil }
	if err := fetch(); err != nil {
		t.Fatal(err)
	}
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("connection timed out")
}

func TestDoHReconnectsAfterFailure(t *testing.T) {
	chain := newDNSChain("test", nil)
	chain.client = &http.Client{Transport: failingTransport{}}
	if _, err := chain.exchange(context.Background(), dnsUpstream{kind: "doh", addr: "https://192.0.2.1/dns-query"}, []byte{0, 1}); err == nil {
		t.Fatal("want error")
	}
	if chain.client != nil {
		t.Fatal("неисправное соединение DoH осталось в работе")
	}
}
