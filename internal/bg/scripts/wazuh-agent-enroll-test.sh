#!/usr/bin/env bash
# Runs wazuh-agent-enroll.sh against stand-ins for the package tools, systemd
# and the Wazuh agent. It writes to /var/ossec and shadows system commands, so
# it only runs in a throwaway container: make test-enroll-script
# shellcheck disable=SC2016,SC2329 # stub bodies are literal; is() is passed to ok()
set -uo pipefail

[[ -f /.dockerenv && "$EUID" -eq 0 ]] || { echo "run this in a container"; exit 1; }

SCRIPT="$(dirname "$0")/wazuh-agent-enroll.sh"
STATE=/stub
OSSEC=/var/ossec
export PATH="$STATE/bin:$PATH"
FAILED=0

command -v jq >/dev/null || { apt-get update -qq && apt-get install -y -qq jq; } >/dev/null 2>&1
command -v jq >/dev/null || { echo "could not install jq"; exit 1; }

mkdir -p "$STATE/bin" /etc/ssl/certs /run/lock
echo stub > /etc/ssl/certs/ca-certificates.crt

stub() { # path, body on stdin
    { echo '#!/bin/bash'; cat; } > "$1"
    chmod +x "$1"
}

stub "$STATE/bin/dpkg" <<<'echo amd64'
stub "$STATE/bin/dpkg-query" <<<'cat /stub/package 2>/dev/null'
stub "$STATE/bin/dpkg-deb" <<<'
case "$3" in Package) echo wazuh-agent ;; Version) echo 5.0.0-1 ;; Architecture) echo amd64 ;; esac'
stub "$STATE/bin/sleep" <<<'exit 0'
stub "$STATE/bin/systemctl" <<<'
case "$1" in
    stop) echo stopped > /stub/service ;;
    enable) echo running > /stub/service ;;
    is-active) [[ "$(cat /stub/service)" == running ]] ;;
esac'
stub "$STATE/bin/curl" <<<'
while (( $# )); do [[ "$1" == --output ]] && printf package > "$2"; shift; done
touch /stub/downloaded'
# Installing starts the agent, which enrolls with the token it was given.
stub "$STATE/bin/apt-get" <<<'
printf installed > /stub/package
mkdir -p /var/ossec/etc
printf "%s" "$WAZUH_ENROLLMENT_TOKEN" > /var/ossec/etc/enrollment_token
echo "001 host any key" > /var/ossec/etc/client.keys'

SHA="$(printf package | sha256sum | cut -d' ' -f1)"

token() { # adr
    jq -nj --arg adr "$1" '{ver: 1, adr: $adr, key: "k~~~???"}' |
        base64 -w0 | tr '+/' '-_' | tr -d '='
}

# reset [installed]: a host without the agent, or with one that never enrolled.
reset() {
    rm -rf "$OSSEC" "$STATE"/{package,service,downloaded,auth-token}
    [[ "${1:-}" == installed ]] || return 0
    mkdir -p "$OSSEC/etc" "$OSSEC/bin"
    printf installed > "$STATE/package"
    echo running > "$STATE/service"
    stub "$OSSEC/bin/wazuh-agent-auth" <<<'
cat > /stub/auth-token
[[ -f /stub/manager-up ]] && echo "001 host any key" > /var/ossec/etc/client.keys'
}

enroll() { # token manager port
    jq -nc --arg t "$1" --arg m "$2" --arg p "$3" --arg s "$SHA" \
        '{token: $t, manager: $m, port: $p, agent_version: "5.0.0", agent_sha256: $s}' |
        bash "$SCRIPT" --credentials-stdin > "$STATE/out" 2>&1
}

ok() { # description, then a command that must succeed
    local what="$1"; shift
    if "$@"; then echo "ok   $what"; else
        echo "FAIL $what"; sed 's/^/     | /' "$STATE/out"; FAILED=1
    fi
}
is() { [[ "$(cat "$1" 2>/dev/null)" == "$2" ]]; }

# --- Which tokens are for the configured manager ---
accepts() { # adr manager port
    reset; enroll "$(token "$1")" "$2" "$3"
    ok "accepts $1 for $2 port $3" test $? -eq 0
}
refuses() {
    reset; enroll "$(token "$1")" "$2" "$3"
    ok "refuses $1 for '$2' port $3" test $? -ne 0
    ok "  and says why" grep -q "not for the configured Wazuh manager" "$STATE/out"
    ok "  and leaves the host alone" test ! -e "$STATE/downloaded" -a ! -e "$STATE/package"
}
accepts siem.example.com siem.example.com 1517
accepts SIEM.example.com siem.Example.com 1517
accepts siem.example.com:443 siem.example.com 443
accepts siem.example.com:443/prefix siem.example.com 443
accepts siem.example.com/prefix siem.example.com 1517
accepts '[2001:db8::1]:443' 2001:db8::1 443
refuses other.example.com siem.example.com 1517
refuses siem.example.com.evil.test siem.example.com 1517
refuses siem.example.com siem.example.com 443
refuses siem.example.com:443 siem.example.com 1517
refuses siem.example.com '' 1517
refuses '' siem.example.com 1517

reset; enroll bm90LWpzb24 siem.example.com 1517
ok "refuses a token that is not JSON" test $? -ne 0
ok "  and leaves the host alone" test ! -e "$STATE/downloaded"

# --- Repeated runs ---
GOOD="$(token siem.example.com)"

reset; enroll "$GOOD" siem.example.com 1517
enroll "$GOOD" siem.example.com 1517
ok "a second run succeeds" test $? -eq 0
ok "  and keeps the agent" grep -q "Existing agent preserved" "$STATE/out"

reset installed; rm -f "$STATE/manager-up"
enroll "$GOOD" siem.example.com 1517
ok "a failed retry is reported" test $? -ne 0
ok "  and restarts the agent" is "$STATE/service" running
ok "  with the current token" is "$OSSEC/etc/enrollment_token" "$GOOD"
ok "  that only root can read" test "$(stat -c %a:%U "$OSSEC/etc/enrollment_token")" = 600:root

reset installed; printf old > "$OSSEC/etc/enrollment_token"; chmod 644 "$OSSEC/etc/enrollment_token"
enroll "$GOOD" siem.example.com 1517
ok "a failed retry replaces an older token" is "$OSSEC/etc/enrollment_token" "$GOOD"
ok "  that only root can read" test "$(stat -c %a:%U "$OSSEC/etc/enrollment_token")" = 600:root

reset installed; touch "$STATE/manager-up"
enroll "$GOOD" siem.example.com 1517
ok "a retry enrolls the installed agent" test $? -eq 0
ok "  with the current token" is "$STATE/auth-token" "$GOOD"
ok "  without downloading it again" test ! -e "$STATE/downloaded"

exit "$FAILED"
