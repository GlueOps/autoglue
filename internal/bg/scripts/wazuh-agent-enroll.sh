#!/usr/bin/env bash
set +x
set -Eeuo pipefail
umask 077

# GlueOps Wazuh agent enrollment
# Supported platforms: Debian/Ubuntu amd64
#
# Safe to run repeatedly. An enrolled host is left alone, and a host where an
# earlier run was interrupted is carried on from wherever that run stopped.
#
# Everything specific to a deployment is passed in, one of two ways:
#
#   --credentials-stdin  A JSON object on stdin with token, manager, port,
#                        agent_version and agent_sha256. This is the "wazuh"
#                        object in autoglue's payload.json:
#                          jq -c .wazuh payload.json |
#                            sudo bash wazuh-agent-enroll.sh --credentials-stdin
#   BAO_TOKEN            For hosts enrolled by hand: an OpenBao token the script
#                        reads the secret with. Also needs these, which have the
#                        same names and values as in autoglue's environment:
#                          OPENBAO_ADDR OPENBAO_WAZUH_SECRET_PATH
#                          WAZUH_MANAGER_ADDRESS WAZUH_MANAGER_PORT
#                          WAZUH_AGENT_VERSION WAZUH_AGENT_SHA256
#
# Secrets are not accepted as arguments, where they would show up in ps.
#
# Embedded in the autoglue binary (internal/bg/wazuh.go).

AGENT_KEYS="/var/ossec/etc/client.keys"
AGENT_AUTH="/var/ossec/bin/wazuh-agent-auth"
AGENT_TOKEN="/var/ossec/etc/enrollment_token"
AGENT_SERVICE="wazuh-agent"
LOCK_FILE="/run/lock/wazuh-agent-enroll.lock"
APT_LOCK_TIMEOUT=300
ENROLLMENT_TIMEOUT=120

log() {
    echo "[$(date -u +%FT%TZ)] $*"
}

die() {
    log "ERROR: $*"
    exit 1
}

trap 'log "ERROR: Agent enrollment failed at line $LINENO"' ERR

CREDENTIALS=""
case "${1:-}" in
    "") ;;
    --credentials-stdin) CREDENTIALS="$(cat)" ;;
    *) die "Unknown argument; the only option is --credentials-stdin" ;;
esac

[[ "$EUID" -eq 0 ]] || die "Run this script as root"

[[ -r /etc/os-release ]] || die "Cannot identify operating system"
# shellcheck source=/dev/null
source /etc/os-release

case "$ID" in
    debian|ubuntu) ;;
    *) die "Unsupported operating system: $ID" ;;
esac

[[ "$(dpkg --print-architecture)" == "amd64" ]] ||
    die "Unsupported architecture"

command -v systemctl >/dev/null ||
    die "systemd is required"

agent_has_key() {
    [[ -s "$AGENT_KEYS" ]] &&
        awk '
            NF == 4 && $1 ~ /^[0-9]+$/ { found=1 }
            END { exit !found }
        ' "$AGENT_KEYS"
}

# Two runs at once would race for the package and for the agent identity.
exec 9>"$LOCK_FILE"
flock -w 300 9 || die "Another enrollment is still running"

# Do not overwrite an existing agent identity.
if agent_has_key; then
    log "Existing agent credential detected"
    systemctl enable --now "$AGENT_SERVICE"
    systemctl is-active --quiet "$AGENT_SERVICE"
    log "Existing agent preserved and running"
    exit 0
fi

[[ -n "$CREDENTIALS" || -n "${BAO_TOKEN:-}" ]] ||
    die "No credentials: use --credentials-stdin or set BAO_TOKEN"

# Keep the OpenBao credential out of child process environments.
OPENBAO_TOKEN="${BAO_TOKEN:-}"
unset BAO_TOKEN

WORK_DIR="$(mktemp -d)"
trap 'rm -rf "$WORK_DIR"' EXIT

if ! command -v curl >/dev/null || ! command -v jq >/dev/null ||
    [[ ! -s /etc/ssl/certs/ca-certificates.crt ]]; then
    log "Installing required dependencies"

    apt-get update -qq
    DEBIAN_FRONTEND=noninteractive apt-get \
        -o DPkg::Lock::Timeout="$APT_LOCK_TIMEOUT" \
        install -y ca-certificates curl jq
fi

if [[ -z "$CREDENTIALS" ]]; then
    for name in OPENBAO_ADDR OPENBAO_WAZUH_SECRET_PATH \
        WAZUH_MANAGER_ADDRESS WAZUH_MANAGER_PORT \
        WAZUH_AGENT_VERSION WAZUH_AGENT_SHA256; do
        [[ -n "${!name:-}" ]] || die "$name must be set when using BAO_TOKEN"
    done

    log "Retrieving current enrollment token from OpenBao"

    CREDENTIALS="$(
        printf 'X-Vault-Token: %s\n' "$OPENBAO_TOKEN" |
            curl --fail --silent --show-error \
                --proto '=https' \
                --connect-timeout 15 \
                --max-time 30 \
                --header @- \
                "${OPENBAO_ADDR%/}/v1/${OPENBAO_WAZUH_SECRET_PATH}" |
            jq -ec '.data.data' |
            jq -c --arg manager "$WAZUH_MANAGER_ADDRESS" --arg port "$WAZUH_MANAGER_PORT" \
                --arg version "$WAZUH_AGENT_VERSION" --arg sha256 "$WAZUH_AGENT_SHA256" \
                '{token, manager: $manager, port: $port,
                  agent_version: $version, agent_sha256: $sha256}'
    )"
