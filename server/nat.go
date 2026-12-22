package main

import (
	"fmt"
	"log"
	"os/exec"
	"strings"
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
				exec.Command("iptables", "-w", "-t", "nat", "-D", "POSTROUTING", "-s", rawServerCIDR, "-o", extIface, "-m", "comment", "--comment", comment, "-j", "MASQUERADE").Run()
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
		if err := setupRawNFT(rawIface, extIface); err != nil {
			return err
		}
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
				exec.Command("iptables", "-w", "-t", "mangle", "-D", "FORWARD", dir, rawServerCIDR,
					"-p", "tcp", "-m", "tcp", "--tcp-flags", "SYN,RST", "SYN",
					"-m", "comment", "--comment", comment,
					"-j", "TCPMSS", "--clamp-mss-to-pmtu").Run()
			}
			exec.Command("iptables", "-w", "-t", "mangle", "-I", "FORWARD", dir, rawServerCIDR,
				"-p", "tcp", "-m", "tcp", "--tcp-flags", "SYN,RST", "SYN",
				"-m", "comment", "--comment", "MRTT_RAW_MANAGED",
				"-j", "TCPMSS", "--clamp-mss-to-pmtu").Run()
		}
		return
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
	return nil
}

func setupForwardRules(iface string) error {
	if commandExists("iptables") {
		for i := 0; i < 5; i++ {
			for _, comment := range []string{"MRTT_MANAGED", "WDTT_MANAGED"} {
				exec.Command("iptables", "-w", "-D", "FORWARD", "-i", iface, "-m", "comment", "--comment", comment, "-j", "ACCEPT").Run()
				exec.Command("iptables", "-w", "-D", "FORWARD", "-o", iface, "-m", "comment", "--comment", comment, "-j", "ACCEPT").Run()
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
	return nil
}

// Add and flush only MRTT's own chains, in a single nft transaction.
func setupRawNFT(iface, wan string) error {
	input := ""
	if !allowPrivateRaw {
		input = fmt.Sprintf("add rule inet mrtt input iifname %q drop\n", iface)
	}
	rules := fmt.Sprintf(`add table ip mrttraw
add chain ip mrttraw postrouting { type nat hook postrouting priority 100; }
flush chain ip mrttraw postrouting
add rule ip mrttraw postrouting ip saddr %s oifname %q masquerade
add table inet mrtt
add chain inet mrtt forward { type filter hook forward priority 0; policy accept; }
flush chain inet mrtt forward
add rule inet mrtt forward iifname %q accept
add rule inet mrtt forward oifname %q accept
add chain inet mrtt input { type filter hook input priority -10; policy accept; }
flush chain inet mrtt input
%sadd table inet mrttraw_mangle
add chain inet mrttraw_mangle forward { type filter hook forward priority -150; policy accept; }
flush chain inet mrttraw_mangle forward
add rule inet mrttraw_mangle forward ip saddr %s tcp flags syn tcp option maxseg size set rt mtu
add rule inet mrttraw_mangle forward ip daddr %s tcp flags syn tcp option maxseg size set rt mtu
`, rawServerCIDR, wan, iface, iface, input, rawServerCIDR, rawServerCIDR)
	cmd := exec.Command("nft", "-f", "-")
	cmd.Stdin = strings.NewReader(rules)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("nft MRTT: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}
