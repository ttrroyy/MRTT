#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-3.0-only
# One cascade exit: a MRTT tunnel from this server to another VPS with its own
# routing table. mrtt-server puts each client into the table of its exit; while
# the tunnel is down that table holds only a blackhole, so traffic never leaks
# out through this server.
set -euo pipefail
umask 077

action=${1:-}
id=${2:-}
[[ $id =~ ^[a-f0-9]{8}$ ]] || { echo "error: bad exit id" >&2; exit 2; }
dir=/etc/mrtt-exit/$id
iface=mrtx$id
unit=mrtt-exit-$id.service
unit_path=/etc/systemd/system/$unit
exec 9>/run/lock/mrtt-exit-deploy
flock -x 9

table_of() { cat "$dir/table" 2>/dev/null || true; }

state() {
    local table
    table=$(table_of)
    if [[ -n $table ]] && systemctl is-active --quiet "$unit" &&
        ip -4 route show table "$table" | grep -Fq "default dev $iface" &&
        iptables -t nat -S "MRTTX$id" | grep -Fq -- "-j SNAT --to-source "; then
        echo active
    elif [[ -f /etc/systemd/system/$unit ]]; then
        echo blocked
    else
        echo disabled
    fi
}

remove_exit() {
    local table="$1"
    systemctl disable --now "$unit" 2>/dev/null || true
    if systemctl is-active --quiet "$unit"; then
        echo "error: не удалось остановить выход" >&2
        return 1
    fi
    rm -f -- "$unit_path"
    if [[ $table =~ ^2[0-9]{3}$ ]]; then
        ip -4 route del default dev "$iface" metric 10 table "$table" 2>/dev/null || true
        ip -4 route del blackhole default metric 32767 table "$table" 2>/dev/null || true
    fi
    iptables -t nat -D POSTROUTING -o "$iface" -m comment --comment "MRTT_EXIT_$id" -j "MRTTX$id" 2>/dev/null || true
    iptables -t nat -F "MRTTX$id" 2>/dev/null || true
    iptables -t nat -X "MRTTX$id" 2>/dev/null || true
    iptables -D FORWARD -o "$iface" -m comment --comment "MRTT_EXIT_$id" -j ACCEPT 2>/dev/null || true
    iptables -D FORWARD -i "$iface" -m comment --comment "MRTT_EXIT_$id" -j ACCEPT 2>/dev/null || true
    iptables -t mangle -D FORWARD -o "$iface" -p tcp --tcp-flags SYN,RST SYN -m comment --comment "MRTT_EXIT_$id" -j TCPMSS --clamp-mss-to-pmtu 2>/dev/null || true
    rm -rf -- "$dir"
    systemctl daemon-reload
}

case "$action" in
status)
    state
    exit
    ;;
credential)
    if [[ -s "$dir/password" ]]; then sha256sum -- "$dir/password" | cut -d ' ' -f1; fi
    exit
    ;;
quiesce)
    if [[ -f "$unit_path" ]]; then systemctl disable --now "$unit"; fi
    if systemctl is-active --quiet "$unit"; then exit 1; fi
    exit 0
    ;;
remove)
    remove_exit "$(table_of)"
    echo disabled
    exit
    ;;
install) ;;
*) echo "error: unknown action" >&2; exit 2 ;;
esac

staging=${3:-}
peer=${4:-}
device=${5:-}
[[ $staging =~ ^/etc/\.mrtt-exit\.[A-Za-z0-9]{8}$ && -d $staging && ! -L $staging ]]
[[ $peer =~ ^[A-Za-z0-9.-]+:[0-9]{1,5}$ ]]
[[ $device =~ ^mrtt-exit-[a-f0-9]{32}$ ]]
systemctl is-active --quiet mrtt || { echo "error: MRTT на этом сервере не запущен" >&2; exit 3; }
test -c /dev/net/tun
test -x "$staging/client" && test -s "$staging/password"
backup=""
previous_active=0
previous_enabled=0
committed=0
if [[ -f $unit_path ]]; then
    backup=$(mktemp -d /etc/.mrtt-exit-rollback.XXXXXXXX)
    if systemctl is-active --quiet "$unit"; then previous_active=1; fi
    if systemctl is-enabled --quiet "$unit"; then previous_enabled=1; fi
    cp -a -- "$dir" "$backup/state"
    cp -a -- "$unit_path" "$backup/unit"
    trap '
        status=$?
        if (( !committed )); then
            systemctl stop "$unit" || true
            if cp -a --remove-destination -- "$backup/state/." "$dir/" &&
               cp -a --remove-destination -- "$backup/unit" "$unit_path" &&
               systemctl daemon-reload &&
               { (( previous_enabled )) || systemctl disable "$unit"; } &&
               { (( !previous_active )) || systemctl start "$unit"; }; then
                echo "Предыдущая конфигурация выхода восстановлена" >&2
            else
                echo "Не удалось восстановить выход. Резервная копия: $backup" >&2
                exit 1
            fi
        fi
        rm -rf -- "$backup"
        exit "$status"
    ' EXIT
