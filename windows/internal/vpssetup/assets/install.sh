#!/bin/bash
# MASQUE VPN server install (systemd + certs + NAT).
# Required env: MASQUE_PORT MASQUE_HOST
# Optional: MASQUE_ALT_PORT MASQUE_BIN GEN_CONFIG MASQUE_RELEASE MASQUE_REPO MASQUE_DIAL
#           MASQUE_ECH_NAME MASQUE_CA_NAME
#           MASQUE_SERVER_CERT MASQUE_SERVER_KEY MASQUE_CLIENT_ROOT MASQUE_COVER_PROXY
# MASQUE_HOP_PORTS is a port range, FIRST-LAST (for example 20000-29999), that
# is redirected (UDP and TCP) to MASQUE_PORT as a whole and written into
# client profiles as hop_ports. Clients pick a different port of it for every
# connection, so a block of single ports does not reach them.
# MASQUE_ALT_PORT is redirected (UDP and TCP) to MASQUE_PORT and written into
# client profiles as alt_port. The script refuses to replace an existing CA,
# server config, or service. It does not delete /opt/masque/clients,
# /opt/masque/blocked_cns, or state/next_index.
# MASQUE_ECH_NAME is the public name of the ECH config, i.e. the server name a
# middlebox sees. It defaults to MASQUE_HOST when that is a domain; an IP
# address cannot be one, so with an IP host ECH needs MASQUE_ECH_NAME or stays
# off. MASQUE_CA_NAME is the Common Name of the internal CA (default
# "<MASQUE_HOST> CA").
# MASQUE_SERVER_CERT, MASQUE_SERVER_KEY and MASQUE_CLIENT_ROOT point at a
# public certificate already on the server (Let's Encrypt and the like, cert
# and chain in PEM) and at the root the clients trust for it. Without them the
# server certificate is made from the internal CA. MASQUE_COVER_PROXY is a web
# server on the host (http://127.0.0.1:8080 and the like) whose site answers
# every request that is not a VPN session.
# If MASQUE_BIN / GEN_CONFIG are not already on disk (masque-setup.exe uploads
# them), the script downloads vpn-server-linux-* and gen-config.sh from the
# GitHub Release and checks SHA256SUMS.
set -euo pipefail

if [[ "$(id -u)" -ne 0 ]]; then
  echo "ERROR: run as root" >&2
  exit 1
fi

: "${MASQUE_PORT:?set MASQUE_PORT (UDP listen port)}"
: "${MASQUE_HOST:?set MASQUE_HOST (public hostname or IP)}"

MASQUE_RELEASE="${MASQUE_RELEASE:-v2.3.0}"
MASQUE_REPO="${MASQUE_REPO:-Next1971/masque-vpn}"

if [[ ! "$MASQUE_PORT" =~ ^[1-9][0-9]{0,4}$ ]] || (( MASQUE_PORT > 65535 )); then
  echo "ERROR: invalid MASQUE_PORT" >&2
  exit 1
fi

if [[ -n "${MASQUE_ALT_PORT:-}" ]]; then
  if [[ ! "$MASQUE_ALT_PORT" =~ ^[1-9][0-9]{0,4}$ ]] || (( MASQUE_ALT_PORT > 65535 )); then
    echo "ERROR: invalid MASQUE_ALT_PORT" >&2
    exit 1
  fi
  if [[ "$MASQUE_ALT_PORT" == "$MASQUE_PORT" || "$MASQUE_ALT_PORT" == "22" ]]; then
    echo "ERROR: MASQUE_ALT_PORT must be a different port, and not 22" >&2
    exit 1
  fi
fi

