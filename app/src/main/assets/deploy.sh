#!/bin/bash
# SPDX-License-Identifier: GPL-3.0-only
# ==============================================================================
#  MRTT Server — установщик для VPS
#  Поддержка: Debian 11+, Ubuntu 20.04+, CentOS/RHEL/Fedora/AlmaLinux/Rocky
#  Порты: 56000/udp (MRTT), 56002/tcp (панель и выдача TURN), 53/udp (MDTT)
#  Подсеть клиентов: 10.77.0.0/16 на mrttraw0
# ==============================================================================
set -uo pipefail
readonly UPLOAD_DIR="${MRTT_UPLOAD_DIR:-/tmp}"

readonly SCRIPT_VERSION="1.8"
readonly LOG_FILE="/var/log/mrtt-install.log"
readonly DTLS_PORT="${MRTT_DTLS_PORT:-56000}"
readonly SSH_PORT="${MRTT_SSH_PORT:-22}"
readonly ADMIN_PORT="${MRTT_ADMIN_PORT:-56002}"
# Пусто = выключено. Отдельный UDP-порт для клиентов MRTT.
readonly RAW_PORT="${MRTT_RAW_PORT:-}"
readonly DNS_SERVERS="${MRTT_DNS_SERVERS:-1.1.1.1,1.0.0.1}"
# Домен MDTT для выдачи TURN; пусто — MDTT не ставится.
readonly DNS_TUNNEL_DOMAIN="${MRTT_DNS_TUNNEL_DOMAIN:-}"
# 1 = сервер работает в Docker-контейнере (сеть хоста), 0 = обычная служба.
readonly USE_DOCKER="${MRTT_DOCKER:-0}"
readonly DOCKER_NAME="mrtt-server"
readonly DOCKER_IMAGE="mrtt-server:local"
readonly DOCKER_DIR="/var/lib/mrtt-docker"
readonly MRTT_IFACE="mrttraw0"
readonly MRTT_CONFIG_DIR="/etc/mrtt"
readonly MRTT_ACCESS_DB="passwords.json"
readonly IPT_COMMENT="MRTT_MANAGED"
readonly IPT_MIRROR_COMMENT="MRTT_MIRRORED"

validate_port() {
    local name="$1" value="$2"
    case "$value" in
        ''|*[!0-9]*) die "$name должен быть числом от 1 до 65535, получено: $value" ;;
    esac
    if [ "$value" -lt 1 ] || [ "$value" -gt 65535 ]; then
        die "$name должен быть в диапазоне 1..65535, получено: $value"
    fi
}

validate_dns_servers() {
    local old_ifs="$IFS" item octet
    IFS=','
    for item in $DNS_SERVERS; do
        case "$item" in
            ''|*[!0-9.]*) IFS="$old_ifs"; die "DNS должен быть IPv4-адресом: $item" ;;
        esac
        IFS='.' read -r o1 o2 o3 o4 extra <<< "$item"
        [ -n "${o1:-}" ] && [ -n "${o2:-}" ] && [ -n "${o3:-}" ] && [ -n "${o4:-}" ] && [ -z "${extra:-}" ] || {
            IFS="$old_ifs"; die "Некорректный DNS IPv4: $item"
        }
        for octet in "$o1" "$o2" "$o3" "$o4"; do
            [ "$octet" -ge 0 ] 2>/dev/null && [ "$octet" -le 255 ] 2>/dev/null || {
                IFS="$old_ifs"; die "Некорректный DNS IPv4: $item"
            }
        done
        IFS=','
    done
    IFS="$old_ifs"
}

# ─── Цвета ───────────────────────────────────────────────────────────────────
C_GREEN=''; C_YELLOW=''; C_RED=''
C_CYAN='';  C_BOLD='';      C_NC=''

log_line() {
    local msg="$1"
    echo -e "$msg"
    if [ -w "$LOG_FILE" ] || { [ ! -e "$LOG_FILE" ] && [ -w "$(dirname "$LOG_FILE")" ]; }; then
        echo -e "$msg" >> "$LOG_FILE" 2>/dev/null || true
    fi
}

log_info()  { log_line "${C_GREEN}[✓]${C_NC} $*"; }
log_warn()  { log_line "${C_YELLOW}[!]${C_NC} $*"; }
log_error() { log_line "${C_RED}[✗]${C_NC} $*"; }
log_step()  { log_line "${C_CYAN}[►]${C_NC} ${C_BOLD}$*${C_NC}"; }

die() { log_error "$*"; exit 1; }

prog() { echo "MRTT_PROGRESS|$1|$2"; }

# ─── Проверка root ────────────────────────────────────────────────────────────
check_root() {
    if [ "$(id -u)" -ne 0 ]; then
        die "Скрипт должен быть запущен от root. Если sudo отсутствует, зайдите под root и запустите: bash $0 $*"
    fi
}

# ─── Определение ОС ──────────────────────────────────────────────────────────
OS_ID="" ; PKG_MGR=""

detect_os() {
    log_step "Определение операционной системы..."
    if [ ! -f /etc/os-release ]; then
        die "Файл /etc/os-release не найден."
    fi
    . /etc/os-release
    OS_ID="${ID:-unknown}"
    case "$OS_ID" in
        ubuntu|debian|linuxmint|pop)     PKG_MGR="apt" ;;
        centos|rhel|rocky|almalinux|oracle) PKG_MGR="yum"
            command -v dnf &>/dev/null && PKG_MGR="dnf" ;;
        fedora)                          PKG_MGR="dnf" ;;
        arch|manjaro|endeavouros)        PKG_MGR="pacman" ;;
        *) die "Неподдерживаемый дистрибутив: $OS_ID" ;;
    esac
    log_info "ОС: ${PRETTY_NAME:-$OS_ID} | PM: $PKG_MGR"
}

# ─── Пакеты ──────────────────────────────────────────────────────────────────
pkg_update_done=0

pkg_update() {
    [ "$pkg_update_done" = "1" ] && return 0
    log_step "Обновление индексов пакетов..."
    case "$PKG_MGR" in
        apt)
            export DEBIAN_FRONTEND=noninteractive
            apt-get update -y >>"$LOG_FILE" 2>&1 || log_warn "apt update завершился с ошибкой, пробую продолжить"
            ;;
        dnf)    dnf makecache -y >>"$LOG_FILE" 2>&1 || true ;;
        yum)    yum makecache -y >>"$LOG_FILE" 2>&1 || true ;;
        pacman) pacman -Sy --noconfirm >>"$LOG_FILE" 2>&1 || true ;;
    esac
    pkg_update_done=1
}

pkg_install() {
    [ "$#" -eq 0 ] && return 0
    case "$PKG_MGR" in
        apt)
            export DEBIAN_FRONTEND=noninteractive
            apt-get install -y -qq "$@" >>"$LOG_FILE" 2>&1
            ;;
        dnf)    dnf install -y "$@" >>"$LOG_FILE" 2>&1 ;;
        yum)    yum install -y "$@" >>"$LOG_FILE" 2>&1 ;;
        pacman) pacman -S --noconfirm --needed "$@" >>"$LOG_FILE" 2>&1 ;;
    esac
}

