#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-3.0-only
# Ставит mrtt-panel (API и веб-панель MRTT) на VPS. Подробно: panel/README.md
set -euo pipefail

BIN=/usr/local/bin/mrtt-panel
DATA=/etc/mrtt-panel
UNIT=/etc/systemd/system/mrtt-panel.service
RELEASES=https://github.com/ttrroyy/MRTT/releases

die() { echo "Ошибка: $*" >&2; exit 1; }

usage() {
  cat <<'TEXT'
Использование: bash mrtt-panel-install.sh [команда] [параметры]

  install      поставить или обновить панель (по умолчанию)
  uninstall    удалить панель; --purge — вместе с её данными
  status       состояние службы

Параметры install:
  --public        открыть панель в интернет по HTTPS (по умолчанию только 127.0.0.1)
  --private       снова только 127.0.0.1
  --port N        порт, по умолчанию 56010
  --ip АДРЕС      внешний IP этого VPS, если он не определяется сам
  --no-local      не добавлять этот VPS в список серверов
  --binary ФАЙЛ   взять готовый файл mrtt-panel, а не скачивать
TEXT
}

action=install
case "${1:-}" in
  install|uninstall|status) action=$1; shift ;;
  -h|--help|help) usage; exit 0 ;;
esac
public="" port="" ip="" local=1 binary="" purge=0
while [ $# -gt 0 ]; do
  case "$1" in
    --public) public=1 ;;
    --private) public=0 ;;
    --port) port="${2:-}"; shift ;;
    --ip) ip="${2:-}"; shift ;;
    --no-local) local=0 ;;
    --binary) binary="${2:-}"; shift ;;
    --purge) purge=1 ;;
    -h|--help) usage; exit 0 ;;
    *) die "неизвестный параметр $1" ;;
  esac
  shift || die "у последнего параметра нет значения"
done

[ "$(id -u)" = 0 ] || die "запустите от root: sudo bash $0"
command -v systemctl >/dev/null || die "нужен VPS с systemd"

if [ "$action" = status ]; then
  systemctl status mrtt-panel --no-pager || true
  exit 0
fi

if [ "$action" = uninstall ]; then
  systemctl disable --now mrtt-panel 2>/dev/null || true
  rm -f "$UNIT" "$BIN"
  systemctl daemon-reload
  if [ "$purge" = 1 ]; then
    rm -rf "$DATA"
    echo "Панель и её данные удалены. MRTT на серверах не тронут."
  else
    echo "Панель удалена, данные остались в $DATA. MRTT на серверах не тронут."
  fi
  exit 0
fi

case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  armv7l|armv8l) arch=armv7 ;;
  *) die "архитектура $(uname -m) не поддерживается" ;;
esac

# An update keeps the settings that are not given again.
PANEL_PORT="" PANEL_PUBLIC=""
# shellcheck disable=SC1091
[ ! -f "$DATA/panel.env" ] || . "$DATA/panel.env"
port="${port:-${PANEL_PORT:-56010}}"
public="${public:-${PANEL_PUBLIC:-0}}"
[[ "$port" =~ ^[0-9]{1,5}$ ]] && [ "$port" -ge 1 ] && [ "$port" -le 65535 ] || die "некорректный порт: $port"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
name="mrtt-panel-linux-$arch"
here="$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")" 2>/dev/null && pwd || echo /nonexistent)"
if [ -z "$binary" ] && [ -f "$here/$name" ]; then
  binary="$here/$name"
fi
if [ -n "$binary" ]; then
  cp -- "$binary" "$work/$name"
else
  command -v curl >/dev/null || die "нужен curl"
  echo "Скачиваю $name..."
  for file in "$name" mrtt-panel-SHA256SUMS.txt; do
    curl -fL --retry 3 --proto '=https' -sS -o "$work/$file" "$RELEASES/latest/download/$file" ||
      die "в последнем релизе нет $file. Положите рядом со скриптом готовый $name или укажите --binary"
  done
  (cd "$work" && grep -E " [*]?$name\$" mrtt-panel-SHA256SUMS.txt | sha256sum -c --status) || die "контрольная сумма не совпала"