HOP_FIRST=0
HOP_LAST=0
if [[ -n "${MASQUE_HOP_PORTS:-}" ]]; then
  if [[ ! "$MASQUE_HOP_PORTS" =~ ^[0-9]{1,5}-[0-9]{1,5}$ ]]; then
    echo "ERROR: invalid MASQUE_HOP_PORTS (FIRST-LAST, for example 20000-29999)" >&2
    exit 1
  fi
  HOP_FIRST=$((10#${MASQUE_HOP_PORTS%-*}))
  HOP_LAST=$((10#${MASQUE_HOP_PORTS#*-}))
  if (( HOP_FIRST < 1 || HOP_LAST > 65535 || HOP_FIRST > HOP_LAST )); then
    echo "ERROR: invalid MASQUE_HOP_PORTS (FIRST-LAST, for example 20000-29999)" >&2
    exit 1
  fi
  # Port 22 redirected would lock SSH out; the listen port redirects to itself.
  if (( (HOP_FIRST <= 22 && HOP_LAST >= 22) || (HOP_FIRST <= MASQUE_PORT && HOP_LAST >= MASQUE_PORT) )); then
    echo "ERROR: MASQUE_HOP_PORTS must not include port 22 or ${MASQUE_PORT}" >&2
    exit 1
  fi
fi
if [[ -n "${MASQUE_SERVER_CERT:-}" || -n "${MASQUE_SERVER_KEY:-}" || -n "${MASQUE_CLIENT_ROOT:-}" ]]; then
  for v in MASQUE_SERVER_CERT MASQUE_SERVER_KEY MASQUE_CLIENT_ROOT; do
    if [[ -z "${!v:-}" ]]; then
      echo "ERROR: a public server certificate needs $v as well (MASQUE_SERVER_CERT, MASQUE_SERVER_KEY, MASQUE_CLIENT_ROOT)" >&2
      exit 1
    fi
  done
fi

if systemctl is-active --quiet masque 2>/dev/null; then
  echo "ERROR: masque.service is already running. Refusing to reinstall." >&2
  exit 1
fi
# Fresh install only. A stopped service, an existing CA, or a server config
# means certificates and client bundles are already in use.
if [[ -f /opt/masque/ca/ca.key || -f /opt/masque/config.server.toml ]]; then
  echo "ERROR: /opt/masque already has a CA or server config. Refusing to replace certificates, config, clients, or blocked_cns." >&2
  exit 1
fi
if { [[ -f /opt/masque/vpn-server || -x /opt/masque/bin/poc-server ]]; } && { [[ -f /etc/systemd/system/masque.service || -f /lib/systemd/system/masque.service ]]; }; then
  echo "ERROR: masque.service is already installed. Refusing to replace the unit or binary." >&2
  exit 1
fi

verify_sha256() {
  local file="$1"
  local sums="$2"
  local base want got
  base=$(basename "$file")
  want=$(awk -v b="$base" '$2==b || $2=="*"b {print $1; exit}' "$sums")
  if [[ -z "$want" ]]; then
    echo "ERROR: $base not listed in SHA256SUMS" >&2
    exit 1
  fi
  got=$(sha256sum "$file" | awk '{print $1}')
  if [[ "$want" != "$got" ]]; then
    echo "ERROR: SHA256 mismatch for $base" >&2
    exit 1
  fi
}

fetch_release_files() {
  local arch bin_name url work
  arch=$(uname -m)
  case "$arch" in
    x86_64) bin_name=vpn-server-linux-amd64 ;;
    aarch64|arm64) bin_name=vpn-server-linux-arm64 ;;
    *)
      echo "ERROR: unsupported architecture: $arch" >&2
      exit 1
      ;;
  esac
  url="https://github.com/${MASQUE_REPO}/releases/download/${MASQUE_RELEASE}"
  work=$(mktemp -d /tmp/masque-release.XXXXXX)
  export DEBIAN_FRONTEND=noninteractive
  if ! command -v curl >/dev/null 2>&1; then
    apt-get update -qq
    apt-get install -y -qq curl ca-certificates
  fi
  echo "Downloading ${MASQUE_RELEASE} (${bin_name})…"
  curl -fsSL -o "$work/SHA256SUMS" "$url/SHA256SUMS"
  curl -fsSL -o "$work/$bin_name" "$url/$bin_name"
  curl -fsSL -o "$work/gen-config.sh" "$url/gen-config.sh"
  verify_sha256 "$work/$bin_name" "$work/SHA256SUMS"
  verify_sha256 "$work/gen-config.sh" "$work/SHA256SUMS"
  chmod 0755 "$work/$bin_name" "$work/gen-config.sh"
  MASQUE_BIN="$work/$bin_name"
  GEN_CONFIG="$work/gen-config.sh"
}

if [[ -n "${MASQUE_BIN:-}" && -f "$MASQUE_BIN" && -n "${GEN_CONFIG:-}" && -f "$GEN_CONFIG" ]]; then
  :
else
  fetch_release_files
fi

if [[ ! -x "$MASQUE_BIN" ]] && [[ ! -f "$MASQUE_BIN" ]]; then
  echo "ERROR: server binary missing at $MASQUE_BIN" >&2
  exit 1
fi
if [[ ! -f "$GEN_CONFIG" ]]; then
  echo "ERROR: gen-config.sh missing at $GEN_CONFIG" >&2
  exit 1
fi

export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq openssl iptables iproute2

WAN_IF=$(ip -4 route show default 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="dev"){print $(i+1); exit}}')
if [[ -z "$WAN_IF" ]]; then
  echo "ERROR: cannot detect WAN interface (no default IPv4 route)" >&2
  exit 1
