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
	out, err := exec.Command("sudo", "-n", "unshare", "-n", "bash", "-c", run).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(string(out), "timeout 1h") {
		t.Fatalf("the renewed address kept its old timeout:\n%s", out)
	}
}
