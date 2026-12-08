package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func adminCall(t *testing.T, mux *http.ServeMux, path string, body any) map[string]any {
	t.Helper()
	data, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(data))
	req.Header.Set("Authorization", "Bearer manage-token")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String())
	}
	return out
}

// Groups carry a routing rule to their configs, as in MRTT 1.0; a rule set by the panel still wins.
func TestManageGroupsGiveTheirRuleToConfigs(t *testing.T) {
	oldDB, oldDBFile := db, dbFile
	t.Cleanup(func() { db, dbFile = oldDB, oldDBFile; setAdminAPIToken("") })
	dbFile = filepath.Join(t.TempDir(), "passwords.json")
	own := &appRouting{Mode: "except", Packages: []string{"ru.own.app"}}
	db = &Database{Passwords: map[string]*PasswordEntry{"a": {}, "b": {AppRouting: own}}, Devices: map[string]*ClientDevice{}}
	setAdminAPIToken("manage-token")
	mux := http.NewServeMux()
	registerAdminAPIRoutes(mux)

	rules := adminCall(t, mux, "/admin/routing-rules", map[string]any{"name": "RU мимо", "domains_mode": "direct", "template_domains": true})
	ruleID := rules["rules"].([]any)[0].(map[string]any)["id"].(string)
	groups := adminCall(t, mux, "/admin/groups", map[string]any{"name": "Семья", "routing_rule_id": ruleID})
	groupID := groups["groups"].([]any)[0].(map[string]any)["id"].(string)
	adminCall(t, mux, "/admin/passwords/group", map[string]any{"passwords": []string{"a", "b", "missing"}, "group_id": groupID})

	dbMutex.Lock()
	got := effectiveRoutingLocked(db.Passwords["a"])
	ownGot := effectiveRoutingLocked(db.Passwords["b"])
	dbMutex.Unlock()
	if got == nil || got.DomainsMode != "direct" || len(got.Domains) < 100 || got.TemplateDomains {
		t.Fatalf("group rule with the RU list not applied: %+v", got)
	}
	if ownGot != own {
		t.Fatal("the config's own rule must win over the group")
	}

	db.Passwords["a"].DownBytes, db.Passwords["a"].UpBytes = 10, 20
	adminCall(t, mux, "/admin/passwords/reset-traffic", map[string]any{"passwords": []string{"a"}})
	adminCall(t, mux, "/admin/routing-rules/delete", map[string]any{"id": ruleID})
	dbMutex.Lock()
	defer dbMutex.Unlock()
	if db.Passwords["a"].DownBytes != 0 || db.Passwords["a"].UpBytes != 0 {
		t.Fatal("traffic not reset")
	}
	if db.Groups[0].RoutingRuleID != "" || effectiveRoutingLocked(db.Passwords["a"]) != nil {
		t.Fatal("a deleted rule still applies")
	}
}

// The SOCKS5 client: login, CONNECT and UDP ASSOCIATE with the relay's header.
func TestLocalProxySOCKS5Client(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	relay, _ := net.ListenPacket("udp", "127.0.0.1:0")
	defer relay.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 512)
				io.ReadFull(c, buf[:3])
				if buf[2] != 2 {
					return
				}
				c.Write([]byte{5, 2})
				io.ReadFull(c, buf[:2])
				io.ReadFull(c, buf[:int(buf[1])])
				user := string(buf[:len("u")])
				io.ReadFull(c, buf[:1])
				io.ReadFull(c, buf[:int(buf[0])])
				if user != "u" || string(buf[:6]) != "secret" {
					c.Write([]byte{1, 1})
					return
				}
				c.Write([]byte{1, 0})
				io.ReadFull(c, buf[:10])
				if buf[1] == 1 {
					c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 1})
					io.Copy(c, c)
					return
				}
				port := relay.LocalAddr().(*net.UDPAddr).Port
				reply := []byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}
				binary.BigEndian.PutUint16(reply[8:], uint16(port))
				c.Write(reply)
				io.Copy(io.Discard, c)
			}(c)
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	profile := &localProxyProfile{Port: port, Username: "u", Password: "secret"}
	conn, err := socksDial(profile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := socksRequest(conn, 1, netip.MustParseAddrPort("1.2.3.4:443")); err != nil {
		t.Fatal(err)
	}
	conn.Write([]byte("ping"))
	echo := make([]byte, 4)
	if _, err := io.ReadFull(conn, echo); err != nil || string(echo) != "ping" {
		t.Fatalf("CONNECT does not carry data: %q %v", echo, err)
	}
	conn.Close()

	control, err := socksDial(profile)
	if err != nil {
		t.Fatal(err)
	}
	defer control.Close()
	bound, err := socksRequest(control, 3, netip.AddrPortFrom(netip.IPv4Unspecified(), 0))
	if err != nil || bound != net.JoinHostPort("0.0.0.0", strconv.Itoa(relay.LocalAddr().(*net.UDPAddr).Port)) {
		t.Fatalf("UDP ASSOCIATE: %v %v", bound, err)
	}
	if payload, ok := socksUDPPayload([]byte{0, 0, 0, 1, 8, 8, 8, 8, 0, 53, 'd', 'n', 's'}); !ok || string(payload) != "dns" {
		t.Fatal("UDP header not stripped")
	}
	if _, ok := socksUDPPayload([]byte{0, 0, 1, 1, 8, 8, 8, 8, 0, 53}); ok {
		t.Fatal("fragmented datagram accepted")
	}
}

func TestManageGroupSaveFailureLeavesStateUnchanged(t *testing.T) {
	oldDB, oldDBFile := db, dbFile
	t.Cleanup(func() { db, dbFile = oldDB, oldDBFile; setAdminAPIToken("") })
	dbFile = filepath.Join(t.TempDir(), "missing", "passwords.json")
	db = &Database{Groups: []clientGroup{{ID: "existing", Name: "old"}}}
	setAdminAPIToken("manage-token")
	req := httptest.NewRequest(http.MethodPost, "/admin/groups", strings.NewReader(`{"id":"existing","name":"new"}`))
	req.Header.Set("Authorization", "Bearer manage-token")
	res := httptest.NewRecorder()
	handleAdminGroups(res, req)
	if res.Code != http.StatusInternalServerError || db.Groups[0].Name != "old" {
		t.Fatalf("failed save returned %d and left name %q", res.Code, db.Groups[0].Name)
	}
}