fi
if [[ ! "$WAN_IF" =~ ^[A-Za-z0-9._-]+$ ]]; then
  echo "ERROR: unexpected WAN interface name: $WAN_IF" >&2
  exit 1
fi

install -d -m 0755 /opt/masque/cert /opt/masque/ca
install -m 0755 "$MASQUE_BIN" /opt/masque/vpn-server

GEN_ARGS=(--host "$MASQUE_HOST" --port "$MASQUE_PORT" --out /opt/masque/generated --clients 1 --android-only
          --ca-name "${MASQUE_CA_NAME:-$MASQUE_HOST CA}" --ech-bin /opt/masque/vpn-server)
if [[ -n "${MASQUE_IP:-}" ]]; then
  GEN_ARGS+=(--ip "$MASQUE_IP")
fi
if [[ -n "${MASQUE_DIAL:-}" ]]; then
  GEN_ARGS+=(--dial "$MASQUE_DIAL")
fi
if [[ -n "${MASQUE_ALT_PORT:-}" ]]; then
  GEN_ARGS+=(--alt-port "$MASQUE_ALT_PORT")
fi
if [[ -n "${MASQUE_HOP_PORTS:-}" ]]; then
  GEN_ARGS+=(--hop-ports "${HOP_FIRST}-${HOP_LAST}")
fi
if [[ -n "${MASQUE_ECH_NAME:-}" ]]; then
  GEN_ARGS+=(--ech-name "$MASQUE_ECH_NAME")
fi
if [[ -n "${MASQUE_SERVER_CERT:-}" ]]; then
  GEN_ARGS+=(--server-cert "$MASQUE_SERVER_CERT" --server-key "$MASQUE_SERVER_KEY" --client-root "$MASQUE_CLIENT_ROOT")
fi
if [[ -n "${MASQUE_COVER_PROXY:-}" ]]; then
  GEN_ARGS+=(--cover-proxy "$MASQUE_COVER_PROXY")
fi
bash "$GEN_CONFIG" "${GEN_ARGS[@]}"

install -d -m 0755 /opt/masque/state /opt/masque/clients
# App issuance starts at masque-client-9 so test CN 1–8 (and the bootstrap
# unnumbered masque-client from this install) stay untouched.
if [[ ! -f /opt/masque/state/next_index ]]; then
  echo 9 > /opt/masque/state/next_index
fi
if [[ -n "${MASQUE_ALT_PORT:-}" ]]; then
  printf '%s\n' "$MASQUE_ALT_PORT" > /opt/masque/state/alt_port
  chmod 0644 /opt/masque/state/alt_port
fi
if [[ -n "${MASQUE_HOP_PORTS:-}" ]]; then
  printf '%s\n' "${HOP_FIRST}-${HOP_LAST}" > /opt/masque/state/hop_ports
  chmod 0644 /opt/masque/state/hop_ports
fi
install -m 0755 "$GEN_CONFIG" /opt/masque/gen-config.sh

install -m 0644 /opt/masque/generated/server/config.server.toml /opt/masque/config.server.toml
# With a public certificate the config points at it where the ACME client
# keeps it renewed; the server reloads it when the files change.
if [[ -z "${MASQUE_SERVER_CERT:-}" ]]; then
  install -m 0644 /opt/masque/generated/server/server.crt /opt/masque/cert/server.crt
  install -m 0600 /opt/masque/generated/server/server.key /opt/masque/cert/server.key
