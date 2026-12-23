#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-3.0-only
# Installs the panel and MRTT on this machine and goes through the API. It
# changes the system, so it is only for a disposable VM (CI). Needs root.
set -euo pipefail
[ "${CI:-}" = true ] || { echo "Only for CI" >&2; exit 1; }

dist="$(cd "$(dirname "$0")/../dist/panel" && pwd)"
base=http://127.0.0.1:56010/api/v1
insecure=""
report() {
  local code=$?
  [ $code = 0 ] || journalctl -u mrtt-panel -u mrtt -n 60 --no-pager
  exit $code
}
trap report EXIT

step() { echo "== $*"; }
call() { # method path [json]; prints the body, fails on an error status
  local reply status
  reply="$(curl -sS $insecure -w '\n%{http_code}' -X "$1" -H "Authorization: Bearer $token" ${3:+-H 'Content-Type: application/json' --data "$3"} "$base$2")"
  status="${reply##*$'\n'}"
  reply="${reply%$'\n'*}"
  [ "$status" = 200 ] || { echo "$1 $2: $status $reply" >&2; return 1; }
  printf '%s' "$reply"
}
wait_job() {
  local id reply
  id="$(jq -r .id <<<"$1")"
  for _ in $(seq 300); do
    reply="$(call GET "/jobs/$id")"
    case "$(jq -r .state <<<"$reply")" in
      running) sleep 1 ;;
      done) return 0 ;;
      *) echo "$reply" >&2; return 1 ;;
    esac
  done
  return 1
}

step "Installer"
output="$(bash "$dist/mrtt-panel-install.sh" --ip 192.0.2.10)"
token="$(grep -oE 'mrtt_[0-9a-f]{64}' <<<"$output")"
[ "$(call GET /me | jq -r .scope)" = full ]
[ "$(curl -s -o /dev/null -w '%{http_code}' "$base/servers")" = 401 ]
curl -sf http://127.0.0.1:56010/ | grep app.js >/dev/null
curl -sf http://127.0.0.1:56010/fonts/geologica_regular.ttf -o /dev/null
[ "$(stat -c %a /etc/mrtt-panel/servers.json /etc/mrtt-panel/tokens.json /etc/mrtt-panel | xargs)" = "600 600 700" ]
server="$(call GET /servers | jq -r '.servers[0].id')"

step "MRTT on this machine"
wait_job "$(call POST "/servers/$server/install" '{}')"
systemctl is-active mrtt
call GET "/servers/$server/monitoring" | jq -e '.mem_total > 0' >/dev/null
call GET "/servers/$server/log" | jq -e '.lines | length > 0' >/dev/null

step "Configs"
config="$(call POST "/servers/$server/configs" '{"label":"Test","days":30,"max_devices":2}')"
jq -e '.link | startswith("mrtt://")' <<<"$config" >/dev/null
id="$(jq -r .id <<<"$config")"
call PATCH "/servers/$server/configs/$id" '{"label":"Renamed","enabled":false,"days":0}' | jq -e '.label == "Renamed" and .enabled == false and .expires_at == 0' >/dev/null
call PATCH "/servers/$server/configs/$id" '{"enabled":true}' | jq -e .enabled >/dev/null
call GET "/servers/$server/configs/$id/qr.svg" | grep '<svg' >/dev/null
call POST "/servers/$server/configs/reset-traffic" '{}' >/dev/null
call GET "/servers/$server/configs" | jq -e '(.configs | length == 1) and (.warnings | length == 0)' >/dev/null
call GET "/servers/$server/accounts" | jq -e '.accounts == []' >/dev/null

step "Subscription"
subscription="$(call POST "/servers/$server/subscriptions" "$(jq -n --arg s "$server" --arg c "$id" '{name:"Sub",max_devices:3,exit:"direct",servers:{($s):{configs:[$c]}}}')")"
jq -e '(.link | startswith("mrttsub://")) and .enabled and .configs == 1' <<<"$subscription" >/dev/null
sub="$(jq -r .id <<<"$subscription")"
call POST "/servers/$server/subscriptions/$sub/enabled" '{"enabled":false}' >/dev/null
call GET "/servers/$server/subscriptions" | jq -e '.subscriptions[0].enabled == false' >/dev/null
call DELETE "/servers/$server/subscriptions/$sub" >/dev/null

