#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-3.0-only
set -euo pipefail

if [[ ($# != 5 && $# != 6) || ! $2 =~ ^[a-zA-Z0-9_-]{1,15}$ || ! $3 =~ ^[a-zA-Z0-9_-]{1,15}$ ||
      $2 = "$3" || ! $4 =~ ^[1-9][0-9]{0,8}$ || ! $5 =~ ^[1-9][0-9]{0,4}$ ]] ||
   (( $4 <= 255 || $5 >= 32765 )); then
    echo "Usage: $0 {guard|up|down|remove} MRTT_TUN EXIT_TUN ROUTE_TABLE RULE_PRIORITY [EXIT_ADDRESS]" >&2
    exit 2
fi

action=$1 ingress=$2 egress=$3 table=$4 priority=$5 address=${6:-}
chain=MRTTCASCADE

valid_ipv4() {
    local ip=$1 octet
    [[ $ip =~ ^([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})$ ]] || return 1
    for octet in "${BASH_REMATCH[1]}" "${BASH_REMATCH[2]}" "${BASH_REMATCH[3]}" "${BASH_REMATCH[4]}"; do
        [[ $octet =~ ^(0|[1-9][0-9]{0,2})$ ]] && (( octet <= 255 )) || return 1
    done
}

# Fail closed if the exit vanishes. The rule and its blackhole survive
# the exit client stopping; only remove restores normal forwarding.
case "$action" in
    guard|up)
        existing=$(ip -4 rule show pref "$priority")
        if [[ -n $existing ]]; then
            # If the ingress is absent, iproute2 displays the rule as detached.
            clean=${existing// \[detached\]/}
            read -r -a tokens <<< "$clean"
            matched=0
            rule_table=""
            if [[ ${#tokens[@]} -eq 5 && ${tokens[0]} == "${priority}:" &&
                  ${tokens[1]} == "iif" && ${tokens[2]} == "$ingress" && ${tokens[3]} == "lookup" ]]; then
                rule_table=${tokens[4]}
                matched=1
            elif [[ ${#tokens[@]} -eq 7 && ${tokens[0]} == "${priority}:" &&
                    ${tokens[1]} == "from" && ${tokens[2]} == "all" &&
                    ${tokens[3]} == "iif" && ${tokens[4]} == "$ingress" && ${tokens[5]} == "lookup" ]]; then
                rule_table=${tokens[6]}
                matched=1
            fi
            if (( matched )) && [[ $rule_table != "$table" ]]; then
                mapped=$(awk -v t="$table" -v n="$rule_table" '!/^[[:space:]]*#/ && $1 == t && $2 == n { print $1; exit }' /etc/iproute2/rt_tables /etc/iproute2/rt_tables.d/*.conf 2>/dev/null || true)
                [[ $mapped == "$table" ]] || matched=0
            fi
            if (( ! matched )); then
                echo "Routing priority $priority is already in use" >&2
                exit 1
            fi
        fi
        ip -4 route replace blackhole default metric 32767 table "$table"
        if [[ -z $existing ]]; then
            ip -4 rule add pref "$priority" iif "$ingress" table "$table"
        fi
        if [[ $action == guard ]]; then
            exit 0
        fi
        # The exit accepts only the IPv4 address it assigned. The client keeps it off the
        # interface (it may equal a client of this server), so traffic is SNATed to it.
        valid_ipv4 "$address" || {
            echo "The cascade exit address is missing or invalid" >&2
            exit 1
        }
        iptables -w -t nat -D POSTROUTING -o "$egress" -m comment --comment MRTT_CASCADE -j MASQUERADE 2>/dev/null || true
        iptables -w -t nat -N "$chain" 2>/dev/null || true
        iptables -w -t nat -C POSTROUTING -o "$egress" -m comment --comment MRTT_CASCADE -j "$chain" 2>/dev/null ||
            iptables -w -t nat -I POSTROUTING 1 -o "$egress" -m comment --comment MRTT_CASCADE -j "$chain"
        iptables -w -t nat -F "$chain"
        iptables -w -t nat -A "$chain" -j SNAT --to-source "$address"
        sysctl -qw "net.ipv4.conf.$egress.rp_filter=2"
        ip -4 route replace default dev "$egress" metric 10 table "$table"
        ;;
    down)
        ip -4 route del default dev "$egress" metric 10 table "$table" 2>/dev/null || true
        ;;
    remove)
        iptables -w -t nat -D POSTROUTING -o "$egress" -m comment --comment MRTT_CASCADE -j MASQUERADE 2>/dev/null || true
        iptables -w -t nat -D POSTROUTING -o "$egress" -m comment --comment MRTT_CASCADE -j "$chain" 2>/dev/null || true
        iptables -w -t nat -F "$chain" 2>/dev/null || true
        iptables -w -t nat -X "$chain" 2>/dev/null || true
        ip -4 rule del pref "$priority" iif "$ingress" table "$table" 2>/dev/null || true
        ip -4 route del default dev "$egress" metric 10 table "$table" 2>/dev/null || true
        ip -4 route del blackhole default metric 32767 table "$table" 2>/dev/null || true
        ;;
    *)
        echo "Unknown action: $action" >&2
        exit 2
        ;;
esac