fi
install -m 0644 /opt/masque/generated/server/ca.crt /opt/masque/cert/ca.crt
install -m 0644 /opt/masque/generated/ca/ca.crt /opt/masque/ca/ca.crt
install -m 0600 /opt/masque/generated/ca/ca.key /opt/masque/ca/ca.key
if [[ -f /opt/masque/generated/server/ech.key ]]; then
  install -m 0600 /opt/masque/generated/server/ech.key /opt/masque/cert/ech.key
  install -m 0644 /opt/masque/generated/server/echconfig.der /opt/masque/cert/echconfig.der
  # Kept beside the CA so profiles issued later carry the same ECH config.
  install -m 0644 /opt/masque/generated/ca/echconfig.der /opt/masque/ca/echconfig.der
fi
if [[ -f /opt/masque/generated/ca/client-root.crt ]]; then
  install -m 0644 /opt/masque/generated/ca/client-root.crt /opt/masque/ca/client-root.crt
fi

cat > /etc/sysctl.d/99-masque-udp.conf << 'EOF'
net.core.rmem_max = 67108864
net.core.wmem_max = 67108864
EOF
sysctl --system >/dev/null 2>&1 || sysctl -p /etc/sysctl.d/99-masque-udp.conf >/dev/null

ALT_PRE=""
if [[ -n "${MASQUE_ALT_PORT:-}" ]]; then
  ALT_PRE="ExecStartPre=/bin/sh -c 'iptables -t nat -C PREROUTING -p udp --dport ${MASQUE_ALT_PORT} -j REDIRECT --to-ports ${MASQUE_PORT} 2>/dev/null || iptables -t nat -A PREROUTING -p udp --dport ${MASQUE_ALT_PORT} -j REDIRECT --to-ports ${MASQUE_PORT}'
ExecStartPre=/bin/sh -c 'iptables -t nat -C PREROUTING -p tcp --dport ${MASQUE_ALT_PORT} -j REDIRECT --to-ports ${MASQUE_PORT} 2>/dev/null || iptables -t nat -A PREROUTING -p tcp --dport ${MASQUE_ALT_PORT} -j REDIRECT --to-ports ${MASQUE_PORT}'
ExecStartPre=/bin/sh -c 'ip6tables -t nat -C PREROUTING -p udp --dport ${MASQUE_ALT_PORT} -j REDIRECT --to-ports ${MASQUE_PORT} 2>/dev/null || ip6tables -t nat -A PREROUTING -p udp --dport ${MASQUE_ALT_PORT} -j REDIRECT --to-ports ${MASQUE_PORT} || true'
ExecStartPre=/bin/sh -c 'ip6tables -t nat -C PREROUTING -p tcp --dport ${MASQUE_ALT_PORT} -j REDIRECT --to-ports ${MASQUE_PORT} 2>/dev/null || ip6tables -t nat -A PREROUTING -p tcp --dport ${MASQUE_ALT_PORT} -j REDIRECT --to-ports ${MASQUE_PORT} || true'
"
fi
HOP_PRE=""
if [[ -n "${MASQUE_HOP_PORTS:-}" ]]; then
  HOP_PRE="ExecStartPre=/bin/sh -c 'iptables -t nat -C PREROUTING -p udp --dport ${HOP_FIRST}:${HOP_LAST} -j REDIRECT --to-ports ${MASQUE_PORT} 2>/dev/null || iptables -t nat -A PREROUTING -p udp --dport ${HOP_FIRST}:${HOP_LAST} -j REDIRECT --to-ports ${MASQUE_PORT}'
ExecStartPre=/bin/sh -c 'iptables -t nat -C PREROUTING -p tcp --dport ${HOP_FIRST}:${HOP_LAST} -j REDIRECT --to-ports ${MASQUE_PORT} 2>/dev/null || iptables -t nat -A PREROUTING -p tcp --dport ${HOP_FIRST}:${HOP_LAST} -j REDIRECT --to-ports ${MASQUE_PORT}'
ExecStartPre=/bin/sh -c 'ip6tables -t nat -C PREROUTING -p udp --dport ${HOP_FIRST}:${HOP_LAST} -j REDIRECT --to-ports ${MASQUE_PORT} 2>/dev/null || ip6tables -t nat -A PREROUTING -p udp --dport ${HOP_FIRST}:${HOP_LAST} -j REDIRECT --to-ports ${MASQUE_PORT}'
ExecStartPre=/bin/sh -c 'ip6tables -t nat -C PREROUTING -p tcp --dport ${HOP_FIRST}:${HOP_LAST} -j REDIRECT --to-ports ${MASQUE_PORT} 2>/dev/null || ip6tables -t nat -A PREROUTING -p tcp --dport ${HOP_FIRST}:${HOP_LAST} -j REDIRECT --to-ports ${MASQUE_PORT}'
"
fi

