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
	if extIface == "" {
		return fmt.Errorf("IPv4 WAN: маршрут по умолчанию отсутствует")
	}
	log.Printf("[RAW-NAT] Внешний: %s", extIface)

	if !allowPrivateRaw {
		if err := blockRawHostInput(rawIface); err != nil {
			return err
		}
	}

	switch {
	case commandExists("iptables"):
		for i := 0; i < 5; i++ {
			for _, comment := range []string{"MRTT_RAW_MANAGED", "WDTT_RAW_MANAGED"} {
				exec.Command("iptables", "-t", "nat", "-D", "POSTROUTING", "-s", rawServerCIDR, "-o", extIface, "-m", "comment", "--comment", comment, "-j", "MASQUERADE").Run()
			}
		}
		if out, err := runCmd("iptables", "-w", "-t", "nat", "-I", "POSTROUTING", "1", "-s", rawServerCIDR, "-o", extIface, "-m", "comment", "--comment", "MRTT_RAW_MANAGED", "-j", "MASQUERADE"); err != nil {
			return fmt.Errorf("iptables MASQUERADE: %w (%s)", err, out)
		}
		if err := setupForwardRules(rawIface); err != nil {
			return err
		}
		setupRawMSSClamping()
		natType = "MASQUERADE iptables ✅"
	case commandExists("nft"):
		exec.Command("nft", "add", "table", "ip", "mrttraw").Run()
		exec.Command("nft", "add", "chain", "ip", "mrttraw", "postrouting", "{ type nat hook postrouting priority 100; }").Run()
		if out, err := runCmd("nft", "add", "rule", "ip", "mrttraw", "postrouting", "ip", "saddr", rawServerCIDR, "oifname", extIface, "masquerade"); err != nil {
			return fmt.Errorf("nft MASQUERADE: %w (%s)", err, out)
		}
		if err := setupForwardRules(rawIface); err != nil {
			return err
		}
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

func blockRawHostInput(iface string) error {
	if commandExists("iptables") {
		rule := []string{"INPUT", "-i", iface, "-m", "mark", "!", "--mark", localProxyMark + "/" + localProxyMark,
			"-m", "comment", "--comment", "MRTT_RAW_MANAGED", "-j", "DROP"}
		if _, err := runCmd("iptables", append([]string{"-w", "-C"}, rule...)...); err == nil {
			return nil
		}
		if out, err := runCmd("iptables", append([]string{"-w", "-I"}, rule...)...); err != nil {
			return fmt.Errorf("iptables RAW INPUT: %w (%s)", err, out)
		}
		return nil
	}
	if commandExists("nft") {
		_, _ = runCmd("nft", "add", "table", "inet", "mrtt")
		_, _ = runCmd("nft", "add", "chain", "inet", "mrtt", "input", "{ type filter hook input priority -10; policy accept; }")
		if out, err := runCmd("nft", "add", "rule", "inet", "mrtt", "input", "iifname", iface, "drop"); err != nil {
			return fmt.Errorf("nft RAW INPUT: %w (%s)", err, out)
		}
	}
	return nil
}

func setupForwardRules(iface string) error {
	if commandExists("iptables") {
		for i := 0; i < 5; i++ {
			for _, comment := range []string{"MRTT_MANAGED", "WDTT_MANAGED"} {
				exec.Command("iptables", "-D", "FORWARD", "-i", iface, "-m", "comment", "--comment", comment, "-j", "ACCEPT").Run()
				exec.Command("iptables", "-D", "FORWARD", "-o", iface, "-m", "comment", "--comment", comment, "-j", "ACCEPT").Run()
			}
		}
		for _, direction := range []string{"-i", "-o"} {
			if out, err := runCmd("iptables", "-w", "-A", "FORWARD", direction, iface,
				"-m", "comment", "--comment", "MRTT_MANAGED", "-j", "ACCEPT"); err != nil {
				return fmt.Errorf("iptables FORWARD: %w (%s)", err, out)
			}
		}
		return nil
	}
	exec.Command("nft", "add", "table", "inet", "mrtt").Run()
	exec.Command("nft", "add", "chain", "inet", "mrtt", "forward", "{ type filter hook forward priority 0; policy accept; }").Run()
	for _, direction := range []string{"iifname", "oifname"} {
		if out, err := runCmd("nft", "add", "rule", "inet", "mrtt", "forward", direction, iface, "accept"); err != nil {
			return fmt.Errorf("nft forward: %w (%s)", err, out)
		}
	}
	return nil
}