install_prerequisites() {
    prog 0.08 "Пакеты..."
    pkg_update
    log_step "Установка базовых зависимостей..."

    case "$PKG_MGR" in
        apt)
            pkg_install ca-certificates openssl iproute2 iptables nftables procps psmisc || \
                log_warn "Часть apt-пакетов не установилась, продолжаю с доступными утилитами"
            ;;
        dnf|yum)
            pkg_install ca-certificates openssl iproute iptables nftables procps-ng psmisc || \
                log_warn "Часть rpm-пакетов не установилась, продолжаю с доступными утилитами"
            ;;
        pacman)
            pkg_install ca-certificates openssl iproute2 iptables nftables procps-ng psmisc || \
                log_warn "Часть pacman-пакетов не установилась, продолжаю с доступными утилитами"
            ;;
    esac
}

require_runtime_tools() {
    command -v ip >/dev/null 2>&1 || die "Команда ip не найдена. Установите iproute2/iproute."
    command -v ss >/dev/null 2>&1 || die "Команда ss не найдена. Установите iproute2/iproute."
    command -v systemctl >/dev/null 2>&1 || die "systemctl не найден. Нужен VPS с systemd."
}

check_install_inputs() {
    [ -s "$UPLOAD_DIR/mrtt-server" ] || die "Серверный бинарник не загружен. Повторите установку из нового приложения."
    [ -s "$UPLOAD_DIR/mrtt-admin.token" ] || die "Токен панели не загружен."
    [ -s "$UPLOAD_DIR/mrtt-main.password" ] || die "Пароль владельца не загружен."
    if ! is_mrtt10_installed && { [ -e "$MRTT_CONFIG_DIR/max-accounts" ] || [ -e "$MRTT_CONFIG_DIR/max.key" ]; }; then
        [ -d "$MRTT_CONFIG_DIR/max-accounts" ] && [ -s "$MRTT_CONFIG_DIR/max.key" ] &&
            [ -s "$MRTT_CONFIG_DIR/turn-bindings.json" ] ||
            die "Для MAX нужны max-accounts, max.key и turn-bindings.json в $MRTT_CONFIG_DIR."
    fi
    # Порты занятой нами же службой (текущей или прежней сборки) не мешают.
    local old_pid
    old_pid=$(systemctl show --property=MainPID --value mrtt.service 2>/dev/null || true)
    # В Docker порты держит процесс контейнера, а не клиент docker из службы.
    if command -v docker >/dev/null 2>&1 && timeout 5 docker inspect "$DOCKER_NAME" >/dev/null 2>&1; then
        old_pid=$(timeout 5 docker inspect -f '{{.State.Pid}}' "$DOCKER_NAME" 2>/dev/null || true)
    fi
    is_mrtt10_installed && old_pid=""
    if is_old_mrtt_build; then
        old_pid=$(systemctl show --property=MainPID --value wdtt.service 2>/dev/null || true)
    fi
    check_listener udp "$DTLS_PORT" "$old_pid"
    check_listener tcp "$DTLS_PORT" "$old_pid"
    check_listener tcp "$ADMIN_PORT" "$old_pid"
    [ -z "$RAW_PORT" ] || check_listener udp "$RAW_PORT" "$old_pid"
}

check_listener() {
    local protocol="$1" port="$2" allowed_pid="$3" listeners line
    listeners=$(ss -H -lnp "--$protocol" "sport = :$port") || die "Не удалось проверить порт $port/$protocol"
    while IFS= read -r line; do
        [ -n "$line" ] || continue
        if [ -z "$allowed_pid" ] || [ "$allowed_pid" = 0 ] || [[ "$line" != *"pid=$allowed_pid,"* ]]; then
            die "Порт $port/$protocol уже занят. Выберите другой порт или остановите старый сервис после резервного копирования."
        fi
    done <<< "$listeners"
}

# ─── Автоопределение WAN-интерфейса ──────────────────────────────────────────
detect_wan_interface() {
    local iface=""
    iface=$(ip route show default 2>/dev/null | head -1 | awk '{for(i=1;i<=NF;i++) if($i=="dev") print $(i+1)}')
    [ -z "$iface" ] && iface=$(ip -4 addr show scope global 2>/dev/null | grep -oP '(?<=dev )\S+' | head -1)
    [ -z "$iface" ] && iface=$(ls /sys/class/net/ | grep -v lo | head -1)
    echo "$iface"
}

# ─── Firewall helpers ────────────────────────────────────────────────────────
FW_BACKEND=""

iptables_add_input() {
    local proto="$1" port="$2" comment="$3"
    [ "$FW_BACKEND" = "iptables" ] || return 0
    case "$proto:$port" in
        tcp:[0-9]*|udp:[0-9]*) ;;
        *) return 0 ;;
    esac
    [ "$port" -ge 1 ] 2>/dev/null && [ "$port" -le 65535 ] 2>/dev/null || return 0
    iptables -C INPUT -p "$proto" --dport "$port" -m comment --comment "$comment" -j ACCEPT 2>/dev/null || \
        iptables -I INPUT -p "$proto" --dport "$port" -m comment --comment "$comment" -j ACCEPT 2>/dev/null || true
}

mirror_port_to_iptables() {
    local proto="$1" port="$2" source="$3"
    iptables_add_input "$proto" "$port" "$IPT_MIRROR_COMMENT"
    log_info "iptables: сохранён доступ $port/$proto из $source"
}

mirror_existing_firewall_ports_to_iptables() {
    [ "$FW_BACKEND" = "iptables" ] || return 0
    local tmp
    tmp="$(mktemp)"

    if command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | grep -qi "Status: active"; then
        log_info "UFW активен: переношу разрешённые tcp/udp порты в iptables"
        LC_ALL=C ufw status 2>/dev/null | sed -nE 's#^([0-9]{1,5})/(tcp|udp)[[:space:]]+ALLOW( IN)?[[:space:]]+Anywhere[[:space:]]*$#\2 \1 ufw#p' >> "$tmp" || true
    fi

    if command -v nft >/dev/null 2>&1; then
        local nft_ports
        nft_ports="$(nft -a list ruleset 2>/dev/null | awk '
            /^[[:space:]]*chain[[:space:]]+/ { skip_chain = 0; next }
            /hook[[:space:]]+(output|forward|prerouting|postrouting)/ { skip_chain = 1; next }
            skip_chain { next }
            /(^|[[:space:]])saddr[[:space:]]/ || /(^|[[:space:]])iif(name)?[[:space:]]+"?lo"?([[:space:]]|$)/ || /(^|[[:space:]])daddr[[:space:]]+(127\.|::1)/ { next }
            /(tcp|udp)[[:space:]]+dport[[:space:]]+[0-9]{1,5}[[:space:]].*accept/ { print }
        ' | sed -nE 's/.*(tcp|udp)[[:space:]]+dport[[:space:]]+([0-9]{1,5})[[:space:]].*accept.*/\1 \2 nft/p' | sort -u || true)"
        if [ -n "$nft_ports" ]; then
            log_info "nftables найден: переношу простые accept dport правила в iptables"
            printf '%s\n' "$nft_ports" >> "$tmp"
        fi
    fi

    if [ -s "$tmp" ]; then
        sort -u "$tmp" | while read -r proto port source; do
            mirror_port_to_iptables "$proto" "$port" "$source"
        done
    else
        log_info "UFW/nftables разрешённых tcp/udp портов для переноса не найдено"
    fi
    rm -f "$tmp"
}