cat > /etc/systemd/system/masque.service << EOF
[Unit]
Description=MASQUE VPN server (CONNECT-IP, UDP and TCP, mTLS)
After=network-online.target
Wants=network-online.target
StartLimitIntervalSec=60
StartLimitBurst=5

[Service]
Type=simple
WorkingDirectory=/opt/masque
Environment=GODEBUG=http2xconnect=1
ExecStartPre=/sbin/sysctl -w net.ipv4.ip_forward=1
ExecStartPre=/sbin/sysctl -w net.ipv6.conf.all.forwarding=1
ExecStartPre=/sbin/sysctl -w net.core.rmem_max=67108864
ExecStartPre=/sbin/sysctl -w net.core.wmem_max=67108864
ExecStartPre=/bin/sh -c 'iptables -t nat -C POSTROUTING -s 10.8.0.0/24 -o ${WAN_IF} -j MASQUERADE 2>/dev/null || iptables -t nat -A POSTROUTING -s 10.8.0.0/24 -o ${WAN_IF} -j MASQUERADE'
ExecStartPre=/bin/sh -c 'ip6tables -t nat -C POSTROUTING -s fd00:8::/64 -o ${WAN_IF} -j MASQUERADE 2>/dev/null || ip6tables -t nat -A POSTROUTING -s fd00:8::/64 -o ${WAN_IF} -j MASQUERADE || true'
ExecStartPre=/bin/sh -c 'iptables -C FORWARD -i masque0 -o ${WAN_IF} -j ACCEPT 2>/dev/null || iptables -I FORWARD 1 -i masque0 -o ${WAN_IF} -j ACCEPT'
ExecStartPre=/bin/sh -c 'iptables -C FORWARD -i ${WAN_IF} -o masque0 -m state --state RELATED,ESTABLISHED -j ACCEPT 2>/dev/null || iptables -I FORWARD 2 -i ${WAN_IF} -o masque0 -m state --state RELATED,ESTABLISHED -j ACCEPT'
ExecStartPre=/bin/sh -c 'ip6tables -C FORWARD -i masque0 -o ${WAN_IF} -j ACCEPT 2>/dev/null || ip6tables -I FORWARD 1 -i masque0 -o ${WAN_IF} -j ACCEPT || true'
ExecStartPre=/bin/sh -c 'ip6tables -C FORWARD -i ${WAN_IF} -o masque0 -m state --state RELATED,ESTABLISHED -j ACCEPT 2>/dev/null || ip6tables -I FORWARD 2 -i ${WAN_IF} -o masque0 -m state --state RELATED,ESTABLISHED -j ACCEPT || true'
${ALT_PRE}${HOP_PRE}ExecStart=/opt/masque/vpn-server -config /opt/masque/config.server.toml
User=root
AmbientCapabilities=CAP_NET_ADMIN CAP_NET_RAW
DeviceAllow=/dev/net/tun rw
Restart=on-failure
RestartSec=3
StandardOutput=journal
StandardError=journal

[Install]
WantedBy=multi-user.target
EOF

