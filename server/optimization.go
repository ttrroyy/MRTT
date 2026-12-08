package main

import "log"

// ==================== Оптимизация ====================

func enableBBR() {
	log.Println("[SYS] Применяю настройки TCP сетевого пространства")
	cmds := [][]string{
		{"sysctl", "-w", "net.core.default_qdisc=fq"},
		{"sysctl", "-w", "net.ipv4.tcp_congestion_control=bbr"},
		{"sysctl", "-w", "net.core.rmem_max=25165824"},
		{"sysctl", "-w", "net.core.wmem_max=25165824"},
		{"sysctl", "-w", "net.ipv4.tcp_rmem=4096 87380 25165824"},
		{"sysctl", "-w", "net.ipv4.tcp_wmem=4096 65536 25165824"},
	}
	for _, cmd := range cmds {
		if out, err := runCmd(cmd[0], cmd[1:]...); err != nil {
			log.Printf("[SYS] %s: %v (%s)", cmd[2], err, out)
		} else {
			log.Printf("[SYS] %s", out)
		}
	}
}