fi
chmod 755 "$work/$name"
"$work/$name" version >/dev/null || die "файл не запускается на этом VPS"

owner="$(ss -Hltnp "sport = :$port" 2>/dev/null | grep -v mrtt-panel || true)"
if [ -n "$owner" ]; then
  die "порт $port занят. Укажите другой: --port N"
fi

# Before the settings change: stopping closes the old port in the firewall.
systemctl stop mrtt-panel 2>/dev/null || true
mkdir -p "$DATA"
chmod 700 "$DATA"
if [ "$public" = 1 ]; then arguments="-listen 0.0.0.0:$port -tls"; else arguments="-listen 127.0.0.1:$port"; fi
printf 'PANEL_PORT=%s\nPANEL_PUBLIC=%s\nPANEL_ARGS="%s"\n' "$port" "$public" "$arguments" > "$DATA/panel.env"

install -m 755 "$work/$name" "$BIN"
cat > "$UNIT" <<'TEXT'
[Unit]
Description=MRTT panel
Wants=network-online.target
After=network-online.target

[Service]
EnvironmentFile=/etc/mrtt-panel/panel.env
Environment=HOME=/root
ExecStartPre=-/bin/sh -c '[ "$PANEL_PUBLIC" = 1 ] && command -v iptables >/dev/null && iptables -w -I INPUT -p tcp --dport "$PANEL_PORT" -m comment --comment MRTT_PANEL -j ACCEPT'
ExecStart=/usr/local/bin/mrtt-panel serve $PANEL_ARGS
ExecStopPost=-/bin/sh -c 'while iptables -w -D INPUT -p tcp --dport "$PANEL_PORT" -m comment --comment MRTT_PANEL -j ACCEPT 2>/dev/null; do :; done'
Restart=on-failure
RestartSec=3
KillMode=mixed
TimeoutStopSec=90
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
TEXT
systemctl daemon-reload

token=""
if [ -z "$("$BIN" token list)" ]; then
  token="$("$BIN" token create "Установщик")"
fi
if [ "$local" = 1 ] && ! grep -Eq '"local": *true' "$DATA/servers.json" 2>/dev/null; then
  # shellcheck disable=SC2086
  "$BIN" add-local $ip || echo "Этот VPS не добавлен в список: его можно добавить в панели."
fi
systemctl enable mrtt-panel >/dev/null 2>&1
systemctl restart mrtt-panel

scheme=http
[ "$public" = 0 ] || scheme=https
for _ in $(seq 30); do
  curl -ksf "$scheme://127.0.0.1:$port/api/v1/health" >/dev/null 2>&1 && break
  systemctl is-active --quiet mrtt-panel || break
  sleep 0.5
done
if ! systemctl is-active --quiet mrtt-panel; then
  journalctl -u mrtt-panel -n 20 --no-pager >&2 || true
  die "панель не запустилась"
fi

# No IPv4 route is not an error: the access key is still to be printed.
address="${ip:-$(ip -4 route get 1.1.1.1 2>/dev/null | sed -n 's/.* src \([0-9.]*\).*/\1/p' || true)}"
address="${address:-IP_ВАШЕГО_VPS}"
echo
echo "Панель MRTT $("$BIN" version) работает."
if [ "$public" = 1 ]; then
  echo "Адрес: https://$address:$port"
  echo "Сертификат свой, поэтому браузер предупредит при первом входе. Сверьте отпечаток SHA-256:"
  "$BIN" fingerprint
else
  echo "Она доступна только с самого VPS. На своём компьютере откройте SSH-туннель:"
  echo "  ssh -L $port:127.0.0.1:$port root@$address"
  echo "и в браузере: http://127.0.0.1:$port"
fi
if [ -n "$token" ]; then
  echo
  echo "Ключ доступа для входа и API (сохраните, больше он не показывается):"
  echo "$token"
else
  echo "Прежние ключи доступа работают. Новый: mrtt-panel token create ИМЯ"
fi