detect_firewall() {
    if ! command -v iptables &>/dev/null; then
        log_warn "iptables не найден. Пытаюсь установить firewall-пакеты..."
        pkg_update
        pkg_install iptables nftables || true
    fi
    if command -v iptables &>/dev/null; then
        FW_BACKEND="iptables"
        log_info "Firewall backend: iptables (принудительно)"
        mirror_existing_firewall_ports_to_iptables
    else
        FW_BACKEND="none"
        log_warn "iptables не найден. Установка продолжится, но NAT/firewall нужно настроить вручную."
    fi
}

# ─── Firewall-абстракция ─────────────────────────────────────────────────────
ensure_nft_mrtt() {
    nft add table inet mrtt 2>/dev/null || true
    nft add chain inet mrtt input '{ type filter hook input priority 0; policy accept; }' 2>/dev/null || true
    nft add chain inet mrtt forward '{ type filter hook forward priority 0; policy accept; }' 2>/dev/null || true
}

fw_add_input_udp() {
    local port="$1"
    case "$FW_BACKEND" in
        iptables)
            iptables -C INPUT -p udp --dport "$port" -m comment --comment "$IPT_COMMENT" -j ACCEPT 2>/dev/null || \
                iptables -I INPUT -p udp --dport "$port" -m comment --comment "$IPT_COMMENT" -j ACCEPT 2>/dev/null || true
            ;;
        nft)
            ensure_nft_mrtt
            nft add rule inet mrtt input udp dport "$port" accept 2>/dev/null || true
            ;;
        none) ;;
    esac
}

fw_add_input_tcp() {
    local port="$1"
    case "$FW_BACKEND" in
        iptables)
            iptables -C INPUT -p tcp --dport "$port" -m comment --comment "$IPT_COMMENT" -j ACCEPT 2>/dev/null || \
                iptables -I INPUT -p tcp --dport "$port" -m comment --comment "$IPT_COMMENT" -j ACCEPT 2>/dev/null || true
            ;;
        nft)
            ensure_nft_mrtt
            nft add rule inet mrtt input tcp dport "$port" accept 2>/dev/null || true
            ;;
        none) ;;
    esac
}

fw_add_input_udp_range() {
    local from="$1" to="$2"
    case "$FW_BACKEND" in
        iptables|nft) log_warn "Пропускаю широкий UDP range $from-$to: это не изолировано и может влиять на чужие сервисы." ;;
        none) ;;
    esac
}

fw_add_forward() {
    local tunnel_iface="$1"
    case "$FW_BACKEND" in
        iptables)
            iptables -C FORWARD -i "$tunnel_iface" -m comment --comment "$IPT_COMMENT" -j ACCEPT 2>/dev/null || \
                iptables -I FORWARD -i "$tunnel_iface" -m comment --comment "$IPT_COMMENT" -j ACCEPT 2>/dev/null || true
            iptables -C FORWARD -o "$tunnel_iface" -m comment --comment "$IPT_COMMENT" -j ACCEPT 2>/dev/null || \
                iptables -I FORWARD -o "$tunnel_iface" -m comment --comment "$IPT_COMMENT" -j ACCEPT 2>/dev/null || true
            ;;
        nft)
            ensure_nft_mrtt
            nft add rule inet mrtt forward iifname "$tunnel_iface" accept 2>/dev/null || true
            nft add rule inet mrtt forward oifname "$tunnel_iface" accept 2>/dev/null || true
            ;;
        none) ;;
    esac
}

fw_add_masquerade() {
    local iface="$1" subnet="$2"
    case "$FW_BACKEND" in
        iptables)
            iptables -t nat -C POSTROUTING -s "$subnet" -o "$iface" -m comment --comment "$IPT_COMMENT" -j MASQUERADE 2>/dev/null || \
                iptables -t nat -A POSTROUTING -s "$subnet" -o "$iface" -m comment --comment "$IPT_COMMENT" -j MASQUERADE 2>/dev/null || true
            ;;
        nft)
            nft add table ip mrtt 2>/dev/null || true
            nft add chain ip mrtt postrouting '{ type nat hook postrouting priority 100; }' 2>/dev/null || true
            nft add rule ip mrtt postrouting ip saddr "$subnet" oifname "$iface" masquerade 2>/dev/null || true
            ;;
        none) ;;
    esac
}

fw_add_mss_clamping() {
    local subnet="$1"
    case "$FW_BACKEND" in
        iptables)
            # Только для подсети MRTT
            iptables -t mangle -C FORWARD -s "$subnet" -p tcp -m tcp --tcp-flags SYN,RST SYN -m comment --comment "$IPT_COMMENT" -j TCPMSS --clamp-mss-to-pmtu 2>/dev/null || \
                iptables -t mangle -I FORWARD -s "$subnet" -p tcp -m tcp --tcp-flags SYN,RST SYN -m comment --comment "$IPT_COMMENT" -j TCPMSS --clamp-mss-to-pmtu 2>/dev/null || true
            iptables -t mangle -C FORWARD -d "$subnet" -p tcp -m tcp --tcp-flags SYN,RST SYN -m comment --comment "$IPT_COMMENT" -j TCPMSS --clamp-mss-to-pmtu 2>/dev/null || \
                iptables -t mangle -I FORWARD -d "$subnet" -p tcp -m tcp --tcp-flags SYN,RST SYN -m comment --comment "$IPT_COMMENT" -j TCPMSS --clamp-mss-to-pmtu 2>/dev/null || true
            ;;
        nft)
            nft add table inet mrtt_mangle 2>/dev/null || true
            nft add chain inet mrtt_mangle forward '{ type filter hook forward priority -150; policy accept; }' 2>/dev/null || true
            nft add rule inet mrtt_mangle forward ip saddr "$subnet" tcp flags syn tcp option maxseg size set rt mtu 2>/dev/null || true
            nft add rule inet mrtt_mangle forward ip daddr "$subnet" tcp flags syn tcp option maxseg size set rt mtu 2>/dev/null || true
            ;;
        none) ;;
    esac
}

fw_add_established() {
    return 0
}

