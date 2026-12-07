package main

import (
	"fmt"
	"log"
	"os/exec"
	"strings"
)

// ==================== NAT ====================

func runNATCmd(name string, args ...string) error {
	out, err := runCmd(name, args...)
	if err != nil {
		if out != "" {
			return fmt.Errorf("%s %s: %w (%s)", name, strings.Join(args, " "), err, out)
		}
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}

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
		if err := runNATCmd("iptables", "-t", "nat", "-I", "POSTROUTING", "1", "-s", rawServerCIDR, "-o", extIface, "-m", "comment", "--comment", "MRTT_RAW_MANAGED", "-j", "MASQUERADE"); err != nil {
			log.Printf("[RAW-NAT] Ошибка настройки iptables MASQUERADE: %v", err)
			return err
		}
		if err := setupForwardRules(rawIface); err != nil {
			log.Printf("[RAW-NAT] Ошибка настройки правил FORWARD: %v", err)
			return err
		}
		if err := setupRawMSSClamping(); err != nil {
			log.Printf("[RAW-NAT] Ошибка настройки MSS clamping: %v", err)
			return err
		}
		natType = "MASQUERADE iptables ✅"
	case commandExists("nft"):
		cmds := [][]string{
			{"add", "table", "ip", "mrttraw"},
			{"add", "chain", "ip", "mrttraw", "postrouting", "{ type nat hook postrouting priority 100; }"},
			{"flush", "chain", "ip", "mrttraw", "postrouting"},
			{"add", "rule", "ip", "mrttraw", "postrouting", "ip", "saddr", rawServerCIDR, "oifname", extIface, "masquerade"},
		}
		for _, args := range cmds {
			if err := runNATCmd("nft", args...); err != nil {
				log.Printf("[RAW-NAT] Ошибка настройки nft MASQUERADE: %v", err)
				return err
			}
		}
		if err := setupForwardRules(rawIface); err != nil {
			log.Printf("[RAW-NAT] Ошибка настройки правил FORWARD: %v", err)
			return err
		}
		if err := setupRawMSSClamping(); err != nil {
			log.Printf("[RAW-NAT] Ошибка настройки MSS clamping: %v", err)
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
func setupRawMSSClamping() error {
	if commandExists("iptables") {
		for _, dir := range []string{"-s", "-d"} {
			for _, comment := range []string{"MRTT_RAW_MANAGED", "WDTT_RAW_MANAGED"} {
				exec.Command("iptables", "-t", "mangle", "-D", "FORWARD", dir, rawServerCIDR,
					"-p", "tcp", "-m", "tcp", "--tcp-flags", "SYN,RST", "SYN",
					"-m", "comment", "--comment", comment,
					"-j", "TCPMSS", "--clamp-mss-to-pmtu").Run()
			}
			if err := runNATCmd("iptables", "-t", "mangle", "-I", "FORWARD", dir, rawServerCIDR,
				"-p", "tcp", "-m", "tcp", "--tcp-flags", "SYN,RST", "SYN",
				"-m", "comment", "--comment", "MRTT_RAW_MANAGED",
				"-j", "TCPMSS", "--clamp-mss-to-pmtu"); err != nil {
				return err
			}
		}
		return nil
	}
	if commandExists("nft") {
		cmds := [][]string{
			{"add", "table", "inet", "mrttraw_mangle"},
			{"add", "chain", "inet", "mrttraw_mangle", "forward", "{ type filter hook forward priority -150; policy accept; }"},
			{"flush", "chain", "inet", "mrttraw_mangle", "forward"},
			{"add", "rule", "inet", "mrttraw_mangle", "forward", "ip", "saddr", rawServerCIDR, "tcp", "flags", "syn", "tcp", "option", "maxseg", "size", "set", "rt", "mtu"},
			{"add", "rule", "inet", "mrttraw_mangle", "forward", "ip", "daddr", rawServerCIDR, "tcp", "flags", "syn", "tcp", "option", "maxseg", "size", "set", "rt", "mtu"},
		}
		for _, args := range cmds {
			if err := runNATCmd("nft", args...); err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("нет iptables/nft для MSS clamping")
}

func setupForwardRules(iface string) error {
	if commandExists("iptables") {
		for i := 0; i < 5; i++ {
			for _, comment := range []string{"MRTT_MANAGED", "WDTT_MANAGED"} {
				exec.Command("iptables", "-D", "FORWARD", "-i", iface, "-m", "comment", "--comment", comment, "-j", "ACCEPT").Run()
				exec.Command("iptables", "-D", "FORWARD", "-o", iface, "-m", "comment", "--comment", comment, "-j", "ACCEPT").Run()
			}
		}
		if err := runNATCmd("iptables", "-A", "FORWARD", "-i", iface, "-m", "comment", "--comment", "MRTT_MANAGED", "-j", "ACCEPT"); err != nil {
			return err
		}
		if err := runNATCmd("iptables", "-A", "FORWARD", "-o", iface, "-m", "comment", "--comment", "MRTT_MANAGED", "-j", "ACCEPT"); err != nil {
			return err
		}
		return nil
	}
	if commandExists("nft") {
		cmds := [][]string{
			{"add", "table", "inet", "mrtt"},
			{"add", "chain", "inet", "mrtt", "forward", "{ type filter hook forward priority 0; policy accept; }"},
			{"flush", "chain", "inet", "mrtt", "forward"},
			{"add", "rule", "inet", "mrtt", "forward", "iifname", iface, "accept"},
			{"add", "rule", "inet", "mrtt", "forward", "oifname", iface, "accept"},
		}
		for _, args := range cmds {
			if err := runNATCmd("nft", args...); err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("нет iptables/nft для правил FORWARD")
}