step "Routing and local proxy"
call GET "/servers/$server/exits" | jq -e '.supports.outbounds and .supports.routing and .default_exit == ""' >/dev/null
profile="$(call POST "/servers/$server/routing" '{"name":"Rules","rules":[{"selectors":["example.com","192.0.2.0/24"],"exit":"entry"},{"selectors":["ads.example.org"],"exit":"block"}]}' | jq -r .id)"
call PATCH "/servers/$server/configs/$id" "{\"routing_profile\":\"$profile\"}" | jq -e --arg p "$profile" '.routing_profile == $p' >/dev/null
call GET "/servers/$server/exits" | jq -e '.routing_profiles[0].rules | length == 2' >/dev/null
call DELETE "/servers/$server/routing/$profile" >/dev/null
proxy="$(call POST "/servers/$server/local-proxy" '{"name":"p","port":1080}' | jq -r '.profiles[0].id')"
call DELETE "/servers/$server/local-proxy/$proxy" >/dev/null

step "The same server over SSH"
call DELETE "/servers/$server" >/dev/null
ssh-keygen -q -t ed25519 -N '' -f /root/panel-e2e
login="${SUDO_USER:-root}"
home="$(getent passwd "$login" | cut -d: -f6)"
install -d -m 700 -o "$login" "$home/.ssh"
cat /root/panel-e2e.pub >> "$home/.ssh/authorized_keys"
chown "$login" "$home/.ssh/authorized_keys"
chmod 600 "$home/.ssh/authorized_keys"
systemctl start ssh
server="$(call POST /servers "$(jq -n --arg l "$login" --rawfile k /root/panel-e2e '{name:"ssh",host:"localhost",ssh_login:$l,ssh_key:$k}')" | jq -r .id)"
fingerprint="$(curl -sS -X POST -H "Authorization: Bearer $token" "$base/servers/$server/connect" | jq -r 'select(.error.code == "host_key_unknown") | .error.details.fingerprint')"
ssh-keyscan localhost 2>/dev/null | ssh-keygen -lf - | grep -F "$fingerprint" >/dev/null
call POST "/servers/$server/host-key" "{\"fingerprint\":\"$fingerprint\"}" >/dev/null
call POST "/servers/$server/connect" '{}' | jq -e .installed >/dev/null
call GET "/servers/$server/configs" | jq -e '.configs[0].label == "Renamed"' >/dev/null
wait_job "$(call POST "/servers/$server/install" '{}')"
call GET "/servers/$server/configs" | jq -e '.configs[0].label == "Renamed"' >/dev/null

step "Removal"
wait_job "$(call POST "/servers/$server/uninstall" '{}')"
if systemctl is-active --quiet mrtt; then echo 'Unexpected: systemctl is-active --quiet mrtt' >&2; exit 1; fi

step "Public mode and update"
output="$(bash "$dist/mrtt-panel-install.sh" --public --no-local --ip 192.0.2.10)"
if grep -qE 'mrtt_[0-9a-f]{64}' <<<"$output"; then echo 'Unexpected: a new key' >&2; exit 1; fi
base=https://127.0.0.1:56010/api/v1
insecure=-k
call GET /me >/dev/null
iptables -S INPUT | grep MRTT_PANEL >/dev/null
bash "$dist/mrtt-panel-install.sh" --private --no-local >/dev/null
if iptables -S INPUT | grep MRTT_PANEL >/dev/null; then echo 'Unexpected: iptables -S INPUT | grep MRTT_PANEL' >&2; exit 1; fi
bash "$dist/mrtt-panel-install.sh" uninstall --purge
[ ! -e /etc/mrtt-panel ] && [ ! -e /usr/local/bin/mrtt-panel ]
echo "All passed"