fi

# A free table per exit, kept across reinstalls of the same exit.
table=$(table_of)
if [[ -z $table ]]; then
    used=$(cat /etc/mrtt-exit/*/table 2>/dev/null || true)
    table=2001
    while grep -qx "$table" <<< "$used" || [[ -n $(ip -4 route show table "$table" 2>/dev/null || true) ]]; do
        table=$((table + 1))
        if (( table > 2999 )); then echo "error: no free cascade routing table" >&2; exit 1; fi
    done
fi
if [[ -z $backup ]]; then
    trap '
        status=$?
        if (( !committed )); then remove_exit "$table"; fi
        exit "$status"
    ' EXIT
fi
if (( previous_active )); then systemctl stop "$unit"; fi
install -d -m 0700 "$dir"
mv -fT -- "$staging/client" "$dir/client"
mv -fT -- "$staging/password" "$dir/password"
printf '%s\n' "$table" > "$dir/table"
printf '%s\n' "$peer" > "$dir/peer"

cat > "$dir/pre" <<PRE
#!/bin/sh
set -e
sysctl -qw net.ipv4.ip_forward=1
ip -4 route replace blackhole default metric 32767 table $table
iptables -t nat -N MRTTX$id 2>/dev/null || true
iptables -t nat -C POSTROUTING -o $iface -m comment --comment MRTT_EXIT_$id -j MRTTX$id 2>/dev/null ||
    iptables -t nat -I POSTROUTING 1 -o $iface -m comment --comment MRTT_EXIT_$id -j MRTTX$id
iptables -C FORWARD -o $iface -m comment --comment MRTT_EXIT_$id -j ACCEPT 2>/dev/null ||
    iptables -I FORWARD -o $iface -m comment --comment MRTT_EXIT_$id -j ACCEPT
iptables -C FORWARD -i $iface -m comment --comment MRTT_EXIT_$id -j ACCEPT 2>/dev/null ||
    iptables -I FORWARD -i $iface -m comment --comment MRTT_EXIT_$id -j ACCEPT
iptables -t mangle -C FORWARD -o $iface -p tcp --tcp-flags SYN,RST SYN -m comment --comment MRTT_EXIT_$id -j TCPMSS --clamp-mss-to-pmtu 2>/dev/null ||
    iptables -t mangle -A FORWARD -o $iface -p tcp --tcp-flags SYN,RST SYN -m comment --comment MRTT_EXIT_$id -j TCPMSS --clamp-mss-to-pmtu
PRE
# \$2 is the address the exit assigned; it is never put on the interface
# (it may equal a client of this server), traffic is SNATed to it instead.
cat > "$dir/up" <<UP
#!/bin/sh
set -e
ip -4 route del default dev $iface metric 10 table $table 2>/dev/null || true
case "\$2" in *[!0-9.]*|"") echo "bad exit address" >&2; exit 1 ;; esac
sysctl -qw net.ipv4.conf.$iface.rp_filter=2 net.ipv4.conf.$iface.src_valid_mark=1
iptables -t nat -F MRTTX$id
iptables -t nat -A MRTTX$id -j SNAT --to-source "\$2"
ip -4 route replace default dev $iface metric 10 table $table
UP
cat > "$dir/down" <<DOWN
#!/bin/sh
ip -4 route del default dev $iface metric 10 table $table 2>/dev/null || true
DOWN
chmod 0700 "$dir/pre" "$dir/up" "$dir/down"

cat > "$unit_path" <<UNIT
[Unit]
Description=MRTT cascade exit $id ($peer)
Wants=network-online.target
After=network-online.target mrtt.service

[Service]
ExecStartPre=$dir/pre
ExecStart=$dir/client -peer $peer -device-id $device -cascade-tun $iface -cascade-hook $dir/up -cascade-password-file $dir/password
ExecStopPost=$dir/down
Restart=always
RestartSec=5s
UMask=0077

[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload
systemctl enable "$unit" >/dev/null 2>&1
systemctl restart "$unit"
for _ in $(seq 1 25); do
    if [[ $(state) == active ]]; then
        committed=1
        printf 'EXIT_TABLE %s\nactive\n' "$table"
        exit 0
    fi
    sleep 1
done
echo blocked
exit 1
