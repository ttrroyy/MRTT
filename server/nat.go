package main

import (
	"fmt"
	"log"
	"os/exec"
)

// ==================== NAT ====================

// Правила помечаются MRTT_*; старые сборки MRTT ставили те же правила с
// пометкой WDTT_* — их снимаем точечно (по нашим подсети и интерфейсу), не
// трогая правила qWDTT на том же сервере.
// setupRawNAT — NAT подсети MRTT через внешний интерфейс.
func setupRawNAT(rawIface string) error {
	extIface := getDefaultInterface()
	log.Printf("[RAW-NAT] Внешний: %s", extIface)

	switch {
	case commandExists("iptables"):
		for i := 0; i < 5; i++ {
			for _, comment := range []string{"MRTT_RAW_MANAGED", "WDTT_RAW_MANAGED"} {
				exec.Command("iptables", "-t", "nat", "-D", "POSTROUTING", "-s", rawServerCIDR, "-o", extIface, "-m", "comment", "--comment", comment, "-j", "MASQUERADE").Run()
			}
		}
		exec.Command("iptables", "-t", "nat", "-I", "POSTROUTING", "1", "-s", rawServerCIDR, "-o", extIface, "-m", "comment", "--comment", "MRTT_RAW_MANAGED", "-j", "MASQUERADE").Run()
		setupForwardRules(rawIface)
		setupRawMSSClamping()
		natType = "MASQUERADE iptables ✅"
	case commandExists("nft"):
		exec.Command("nft", "add", "table", "ip", "mrttraw").Run()
		exec.Command("nft", "add", "chain", "ip", "mrttraw", "postrouting", "{ type nat hook postrouting priority 100; }").Run()
		exec.Command("nft", "add", "rule", "ip", "mrttraw", "postrouting", "ip", "saddr", rawServerCIDR, "oifname", extIface, "masquerade").Run()
		setupForwardRules(rawIface)
		setupRawMSSClamping()
		natType = "MASQUERADE nft ✅"
	default:
		return fmt.Errorf("нет iptables/nft для NAT raw-интерфейса")
	}
	return nil
}

// setupRawMSSClamping чинит PMTU-чёрную-дыру для TCP через raw-подсеть:
// без этого клиенты за строгими firewall (блокирующими ICMP Fragmentation
// Needed) молча теряют большие TCP-сегменты вместо получения корректной
// фрагментации/ретрансмита с меньшим MSS.
func setupRawMSSClamping() {
	if commandExists("iptables") {
		for _, dir := range []string{"-s", "-d"} {
			for _, comment := range []string{"MRTT_RAW_MANAGED", "WDTT_RAW_MANAGED"} {
				exec.Command("iptables", "-t", "mangle", "-D", "FORWARD", dir, rawServerCIDR,
					"-p", "tcp", "-m", "tcp", "--tcp-flags", "SYN,RST", "SYN",
					"-m", "comment", "--comment", comment,
					"-j", "TCPMSS", "--clamp-mss-to-pmtu").Run()
			}
			exec.Command("iptables", "-t", "mangle", "-I", "FORWARD", dir, rawServerCIDR,
				"-p", "tcp", "-m", "tcp", "--tcp-flags", "SYN,RST", "SYN",
				"-m", "comment", "--comment", "MRTT_RAW_MANAGED",
				"-j", "TCPMSS", "--clamp-mss-to-pmtu").Run()
		}
		return
	}
	if commandExists("nft") {
		exec.Command("nft", "add", "table", "inet", "mrttraw_mangle").Run()
		exec.Command("nft", "add", "chain", "inet", "mrttraw_mangle", "forward",
			"{ type filter hook forward priority -150; policy accept; }").Run()
		exec.Command("nft", "add", "rule", "inet", "mrttraw_mangle", "forward",
			"ip", "saddr", rawServerCIDR, "tcp", "flags", "syn",
			"tcp", "option", "maxseg", "size", "set", "rt", "mtu").Run()
		exec.Command("nft", "add", "rule", "inet", "mrttraw_mangle", "forward",
			"ip", "daddr", rawServerCIDR, "tcp", "flags", "syn",
			"tcp", "option", "maxseg", "size", "set", "rt", "mtu").Run()
	}
}

func setupForwardRules(iface string) {
	if commandExists("iptables") {
		for i := 0; i < 5; i++ {
			for _, comment := range []string{"MRTT_MANAGED", "WDTT_MANAGED"} {
				exec.Command("iptables", "-D", "FORWARD", "-i", iface, "-m", "comment", "--comment", comment, "-j", "ACCEPT").Run()
				exec.Command("iptables", "-D", "FORWARD", "-o", iface, "-m", "comment", "--comment", comment, "-j", "ACCEPT").Run()
			}
		}
		exec.Command("iptables", "-A", "FORWARD", "-i", iface, "-m", "comment", "--comment", "MRTT_MANAGED", "-j", "ACCEPT").Run()
		exec.Command("iptables", "-A", "FORWARD", "-o", iface, "-m", "comment", "--comment", "MRTT_MANAGED", "-j", "ACCEPT").Run()
		return
	}
	if commandExists("nft") {
		exec.Command("nft", "add", "table", "inet", "mrtt").Run()
		exec.Command("nft", "add", "chain", "inet", "mrtt", "forward", "{ type filter hook forward priority 0; policy accept; }").Run()
		exec.Command("nft", "add", "rule", "inet", "mrtt", "forward", "iifname", iface, "accept").Run()
		exec.Command("nft", "add", "rule", "inet", "mrtt", "forward", "oifname", iface, "accept").Run()
	}
}