# Удаляет правила iptables с пометкой в цепочке (с конца, чтобы номера не съезжали).
delete_marked_rules() {
    local table="$1" chain="$2" marker="$3" numbers number
    command -v iptables >/dev/null 2>&1 || return 0
    numbers=$(iptables -t "$table" -S "$chain" 2>/dev/null | awk -v c="$chain" -v m="--comment $marker" '
        $1 == "-A" && $2 == c { n++; if (index($0, m " ") || substr($0, length($0) - length(m) + 1) == m) hit[++h] = n }
        END { for (i = h; i >= 1; i--) print hit[i] }') || return 0
    for number in $numbers; do
        iptables -t "$table" -D "$chain" "$number" 2>/dev/null || true
    done
}

delete_marked_rules_everywhere() {
    local marker table chain
    for marker in "$@"; do
        for table in filter nat mangle; do
            for chain in INPUT FORWARD PREROUTING POSTROUTING OUTPUT; do
                delete_marked_rules "$table" "$chain" "$marker"
            done
        done
    done
}

fw_cleanup_mrtt_rules() {
    delete_marked_rules_everywhere "$IPT_COMMENT" MRTT_RAW_MANAGED "$IPT_MIRROR_COMMENT"
    if command -v nft >/dev/null 2>&1; then
        nft delete table ip mrtt 2>/dev/null || true
        nft delete table inet mrtt 2>/dev/null || true
        nft delete table inet mrtt_mangle 2>/dev/null || true
        nft delete table ip mrttraw 2>/dev/null || true
        nft delete table inet mrttraw_mangle 2>/dev/null || true
    fi
}

cleanup_config_dir_keep_access_db() {
    [ -d "$MRTT_CONFIG_DIR" ] || return 0
    find "$MRTT_CONFIG_DIR" -mindepth 1 -maxdepth 1 ! -name "$MRTT_ACCESS_DB" -exec rm -rf {} + 2>/dev/null || true
    [ -f "$MRTT_CONFIG_DIR/$MRTT_ACCESS_DB" ] && chmod 600 "$MRTT_CONFIG_DIR/$MRTT_ACCESS_DB" 2>/dev/null || true
}

# ══════════════════════════════════════════════════════════════════════════════
#  MRTT SERVER DEPLOYMENT
# ══════════════════════════════════════════════════════════════════════════════

# Сервер MRTT 1.0: своя служба mrtt (бинарник /usr/local/bin/mrtt) или
# Docker-контейнер, база /etc/mrtt/mrtt.db.
is_mrtt10_installed() {
    [ -e /etc/mrtt/mrtt.db ] && return 0
    # Служба текущей сборки (обычная или в Docker) запускает mrtt-server.
    systemctl cat mrtt.service 2>/dev/null | grep -q 'mrtt-server' && return 1
    systemctl cat mrtt.service 2>/dev/null | grep -Eq '^ExecStart=.*(/usr/local/bin/mrtt([[:space:]]|$)|/usr/local/lib/mrtt/|docker)' && return 0
    command -v docker >/dev/null 2>&1 && timeout 5 docker inspect mrtt >/dev/null 2>&1
}

# Прежние сборки 1.1 ставились службой wdtt с ключом -native-only. Служба
# wdtt без него — это qWDTT, её не трогаем.
is_old_mrtt_build() {
    systemctl cat wdtt.service 2>/dev/null | grep -Eq '^ExecStart=/usr/local/bin/wdtt-server .*-native-only'
}

backup_dir() {
    local from="$1" to="$2"
    [ -d "$from" ] || return 0
    [ -e "$to" ] && to="${to}-$(date +%Y%m%d%H%M%S)"
    mv -T -- "$from" "$to" && chmod 0700 "$to" && echo "✓ Данные $from сохранены в $to"
}

# Заменяет сервер MRTT 1.0: его службы останавливаются, данные переносятся в
# резервную копию (не удаляются), имена освобождаются для 1.1.
replace_mrtt10() {
    is_mrtt10_installed || return 0
    echo "♻️  Найден сервер MRTT 1.0: заменяю его на 1.1 (данные сохраняются в резервной копии)"
    local unit
    if command -v docker >/dev/null 2>&1; then
        timeout 20 docker rm -f mrtt >/dev/null 2>&1 || true
    fi
    for unit in mrtt.service mrtt-cascade.service mrtt-letsencrypt.timer mrtt-letsencrypt.service mrtt-docker-prereq.service; do
        systemctl disable --now "$unit" >/dev/null 2>&1 || true
        rm -f "/etc/systemd/system/$unit"
    done
    rm -rf /etc/systemd/system/mrtt.service.d
    rm -f /etc/systemd/system/docker.service.requires/mrtt-docker-prereq.service \
        /etc/systemd/system/docker.service.wants/mrtt-docker-prereq.service /etc/cron.d/mrtt-letsencrypt
    systemctl daemon-reload
    ip link del mrtt1 2>/dev/null || true
    delete_marked_rules_everywhere MRTT_MANAGED MRTT_MIRRORED MRTT_TPROXY MRTT_LOCAL_SOCKS \
        MRTT_LOCAL_SOCKS_MARK MRTT_SOCKS MRTT_CASCADE_NO_QUIC
    rm -f /usr/local/bin/mrtt /usr/local/bin/mrtt-cascade /usr/local/lib/mrtt-letsencrypt-renew.sh \
        /usr/local/bin/hev-socks5-tunnel /usr/local/bin/hev-socks5-server /etc/sysctl.d/99-mrtt-udp-buffers.conf
    rm -rf /run/mrtt /usr/local/lib/mrtt /var/lib/mrtt /opt/mrtt-certbot
    backup_dir /etc/mrtt /etc/mrtt-1.0-backup
    backup_dir /etc/mrtt-cascade /etc/mrtt-cascade-1.0-backup
}

# Переносит установку прежней сборки (служба wdtt, /etc/wdtt) на имена MRTT.
migrate_old_build() {
    is_old_mrtt_build || return 0
    echo "♻️  Переношу прежнюю установку MRTT на новые имена"
    systemctl disable --now wdtt.service >/dev/null 2>&1 || true
    rm -f /etc/systemd/system/wdtt.service
    if [ -f /etc/systemd/system/wdtt.service.d/90-mrtt-cascade.conf ]; then
        install -d -m 0755 /etc/systemd/system/mrtt.service.d
        mv -f /etc/systemd/system/wdtt.service.d/90-mrtt-cascade.conf /etc/systemd/system/mrtt.service.d/
    fi
    rm -rf /etc/systemd/system/wdtt.service.d
    # Выходы каскада и MDTT запускались после службы wdtt.
    sed -i 's/ wdtt\.service/ mrtt.service/' /etc/systemd/system/mrtt-exit-*.service /etc/systemd/system/mdtt.service 2>/dev/null || true
    systemctl daemon-reload
    ip link del wdtt0 2>/dev/null || true
    # Службы wdtt больше нет, поэтому правила с пометками WDTT_* принадлежат ей.
    delete_marked_rules_everywhere WDTT_MANAGED WDTT_RAW_MANAGED WDTT_WG_INTERNAL WDTT_MIRRORED
    if command -v nft >/dev/null 2>&1; then
        nft delete table ip wdtt 2>/dev/null || true
        nft delete table inet wdtt 2>/dev/null || true
        nft delete table inet wdtt_mangle 2>/dev/null || true
    fi
    if [ -d /etc/wdtt ] && [ ! -e "$MRTT_CONFIG_DIR" ]; then
        mv -T /etc/wdtt "$MRTT_CONFIG_DIR"
    fi
    rm -f /usr/local/bin/wdtt-server /etc/sysctl.d/99-wdtt.conf
}

# ─── Docker ──────────────────────────────────────────────────────────────────
remove_docker_container() {
    command -v docker >/dev/null 2>&1 || return 0
    timeout 30 docker rm -f "$DOCKER_NAME" >/dev/null 2>&1 || true
}

# Ставит Docker из пакетов дистрибутива и собирает образ с сервером и сетевыми утилитами.
setup_docker_runtime() {
    prog 0.65 "Docker..."
    echo "🐳 Подготовка Docker..."
    [ -c /dev/net/tun ] || die "На VPS нет /dev/net/tun: контейнер не сможет создать туннель"
    if ! command -v docker >/dev/null 2>&1; then
        pkg_update
        case "$PKG_MGR" in
            apt)     pkg_install docker.io ;;
            dnf|yum) pkg_install docker || pkg_install moby-engine ;;
            pacman)  pkg_install docker ;;
        esac
        command -v docker >/dev/null 2>&1 || die "Не удалось установить Docker из пакетов дистрибутива"
    fi
    systemctl enable --now docker >>"$LOG_FILE" 2>&1 || die "Не удалось запустить Docker"
    # Правила NAT ставит сервер: iptables в контейнере должен совпадать с хостом.
    local ipt=nft
    iptables -V 2>/dev/null | grep -q legacy && ipt=legacy
    install -d -m 0700 "$DOCKER_DIR"
    install -m 0755 /usr/local/bin/mrtt-server "$DOCKER_DIR/mrtt-server"
    cat > "$DOCKER_DIR/Dockerfile" << DOCKERFILE
