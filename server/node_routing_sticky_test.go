package main

import (
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func stickyTestSettings() (exitSettings, netip.Addr, string) {
	settings := exitSettings{
		Exits: []serverExit{{ID: "aaaaaaaa", Table: 2001}},
		RoutingProfiles: []nodeRoutingProfile{{ID: "bbbbbbbb", Name: "Rules", Rules: []nodeRoute{
			{Networks: []string{"198.51.100.0/24"}, Exit: nodeRoutingBlock},
			{Domains: []string{"example.com"}, Exit: "aaaaaaaa"},
			{Domains: []string{"example.net"}, Exit: nodeRoutingEntry},
			{Domains: []string{"example.org"}, Exit: exitDirect},
		}}},
	}
	client := netip.MustParseAddr("10.66.67.2")
	script, _, _ := buildNodeRoutes(settings, map[netip.Addr]string{client: "bbbbbbbb"})
	return settings, client, script
}

// A connection outlives the DNS answer that routed it, so it must keep its exit
// once the address leaves the set. Address rules above still come first.
func TestDomainConnectionKeepsExitAfterAddressExpires(t *testing.T) {
	_, _, script := stickyTestSettings()
	block := strings.Index(script, "@ip_bbbbbbbb_0 drop")
	domain := strings.Index(script, "@dns_bbbbbbbb_1 meta mark set")
	for _, rule := range []string{
		"ct mark & 0xffff0000 == " + routeMark(2001) + " meta mark set ct mark return",
		"ct mark & 0xffff0000 == " + routeMark(254) + " meta mark set ct mark return",
		"ct mark & 0xffff0000 == " + directMark + " return",
	} {
		if at := strings.Index(script, rule); block < 0 || at < block || at > domain || strings.Count(script, rule) != 1 {
			t.Fatalf("rule %q is missing or misplaced:\n%s", rule, script)
		}
	}
	if !strings.Contains(script, "@dns_bbbbbbbb_3 ct mark set "+directMark+" return") {
		t.Fatalf("a direct domain connection is not remembered:\n%s", script)
	}
}

func stickyTestAnswer(ttl uint32) []dnsmessage.Resource {
	return []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{TTL: ttl}, Body: &dnsmessage.AResource{A: [4]byte{203, 0, 113, 9}}}}
}

func TestDNSReplyRenewsAddressThatWouldExpireFirst(t *testing.T) {
	settings, client, _ := stickyTestSettings()
	now := time.Unix(1_800_000_000, 0)
	r := nodeRoutingRuntime{
		profiles: map[netip.Addr]nodeRoutingProfile{client: settings.RoutingProfiles[0]},
		answers:  map[routingDNSAnswer]time.Time{},
	}
	learn := func(ttl uint32, at time.Time) string {
		batch, added := r.dnsBatchLocked(client, "example.com", stickyTestAnswer(ttl), at)
		for key, until := range added {
			r.answers[key] = until
		}
		return batch
	}
	if batch := learn(1, now); !strings.Contains(batch, "timeout 120s") || strings.Contains(batch, "delete") {
		t.Fatalf("first answer: %q", batch)
	}
	if batch := learn(60, now.Add(50*time.Second)); batch != "" {
		t.Fatalf("an address that outlives the reply was written again: %q", batch)
	}
	if batch := learn(300, now.Add(51*time.Second)); !strings.Contains(batch, "delete element") || !strings.Contains(batch, "timeout 600s") {
		t.Fatalf("an address that ends before the reply was not renewed: %q", batch)
	}
}

// A full table takes the new address and drops the soonest ending ones of the
// client that filled it.
func TestFullAnswerTableMakesRoom(t *testing.T) {
	settings, client, _ := stickyTestSettings()
	now := time.Unix(1_800_000_000, 0)
	flooder, set := netip.MustParseAddr("10.66.67.9"), routeSet("bbbbbbbb", 1)
	r := nodeRoutingRuntime{
		profiles: map[netip.Addr]nodeRoutingProfile{client: settings.RoutingProfiles[0]},
		answers:  map[routingDNSAnswer]time.Time{},
	}
	quiet := routingDNSAnswer{client, netip.MustParseAddr("203.0.113.200"), set}
	r.answers[quiet] = now.Add(time.Second)
	for i := 0; len(r.answers) < routeAnswersMax; i++ {
		address := netip.AddrFrom4([4]byte{198, 51, byte(i >> 8), byte(i)})
		r.answers[routingDNSAnswer{flooder, address, set}] = now.Add(time.Minute + time.Duration(i)*time.Second)
	}
	room, evicted := r.makeRoomLocked(1, now)
	batch, added := r.dnsBatchLocked(client, "example.com", stickyTestAnswer(60), now)
	if len(added) != 1 || !strings.Contains(batch, "203.0.113.9") {
		t.Fatalf("the full table did not take a new address: %q", batch)
	}
	if len(evicted) != 256 || strings.Count(room, "delete element") != 256 || len(r.answers) != routeAnswersMax-256 {
		t.Fatalf("evicted %d, left %d", len(evicted), len(r.answers))
	}
	if _, ok := r.answers[quiet]; !ok {
		t.Fatal("a quiet client lost its address to another one's flood")
	}
	if _, ok := evicted[routingDNSAnswer{flooder, netip.MustParseAddr("198.51.0.0"), set}]; !ok {
		t.Fatal("the address that ends soonest stayed")
	}
	// Expired addresses go first and cost nothing.
	for key := range r.answers {
		r.answers[key] = now
	}
	if room, evicted = r.makeRoomLocked(routeAnswersMax, now); room != "" || len(evicted) != 0 || len(r.answers) != 0 {
		t.Fatalf("expired addresses were evicted: %d, left %d", len(evicted), len(r.answers))
	}
}

// Loads the generated table and a renewal into a real kernel (CI only).
func TestNodeRoutesLoadInKernel(t *testing.T) {
	if os.Getenv("MRTT_NFT_TEST") != "1" {
		t.Skip("needs MRTT_NFT_TEST=1, sudo and nft")
	}
	settings, client, script := stickyTestSettings()
	now := time.Now()
	r := nodeRoutingRuntime{
		profiles: map[netip.Addr]nodeRoutingProfile{client: settings.RoutingProfiles[0]},
		answers:  map[routingDNSAnswer]time.Time{},
	}
	first, added := r.dnsBatchLocked(client, "example.com", stickyTestAnswer(60), now)
	for key, until := range added {
		r.answers[key] = until
	}
	renewal, _ := r.dnsBatchLocked(client, "example.com", stickyTestAnswer(1800), now)
	run := "set -e\nload() { nft -f -; }\n"
	for _, batch := range []string{script, first, renewal, renewal} {
		run += "load <<'EOF'\n" + batch + "EOF\n"
	}
	run += "nft list table ip " + nodeRoutingTable + "\n"
	room, _ := r.makeRoomLocked(routeAnswersMax, now)
	run += "echo ROOM\nload <<'EOF'\n" + room + "EOF\nnft list table ip " + nodeRoutingTable + "\n"
	out, err := exec.Command("sudo", "-n", "unshare", "-n", "bash", "-c", run).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, after, ok := strings.Cut(string(out), "ROOM"); !ok || room == "" || strings.Contains(after, "203.0.113.9") {
		t.Fatalf("the evicted address stayed in the kernel:\n%s", out)
	}
	if !strings.Contains(string(out), "timeout 1h") {
		t.Fatalf("the renewed address kept its old timeout:\n%s", out)
	}
}