if command -v ufw >/dev/null 2>&1; then
  ufw allow "${MASQUE_PORT}/udp" comment 'MASQUE VPN' || true
  ufw allow "${MASQUE_PORT}/tcp" comment 'MASQUE VPN' || true
  echo "UFW: allowed UDP and TCP ${MASQUE_PORT}"
  if [[ -n "${MASQUE_ALT_PORT:-}" ]]; then
    ufw allow "${MASQUE_ALT_PORT}/udp" comment 'MASQUE VPN alt' || true
    ufw allow "${MASQUE_ALT_PORT}/tcp" comment 'MASQUE VPN alt' || true
    echo "UFW: allowed UDP and TCP ${MASQUE_ALT_PORT}"
  fi
  if [[ -n "${MASQUE_HOP_PORTS:-}" ]]; then
    ufw allow "${HOP_FIRST}:${HOP_LAST}/udp" comment 'MASQUE VPN port hopping' || true
    ufw allow "${HOP_FIRST}:${HOP_LAST}/tcp" comment 'MASQUE VPN port hopping' || true
    echo "UFW: allowed UDP and TCP ${HOP_FIRST}-${HOP_LAST}"
  fi
  # The tunnel interface itself: without this the default deny policy drops
  # what a client sends to the server's own tunnel address (for example a ping
  # to fd00:8::1), although forwarded traffic is unaffected.
  ufw allow in on masque0 comment 'MASQUE VPN tunnel' || true
  echo "UFW: allowed traffic arriving on masque0"
  if ufw status 2>/dev/null | grep -qi 'Status: active'; then
    ufw reload || true
  fi
else
  echo "UFW: not installed (skipped)"
fi

systemctl daemon-reload
systemctl enable --now masque.service
sleep 2
if ! systemctl is-active --quiet masque; then
  journalctl -u masque -n 40 --no-pager >&2 || true
  echo "ERROR: masque.service failed to start" >&2
  exit 1
fi

echo "WAN_IF=${WAN_IF}"
udp_line=$(ss -H -ulnp 2>/dev/null | grep -E ":${MASQUE_PORT}([[:space:]]|$)" || true)
tcp_line=$(ss -H -tlnp 2>/dev/null | grep -E ":${MASQUE_PORT}([[:space:]]|$)" || true)
if [[ "$udp_line" == *vpn-server* ]]; then
  echo "UDP_LISTEN_OK ${MASQUE_PORT}"
else
  echo "WARNING: MASQUE is not listening on UDP ${MASQUE_PORT} (${udp_line:-nothing bound})"
fi
if [[ "$tcp_line" == *vpn-server* ]]; then
  echo "TCP_LISTEN_OK ${MASQUE_PORT}"
else
  echo "WARNING: MASQUE is not listening on TCP ${MASQUE_PORT} (${tcp_line:-nothing bound}). UDP may still work."
fi
if [[ -n "${MASQUE_ALT_PORT:-}" ]]; then
  if ! iptables -t nat -C PREROUTING -p udp --dport "${MASQUE_ALT_PORT}" -j REDIRECT --to-ports "${MASQUE_PORT}"; then
    echo "ERROR: UDP redirect ${MASQUE_ALT_PORT} -> ${MASQUE_PORT} is missing" >&2
    exit 1
  fi
  if ! iptables -t nat -C PREROUTING -p tcp --dport "${MASQUE_ALT_PORT}" -j REDIRECT --to-ports "${MASQUE_PORT}"; then
    echo "ERROR: TCP redirect ${MASQUE_ALT_PORT} -> ${MASQUE_PORT} is missing" >&2
    exit 1
  fi
  echo "ALT_REDIRECT_OK ${MASQUE_ALT_PORT} -> ${MASQUE_PORT}"
fi
if [[ -n "${MASQUE_HOP_PORTS:-}" ]]; then
  if ! iptables -t nat -C PREROUTING -p udp --dport "${HOP_FIRST}:${HOP_LAST}" -j REDIRECT --to-ports "${MASQUE_PORT}"; then
    echo "ERROR: UDP redirect ${HOP_FIRST}:${HOP_LAST} -> ${MASQUE_PORT} is missing" >&2
    exit 1
  fi
  if ! iptables -t nat -C PREROUTING -p tcp --dport "${HOP_FIRST}:${HOP_LAST}" -j REDIRECT --to-ports "${MASQUE_PORT}"; then
    echo "ERROR: TCP redirect ${HOP_FIRST}:${HOP_LAST} -> ${MASQUE_PORT} is missing" >&2
    exit 1
  fi
  echo "HOP_REDIRECT_OK ${HOP_FIRST}-${HOP_LAST} -> ${MASQUE_PORT}"
fi
if [[ -f /opt/masque/cert/echconfig.der ]]; then
  echo "ECH_OK /opt/masque/cert/echconfig.der (profiles carry it as [tls].ech)"
fi
echo "LISTEN_OK"