FROM debian:stable-slim
RUN apt-get update && apt-get install -y --no-install-recommends iptables nftables iproute2 ca-certificates \\
    && rm -rf /var/lib/apt/lists/* && update-alternatives --set iptables /usr/sbin/iptables-${ipt}
COPY mrtt-server /usr/local/bin/mrtt-server
ENTRYPOINT ["/usr/local/bin/mrtt-server"]
DOCKERFILE
    timeout 900 docker build -q -t "$DOCKER_IMAGE" "$DOCKER_DIR" >>"$LOG_FILE" 2>&1 || die "Не удалось собрать образ Docker (см. $LOG_FILE)"
    echo "✓ Образ $DOCKER_IMAGE собран"
}

# ─── Очистка прежней установки MRTT ──────────────────────────────────────────
mrtt_cleanup() {
    prog 0.05 "Очистка..."
    echo "🧹 Очистка прежней установки MRTT..."
    replace_mrtt10
    migrate_old_build

    systemctl stop mrtt 2>/dev/null || true
    remove_docker_container
    rm -f /etc/systemd/system/mrtt.service 2>/dev/null || true
    systemctl daemon-reload 2>/dev/null || true
    ip link show "$MRTT_IFACE" >/dev/null 2>&1 && ip link del "$MRTT_IFACE" 2>/dev/null || true
    fw_cleanup_mrtt_rules
    rm -f /usr/local/bin/mrtt-server 2>/dev/null || true
    echo "✓ Очистка завершена (конфигурация и база доступа сохранены)"
}

# ─── Sysctl тюнинг ───────────────────────────────────────────────────────────
setup_sysctl() {
    prog 0.20 "Sysctl..."
    echo "⚙️  Настройка сетевых параметров..."

    echo 1 > /proc/sys/net/ipv4/ip_forward 2>/dev/null || true
    mkdir -p /etc/sysctl.d
    cat > /etc/sysctl.d/99-mrtt.conf << 'SYSEOF'
net.ipv4.ip_forward = 1
SYSEOF

    sysctl -p /etc/sysctl.d/99-mrtt.conf >/dev/null 2>&1 || true

    echo "✓ Sysctl настроен"
}

# ─── Настройка NAT + Firewall ─────────────────────────────────────────────────
setup_nat_and_firewall() {
    prog 0.40 "NAT + Firewall..."
    echo "🛡  Настройка NAT и фаервола..."

    local iface
    iface=$(detect_wan_interface)

    if [ -z "$iface" ]; then
        log_warn "Не удалось определить WAN-интерфейс!"
        log_warn "Настройте NAT вручную для подсети 10.77.0.0/16."
        return 0
    fi

    log_info "WAN-интерфейс: $iface"

    # === Порты MRTT ===
    fw_add_input_udp "$DTLS_PORT"   # 56000 — DTLS сервер
    fw_add_input_tcp "$DTLS_PORT"   # 56000 — API (TCP)
    fw_add_input_tcp "$ADMIN_PORT"
    fw_add_input_tcp "$SSH_PORT"    # SSH порт, указанный пользователем в приложении
    if [ -n "$RAW_PORT" ]; then
        fw_add_input_udp "$RAW_PORT"   # -listen-raw: отдельный порт MRTT
    fi

    # === Forward ===
    fw_add_forward mrttraw0

    if [ "$FW_BACKEND" = "none" ]; then
        echo "⚠ NAT не настроен автоматически: firewall-бэкенд отсутствует"
    else
        echo "✓ NAT подсети MRTT настраивает сервер при запуске"
    fi
    echo "✓ Порты: ${DTLS_PORT}/udp(MRTT), ${SSH_PORT}/tcp(SSH)"
}

# ─── Установка бинарника mrtt-server ──────────────────────────────────────────
setup_mrtt_binary() {
    prog 0.60 "Бинарник..."
    echo "📦 Установка mrtt-server..."

    if [ -f "$UPLOAD_DIR/mrtt-server" ]; then
        install -m 0755 "$UPLOAD_DIR/mrtt-server" /usr/local/bin/mrtt-server || die "Не удалось установить бинарник"
        rm -f "$UPLOAD_DIR/mrtt-server"
        echo "✓ mrtt-server установлен"
    elif [ -f /usr/local/bin/mrtt-server ]; then
        echo "✓ mrtt-server уже установлен"
    else
        echo "⚠ mrtt-server не найден в /tmp/ — пропускаем"
        echo "  Загрузите бинарник вручную в /usr/local/bin/mrtt-server"
    fi

    mkdir -p "$MRTT_CONFIG_DIR"
}

setup_admin_tls() {
    [ -s "$UPLOAD_DIR/mrtt-admin.token" ] || die "Токен защищённой админ-панели не загружен"
    install -m 0600 "$UPLOAD_DIR/mrtt-admin.token" "$MRTT_CONFIG_DIR/admin.token" || die "Не удалось сохранить токен панели"
    rm -f "$UPLOAD_DIR/mrtt-admin.token"
    if [ ! -s "$MRTT_CONFIG_DIR/admin.crt" ] || [ ! -s "$MRTT_CONFIG_DIR/admin.key" ]; then
        openssl req -x509 -newkey rsa:2048 -sha256 -nodes -days 3650 \
            -keyout "$MRTT_CONFIG_DIR/admin.key" \
            -out "$MRTT_CONFIG_DIR/admin.crt" \
            -subj "/CN=mrtt-admin" >/dev/null 2>&1 || die "Не удалось создать TLS-сертификат"
    fi
    chmod 0600 "$MRTT_CONFIG_DIR/admin.key" "$MRTT_CONFIG_DIR/admin.crt"
    local pin
    pin=$(openssl x509 -in "$MRTT_CONFIG_DIR/admin.crt" -outform DER | openssl dgst -sha256 -binary | openssl base64 -A)
    [ -n "$pin" ] || die "Не удалось получить отпечаток TLS-сертификата"
    echo "MRTT_ADMIN_PIN|sha256/$pin"
}

setup_server_secrets() {
    [ -s "$UPLOAD_DIR/mrtt-main.password" ] || die "Пароль владельца не загружен"
    install -m 0600 "$UPLOAD_DIR/mrtt-main.password" "$MRTT_CONFIG_DIR/main.password" || die "Не удалось сохранить пароль"
    rm -f "$UPLOAD_DIR/mrtt-main.password"
    rm -f "$MRTT_CONFIG_DIR/bot.token"
}

# ─── MDTT: выдача TURN через DNS (на основе MasterDnsVPN, MIT) ───────────────
# Сервер отвечает на DNS-запросы своего домена и пересылает каждый поток только
# на адрес выдачи TURN этого же сервера: через DNS не идёт ничего, кроме неё.
remove_dns_tunnel() {
    if [ -f /etc/systemd/system/mdtt.service ]; then
        systemctl disable --now mdtt >/dev/null 2>&1 || true
        rm -f /etc/systemd/system/mdtt.service
        systemctl daemon-reload
    fi
    rm -f /usr/local/bin/mdtt-server
}

MDTT_CONFIGURED=0
MDTT_ADDRESS=""

setup_dns_tunnel() {
    MDTT_CONFIGURED=0
    MDTT_ADDRESS=""
    if [ -z "$DNS_TUNNEL_DOMAIN" ]; then
        remove_dns_tunnel
        rm -rf /etc/mdtt
        return 0
    fi
    prog 0.85 "MDTT..."
    echo "🌐 MDTT: ${DNS_TUNNEL_DOMAIN}"
    if [[ ! "$DNS_TUNNEL_DOMAIN" =~ ^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$ ]] || [ ${#DNS_TUNNEL_DOMAIN} -gt 120 ]; then
        echo "MRTT_DNS_ERROR|Некорректный домен MDTT"
        return 0
    fi
    [ -f "$UPLOAD_DIR/mdtt-server" ] || { echo "MRTT_DNS_ERROR|Нет сервера MDTT в установке"; return 0; }
    local wan address
    wan=$(detect_wan_interface)
    address=$(ip -4 -o addr show dev "$wan" scope global 2>/dev/null | awk '{print $4}' | cut -d/ -f1 | head -1)
    [ -n "$address" ] || { echo "MRTT_DNS_ERROR|Не найден IPv4-адрес сервера"; return 0; }
    # Слушаем только внешний адрес: системный резолвер на 127.0.0.53 не трогаем.
    if ss -H -lnu "sport = :53" | awk '{print $4}' | grep -Eq "^(0\.0\.0\.0|\*|\[::\]|${address//./\.})(%[^:]+)?:53$" &&
       ! systemctl is-active --quiet mdtt; then
        echo "MRTT_DNS_ERROR|Порт 53/udp на ${address} занят другим DNS-сервером"
        return 0
    fi
    install -d -m 0700 /etc/mdtt
    install -m 0755 "$UPLOAD_DIR/mdtt-server" /usr/local/bin/mdtt-server
    rm -f "$UPLOAD_DIR/mdtt-server"
    # 32 hex-символа (16 байт / 128 бит энтропии; MDTT выводит из них 256-битный ключ AES-256-GCM через SHA-256); сохраняется между переустановками.
    if [[ ! "$(cat /etc/mdtt/encrypt_key.txt 2>/dev/null)" =~ ^[0-9a-f]{32}$ ]]; then
        (umask 077; openssl rand -hex 16 | tr -d '\n' > /etc/mdtt/encrypt_key.txt)
    fi
    # Смена домена: сервер продолжает отвечать и на прежний, пока клиенты не получат
    # новый вместе с TURN (mrtt-server читает /etc/mdtt/current).
    local current previous domains
    current=$(cat /etc/mdtt/current 2>/dev/null || true)
    if [ -n "$current" ] && [ "$current" != "$DNS_TUNNEL_DOMAIN" ]; then
        printf '%s' "$current" > /etc/mdtt/previous
    fi
    previous=$(cat /etc/mdtt/previous 2>/dev/null || true)
    domains="\"${DNS_TUNNEL_DOMAIN}\""
    if [[ "$previous" =~ ^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$ ]] && [ "$previous" != "$DNS_TUNNEL_DOMAIN" ]; then
        domains+=", \"${previous}\""
        echo "✓ Прежний домен ${previous} продолжает работать, пока клиенты не обновятся"
    fi
    printf '%s' "$DNS_TUNNEL_DOMAIN" > /etc/mdtt/current
    cat > /etc/mdtt/server_config.toml << DNSCFG
DOMAIN = [${domains}]
PROTOCOL_TYPE = "TCP"
FORWARD_IP = "127.0.0.1"
FORWARD_PORT = ${ADMIN_PORT}
UDP_HOST = "${address}"
UDP_PORT = 53
DATA_ENCRYPTION_METHOD = 5
ENCRYPTION_KEY_FILE = "/etc/mdtt/encrypt_key.txt"
LOG_LEVEL = "WARN"
DNSCFG
    chmod 0600 /etc/mdtt/server_config.toml
    cat > /etc/systemd/system/mdtt.service << DNSSVC
[Unit]
Description=MDTT: DNS tunnel for MRTT TURN credentials
After=network-online.target mrtt.service
Wants=network-online.target

[Service]
Type=simple
WorkingDirectory=/etc/mdtt
ExecStartPre=-/usr/bin/env bash -c "iptables -C INPUT -p udp --dport 53 -m comment --comment ${IPT_COMMENT} -j ACCEPT 2>/dev/null || iptables -I INPUT -p udp --dport 53 -m comment --comment ${IPT_COMMENT} -j ACCEPT"
ExecStart=/usr/local/bin/mdtt-server -config /etc/mdtt/server_config.toml -nowait
Restart=always
RestartSec=5
UMask=0077

[Install]
WantedBy=multi-user.target
DNSSVC
    systemctl daemon-reload
    systemctl enable mdtt >/dev/null 2>&1 || true
    MDTT_CONFIGURED=1
    MDTT_ADDRESS="$address"
}

start_dns_tunnel() {
    [ "$MDTT_CONFIGURED" = 1 ] || return 0
    systemctl restart mdtt || true
    sleep 2
    if ! systemctl is-active --quiet mdtt; then
        echo "MRTT_DNS_ERROR|MDTT не запустился: $(journalctl -u mdtt -n 1 --no-pager -o cat 2>/dev/null | cut -c1-160)"
        return 0
    fi
    echo "✓ MDTT запущен на ${MDTT_ADDRESS}:53/udp"
    echo "MRTT_DNS_KEY|$(cat /etc/mdtt/encrypt_key.txt)"
    echo "MRTT_DNS_ADDRESS|${MDTT_ADDRESS}"
}

# ─── Systemd-сервис MRTT ─────────────────────────────────────────────────────
setup_mrtt_service() {
    prog 0.75 "Сервис..."
    echo "🔧 Создание systemd-сервиса MRTT..."

    local raw_exec_arg=""
    local raw_fw_rule=""
    if [ -n "$RAW_PORT" ]; then
        raw_exec_arg="-listen-raw 0.0.0.0:${RAW_PORT}"
        raw_fw_rule="iptables -C INPUT -p udp --dport ${RAW_PORT} -m comment --comment ${IPT_COMMENT} -j ACCEPT 2>/dev/null || iptables -I INPUT -p udp --dport ${RAW_PORT} -m comment --comment ${IPT_COMMENT} -j ACCEPT; "
    fi

    local binding_exec_arg=""
    if [ -s "$MRTT_CONFIG_DIR/turn-bindings.json" ]; then
        binding_exec_arg="-turn-bindings ${MRTT_CONFIG_DIR}/turn-bindings.json"
        if [ -d "$MRTT_CONFIG_DIR/max-accounts" ]; then
            binding_exec_arg+=" -max-accounts-dir ${MRTT_CONFIG_DIR}/max-accounts -max-key-file ${MRTT_CONFIG_DIR}/max.key"
        fi
    fi

    local server_args="-listen 0.0.0.0:${DTLS_PORT} -config-dir ${MRTT_CONFIG_DIR} -password-file ${MRTT_CONFIG_DIR}/main.password -dns ${DNS_SERVERS} -admin-listen 0.0.0.0:${ADMIN_PORT} -admin-token-file ${MRTT_CONFIG_DIR}/admin.token -admin-cert ${MRTT_CONFIG_DIR}/admin.crt -admin-key ${MRTT_CONFIG_DIR}/admin.key ${raw_exec_arg} ${binding_exec_arg}"
    local unit_deps="" exec_start="/usr/local/bin/mrtt-server ${server_args}" docker_lines=""
    if [ "$USE_DOCKER" = 1 ]; then
        local docker_bin
        docker_bin=$(command -v docker)
        unit_deps=$'\nRequires=docker.service\nAfter=docker.service'
        # Сеть хоста: порты, туннель и правила те же, что у обычной службы.
        exec_start="${docker_bin} run --rm --name ${DOCKER_NAME} --network host --cap-add NET_ADMIN --cap-add NET_RAW --device /dev/net/tun -v ${MRTT_CONFIG_DIR}:${MRTT_CONFIG_DIR} -v /etc/mdtt:/etc/mdtt:ro --log-driver journald ${DOCKER_IMAGE} ${server_args}"
        docker_lines=$'\n'"ExecStartPre=-${docker_bin} rm -f ${DOCKER_NAME}"$'\n'"ExecStop=${docker_bin} stop -t 10 ${DOCKER_NAME}"
    fi

    cat > /etc/systemd/system/mrtt.service << MRTTSVC
[Unit]
Description=MRTT Server
After=network.target network-online.target
Wants=network-online.target${unit_deps}

[Service]
Type=simple${docker_lines}
ExecStartPre=-/usr/bin/env bash -c "if command -v iptables >/dev/null 2>&1; then iptables -C INPUT -p udp --dport ${DTLS_PORT} -m comment --comment ${IPT_COMMENT} -j ACCEPT 2>/dev/null || iptables -I INPUT -p udp --dport ${DTLS_PORT} -m comment --comment ${IPT_COMMENT} -j ACCEPT; iptables -C INPUT -p tcp --dport ${DTLS_PORT} -m comment --comment ${IPT_COMMENT} -j ACCEPT 2>/dev/null || iptables -I INPUT -p tcp --dport ${DTLS_PORT} -m comment --comment ${IPT_COMMENT} -j ACCEPT; iptables -C INPUT -p tcp --dport ${ADMIN_PORT} -m comment --comment ${IPT_COMMENT} -j ACCEPT 2>/dev/null || iptables -I INPUT -p tcp --dport ${ADMIN_PORT} -m comment --comment ${IPT_COMMENT} -j ACCEPT; iptables -C INPUT -p tcp --dport ${SSH_PORT} -m comment --comment ${IPT_COMMENT} -j ACCEPT 2>/dev/null || iptables -I INPUT -p tcp --dport ${SSH_PORT} -m comment --comment ${IPT_COMMENT} -j ACCEPT; iptables -C FORWARD -i ${MRTT_IFACE} -m comment --comment ${IPT_COMMENT} -j ACCEPT 2>/dev/null || iptables -I FORWARD -i ${MRTT_IFACE} -m comment --comment ${IPT_COMMENT} -j ACCEPT; iptables -C FORWARD -o ${MRTT_IFACE} -m comment --comment ${IPT_COMMENT} -j ACCEPT 2>/dev/null || iptables -I FORWARD -o ${MRTT_IFACE} -m comment --comment ${IPT_COMMENT} -j ACCEPT; ${raw_fw_rule}fi"
ExecStart=${exec_start}
Restart=always
RestartSec=5
LimitNOFILE=65535
UMask=0077

[Install]
WantedBy=multi-user.target
MRTTSVC

    systemctl daemon-reload
    systemctl unmask mrtt >/dev/null 2>&1 || true
    systemctl enable mrtt >/dev/null 2>&1 || true
    echo "✓ Сервис mrtt.service создан и включён"
}

# ─── Запуск MRTT ─────────────────────────────────────────────────────────────
start_mrtt() {
    prog 0.90 "Запуск..."
    echo "🚀 Запуск MRTT Server..."

    if [ ! -f /usr/local/bin/mrtt-server ]; then
        echo "⚠ mrtt-server не установлен — запуск пропущен"
        return 0
    fi

    systemctl restart mrtt || die "Не удалось запустить mrtt.service"

    sleep 2
    local status
    status=$(systemctl is-active mrtt 2>/dev/null || echo "unknown")

    if [ "$status" = "active" ]; then
        start_dns_tunnel
    fi

    prog 1.0 "Готово!"

    echo ""
    echo "══════════════════════════════════════════════════════════════"

    if [ "$status" = "active" ]; then
        echo "✅ Деплой успешно завершён!"
        echo "MRTT_DEPLOY_OK"
        echo "   NAT:  MASQUERADE (стандартный)"
        echo "   MRTT: порт ${DTLS_PORT}/udp, API: ${ADMIN_PORT}/tcp"
        echo "   SSH:  порт ${SSH_PORT}"
        [ "$USE_DOCKER" = 1 ] && echo "   Docker: контейнер ${DOCKER_NAME}"
    else
        echo "⚠️ Сервис mrtt не запустился. Статус: $status"
        echo "   Последние логи:"
        journalctl -u mrtt -n 7 --no-pager 2>/dev/null | sed 's/^/   >> /'
        echo "MRTT_DEPLOY_SERVICE_FAILED"
    fi

    echo "   Логи:   journalctl -u mrtt -f"
    echo "   Статус: systemctl status mrtt"
    echo "══════════════════════════════════════════════════════════════"
    echo ""
}

cleanup_cascade_and_exit_firewall() {
    command -v iptables >/dev/null 2>&1 || return 0
    delete_marked_rules_everywhere MRTT_CASCADE
    local table chain numbers number custom_chain
    for table in filter nat mangle; do
        for chain in INPUT FORWARD PREROUTING POSTROUTING OUTPUT; do
            numbers=$(iptables -t "$table" -S "$chain" 2>/dev/null | awk -v table="$table" -v c="$chain" '
                $1 == "-A" && $2 == c {
                    n++
                    if ($0 ~ /--comment MRTT_EXIT_/ || (table == "nat" && $0 ~ /-j (MRTTCASCADE|MRTTX[0-9a-f]+)([[:space:]]|$)/)) {
                        hit[++h] = n
                    }
                }
                END { for (i = h; i >= 1; i--) print hit[i] }') || continue
            for number in $numbers; do
                iptables -t "$table" -D "$chain" "$number" 2>/dev/null || true
            done
        done
    done
    for custom_chain in $(iptables -t nat -S 2>/dev/null | awk '$1 == "-N" && ($2 == "MRTTCASCADE" || $2 ~ /^MRTTX[0-9a-f]+$/) { print $2 }'); do
        iptables -t nat -F "$custom_chain" 2>/dev/null || true
        iptables -t nat -X "$custom_chain" 2>/dev/null || true
    done
}

# ─── Команда: uninstall ──────────────────────────────────────────────────────
do_uninstall() {
    log_step "Удаление MRTT..."

    systemctl stop mrtt 2>/dev/null || true
    systemctl disable mrtt 2>/dev/null || true
    remove_docker_container
    if command -v docker >/dev/null 2>&1; then
        timeout 30 docker rmi "$DOCKER_IMAGE" >/dev/null 2>&1 || true
    fi
    rm -rf "$DOCKER_DIR"
    rm -f /etc/systemd/system/mrtt.service
    rm -f /etc/systemd/system/mrtt.service.d/90-mrtt-cascade.conf
    rmdir /etc/systemd/system/mrtt.service.d 2>/dev/null || true
    systemctl daemon-reload

    ip link show "$MRTT_IFACE" >/dev/null 2>&1 && ip link del "$MRTT_IFACE" 2>/dev/null || true

    # Выходы каскада принадлежат MRTT и уходят вместе с ним.
    for unit in /etc/systemd/system/mrtt-exit-*.service /etc/systemd/system/mrtt-cascade.service; do
        [ -e "$unit" ] || continue
        systemctl disable --now "$(basename "$unit")" 2>/dev/null || true
        rm -f "$unit"
    done
    while ip -4 rule del pref 10560 2>/dev/null; do :; done
    ip -4 route flush table 56010 2>/dev/null || true
    while ip -4 rule del pref 10600 2>/dev/null; do :; done
    local table_file exit_table
    for table_file in /etc/mrtt-exit/*/table; do
        [ -r "$table_file" ] || continue
        exit_table=$(cat "$table_file" 2>/dev/null || true)
        [ -n "$exit_table" ] && ip -4 route flush table "$exit_table" 2>/dev/null || true
    done
    rm -rf /etc/mrtt-exit /etc/mrtt-cascade
    systemctl daemon-reload

    fw_cleanup_mrtt_rules
    cleanup_cascade_and_exit_firewall

    remove_dns_tunnel
    rm -rf /etc/mdtt
    rm -f /usr/local/bin/mrtt-server
    cleanup_config_dir_keep_access_db
    rm -f /etc/sysctl.d/99-mrtt.conf
    sysctl --system >/dev/null 2>&1 || true

    log_info "MRTT удалён. База доступа сохранена: ${MRTT_CONFIG_DIR}/${MRTT_ACCESS_DB}"
}