fi
unset OPENBAO_TOKEN

ENROLLMENT_TOKEN="$(
    printf '%s' "$CREDENTIALS" | jq -er '
        .token |
        select(type == "string") |
        select(length > 0) |
        select(test("[^A-Za-z0-9_-]") | not)
    '
)"

# The agent takes its manager from the token and nowhere else, so a token made
# for another deployment would enroll this host there. The token is base64url
# JSON whose adr is host[:port][/prefix], without the port when it is 1517.
printf '%s' "$CREDENTIALS" | jq -e '
    def host: ascii_downcase | ltrimstr("[") | rtrimstr("]");
    (.token | gsub("-"; "+") | gsub("_"; "/") | @base64d | fromjson | .adr |
        capture("^(?<host>\\[[^\\]]+\\]|[^:/]+)(:(?<port>[0-9]+))?(/.*)?$")) as $adr |
    ($adr.host | host) == (.manager | host) and
    ($adr.port // "1517") == (.port | tostring)
' >/dev/null 2>&1 ||
    die "The enrollment token is not for the configured Wazuh manager and port"

WAZUH_VERSION="$(printf '%s' "$CREDENTIALS" | jq -er '.agent_version')"
PACKAGE_SHA256="$(printf '%s' "$CREDENTIALS" | jq -er '.agent_sha256')"

unset CREDENTIALS

[[ "$WAZUH_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "Invalid agent version"
[[ "$PACKAGE_SHA256" =~ ^[0-9a-f]{64}$ ]] || die "Invalid package SHA256"

PACKAGE_VERSION="${WAZUH_VERSION}-1"
PACKAGE_NAME="wazuh-agent_${WAZUH_VERSION}_amd64.deb"
PACKAGE_FILE="${WORK_DIR}/${PACKAGE_NAME}"
PACKAGE_URL="https://packages.wazuh.com/production/${WAZUH_VERSION%%.*}.x/apt/pool/main/w/wazuh-agent/${PACKAGE_NAME}"

PACKAGE_STATE="$(dpkg-query -W -f='${db:Status-Status}' wazuh-agent \
    2>/dev/null || true)"

if [[ "$PACKAGE_STATE" == "installed" ]]; then
    # An earlier run installed the package but never got a key, for example
    # because the manager was down. Enroll the installed agent rather than
    # reinstalling it. --force-enroll is deliberately absent: without it the
    # tool refuses to replace a key.
    log "Agent is installed but not enrolled; enrolling it"

    systemctl stop "$AGENT_SERVICE"
    if ! printf '%s' "$ENROLLMENT_TOKEN" | "$AGENT_AUTH" --token-file -; then
        # A running agent keeps trying to enroll by itself, so do not leave it
        # stopped: it can still recover once the manager is back. It retries
        # with the token stored on disk, which it deletes when the manager
        # refuses it, so store the current one. Root-only, by the umask.
        rm -f "$AGENT_TOKEN"
        printf '%s' "$ENROLLMENT_TOKEN" > "$AGENT_TOKEN"
        systemctl enable --now "$AGENT_SERVICE" ||
            die "Enrollment failed, and the agent could not be started again"
        die "Enrollment failed; the agent is running and will keep retrying"
    fi
else
    log "Downloading Wazuh agent ${WAZUH_VERSION}"

    curl --fail --silent --show-error --location \
        --proto '=https' \
        --proto-redir '=https' \
        --retry 3 \
        --connect-timeout 15 \
        --max-time 300 \
        --output "$PACKAGE_FILE" \
        "$PACKAGE_URL"

    log "Verifying package SHA256"

    printf '%s  %s\n' "$PACKAGE_SHA256" "$PACKAGE_FILE" |
        sha256sum --check --status ||
        die "Package checksum verification failed"

    [[ "$(dpkg-deb -f "$PACKAGE_FILE" Package)" == "wazuh-agent" ]] ||
        die "Unexpected package name"

    [[ "$(dpkg-deb -f "$PACKAGE_FILE" Version)" == "$PACKAGE_VERSION" ]] ||
        die "Unexpected package version"

    [[ "$(dpkg-deb -f "$PACKAGE_FILE" Architecture)" == "amd64" ]] ||
        die "Unexpected package architecture"

    log "Installing Wazuh agent using native enrollment"

    # apt-get rather than dpkg -i, which fails at once if unattended-upgrades
    # holds the dpkg lock.
    DEBIAN_FRONTEND=noninteractive \
    WAZUH_ENROLLMENT_TOKEN="$ENROLLMENT_TOKEN" \
        apt-get -o DPkg::Lock::Timeout="$APT_LOCK_TIMEOUT" \
        install -y "$PACKAGE_FILE"
fi

unset ENROLLMENT_TOKEN

log "Enabling and starting Wazuh agent"

systemctl daemon-reload
systemctl enable --now "$AGENT_SERVICE"

log "Waiting for agent enrollment"

DEADLINE=$((SECONDS + ENROLLMENT_TIMEOUT))

while (( SECONDS < DEADLINE )); do
    if agent_has_key &&
        systemctl is-active --quiet "$AGENT_SERVICE"; then
        log "Local agent enrollment successful"
        log "Agent service is active and enabled"
        exit 0
    fi

    sleep 5
done

die "Enrollment timed out; inspect the agent logs"