# ─── Команда: status ─────────────────────────────────────────────────────────
do_status() {
    echo "Статус MRTT:"
    echo ""
    if systemctl is-active mrtt &>/dev/null; then
        log_info "Сервис: АКТИВЕН"
    else
        log_warn "Сервис: НЕ АКТИВЕН"
    fi
    if [ -f /usr/local/bin/mrtt-server ]; then
        log_info "Бинарник: установлен"
    else
        log_warn "Бинарник: НЕ найден"
    fi
    if ip link show "$MRTT_IFACE" &>/dev/null; then
        log_info "Интерфейс MRTT ($MRTT_IFACE): активен"
    else
        log_warn "Интерфейс MRTT ($MRTT_IFACE): не активен"
    fi
}

# ══════════════════════════════════════════════════════════════════════════════
#  MAIN
# ══════════════════════════════════════════════════════════════════════════════
main() {
    echo "╔══════════════════════════════════════════════════════════════╗"
    echo "║       MRTT Server — установщик v${SCRIPT_VERSION}                          ║"
    echo "║       MRTT: ${DTLS_PORT}  |  SSH: ${SSH_PORT}                              ║"
    echo "╚══════════════════════════════════════════════════════════════╝"

    local action="${1:-install}"
    check_root "$@"
    if [ "$UPLOAD_DIR" != /tmp ] && { [[ ! "$UPLOAD_DIR" =~ ^/tmp/mrtt-deploy\.[a-zA-Z0-9]{8}$ ]] || [ ! -d "$UPLOAD_DIR" ] || [ -L "$UPLOAD_DIR" ]; }; then
        die "Некорректный временный каталог установки"
    fi
    mkdir -p /run/lock
    exec 9>/run/lock/mrtt-deploy.lock || die "Не удалось создать блокировку установки"
    flock -n 9 || die "На этом сервере уже выполняется установка"
    trap 'rm -f -- "$UPLOAD_DIR/mrtt-admin.token" "$UPLOAD_DIR/mrtt-main.password"' EXIT
    validate_port "MRTT_DTLS_PORT" "$DTLS_PORT"
    validate_port "MRTT_SSH_PORT" "$SSH_PORT"
    validate_port "MRTT_ADMIN_PORT" "$ADMIN_PORT"
    [ -n "$RAW_PORT" ] && validate_port "MRTT_RAW_PORT" "$RAW_PORT"
    # Сервер слушает порт MRTT и по UDP, и по TCP: API и отдельный UDP-порт должны быть другими.
    [ "$ADMIN_PORT" != "$DTLS_PORT" ] || die "TCP-порт API совпадает с портом MRTT ($DTLS_PORT)"
    [ "$ADMIN_PORT" != "$SSH_PORT" ] || die "TCP-порт API совпадает с портом SSH ($SSH_PORT)"
    [ "$DTLS_PORT" != "$SSH_PORT" ] || die "Порт MRTT совпадает с портом SSH ($SSH_PORT)"
    [ -z "$RAW_PORT" ] || [ "$RAW_PORT" != "$DTLS_PORT" ] || die "Отдельный UDP-порт совпадает с портом MRTT ($DTLS_PORT)"
    case "$USE_DOCKER" in 0|1) ;; *) die "MRTT_DOCKER должен быть 0 или 1" ;; esac
    validate_dns_servers
    if [[ "$action" != status && "$action" != --status && "$action" != -s &&
          "$action" != uninstall && "$action" != --uninstall && "$action" != -u ]]; then
        require_runtime_tools
        check_install_inputs
    fi

    mkdir -p "$(dirname "$LOG_FILE")"
    echo "=== MRTT Installer v${SCRIPT_VERSION} — $(date) ===" >> "$LOG_FILE"

    case "$action" in
        status|--status|-s)       do_status ;;
        uninstall|--uninstall|-u) do_uninstall ;;
        install|--install|-i|*)
            detect_os
            install_prerequisites
            require_runtime_tools
            detect_firewall
            mrtt_cleanup
            setup_sysctl
            setup_nat_and_firewall
            setup_mrtt_binary
            [ "$USE_DOCKER" = 1 ] && setup_docker_runtime
            setup_admin_tls
            setup_server_secrets
            setup_mrtt_service
            setup_dns_tunnel
            start_mrtt
            ;;
    esac
}

main "$@"
