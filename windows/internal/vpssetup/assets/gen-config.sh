#!/usr/bin/env bash
#
# gen-config.sh — MASQUE VPN configuration & certificate generator.
#
# Creates an internal Certificate Authority (CA), a server certificate, and one
# or more client certificates, then produces ready-to-use bundles:
#
#   out/
#   ├── ca/                     internal CA (ca.crt, ca.key)   [KEEP ca.key SECRET]
#   │                           echconfig.der when ECH is generated
#   ├── server/                 server bundle
#   │   ├── config.server.toml  server config (points at server.crt/key + ca.crt)
#   │   ├── server.crt
#   │   ├── server.key          [SECRET]
#   │   ├── ca.crt
#   │   ├── echconfig.der       the ECH config clients get (when ECH is generated)
#   │   └── ech.key             its key   [SECRET]
#   ├── windows/                Windows client bundle
#   │   ├── profile.client.toml
#   │   └── certs/{ca.crt, client.crt, client.key}
#   └── android/                Android client bundle
#       ├── profile.masque      (same TOML format, ready to import in the app)
#       └── certs/{ca.crt, client.crt, client.key}
#
# mTLS model: a single internal CA signs the server cert and every client cert.
# The server verifies clients against ca.crt (client_ca); each client verifies
# the server against the same ca.crt. Keys are EC P-256 (fast, small).
# With --server-cert the server certificate is a public one (Let's Encrypt and
# the like): the config then points at it where it is, the clients trust
# --client-root instead of the internal CA, and client certificates are still
# signed by the internal CA.
#
# Encrypted Client Hello (ECH): when the server binary is available
# (--ech-bin), an ECH key is generated and every profile carries its config as
# [tls].ech. The client then hides the server name inside the ClientHello and
# shows only the ECH public name. The config lives in the profile, not in DNS.
#
# Usage:
#   ./gen-config.sh --host <SERVER_HOST> [options]
#
# Required:
#   --host HOST         Public server hostname or IP that clients connect to and
#                       that appears in the server certificate SAN.
#                       Example: vpn.example.com  or  203.0.113.10
#
# Options:
#   --port PORT         UDP port the server listens on (default: 4433).
#   --alt-port PORT     Optional second UDP port written into client profiles
#                       as [server].alt_port (same host). Clients race both.
#   --hop-ports RANGE   Optional port range, FIRST-LAST, written into client
#                       profiles as [server].hop_ports. The server redirects it
#                       to its port (install.sh: MASQUE_HOP_PORTS); clients pick
#                       another port of it for every connection.
#   --ip IP             Extra IP to add to the server certificate SAN
#                       (use when --host is a domain but clients may also dial by IP).
#   --dial HOST         Address written into client profiles (default: --host).
#                       Use an IPv6 literal so clients QUIC to AAAA (v1.5.6).
#   --clients N         Number of client bundles to generate (default: 1).
#                       With N>1, output goes to windows-1/, android-1/, ...
#   --index N           Issue a single client with CN masque-client-N (does not
#                       reuse the unnumbered masque-client CN). Implies --clients 1.
#   --android-only      Write profile.masque only (no windows/ toml + certs).
#   --client-only       Do not create a CA or server cert; requires --reuse-ca.
#                       Use this to add devices without replacing server.crt.
#   --ca-name NAME      Common Name of the internal CA (default "<HOST> CA").
#                       Every installation gets a name of its own.
#   --ech-bin PATH      vpn-server binary, used to generate the ECH key
#                       (default: $MASQUE_BIN). Without one no ECH config is
#                       made and the profiles have no ech key.
#   --ech-name NAME     Public name of the ECH config: the server name a
#                       middlebox sees. Default: --host when that is a domain.
#                       An IP address cannot be a public name, so with an IP
#                       host ECH needs --ech-name.
#   --ech-config FILE   --client-only: the server's echconfig.der to put into
#                       the profiles (default: echconfig.der in --reuse-ca).
#   --no-ech            Do not generate an ECH config.
#   --server-cert FILE  Use an existing server certificate (PEM, with its
#   --server-key FILE   chain) instead of making one. --host must be the
#                       certificate's name and --client-root is required.
#   --client-root FILE  Root certificate (PEM) the clients trust for the
#                       server. Default: the internal CA. With --server-cert
#                       it is the public root, e.g. ISRG Root X1.
#   --cover-proxy URL   Web server (http://127.0.0.1:8080 and the like) that
#                       answers every request which is not a VPN session, in
#                       place of the built-in page. The visitor's Host header
#                       is passed on unchanged.
#   --days N            Certificate validity in days (default: 825).
#   --out DIR           Output directory (default: ./out).
#   --pool CIDR         Client address pool (default: 10.8.0.0/24).
#   --tun-addr CIDR     Server TUN address (default: 10.8.0.1/24).
#   --route CIDR        Route advertised to clients (default: 0.0.0.0/0 = full tunnel).
#   --pool-v6 CIDR      IPv6 client pool (default: fd00:8::/64). Empty to disable.
#   --tun-addr-v6 CIDR  Server IPv6 TUN address (default: fd00:8::1/64).
#   --route-v6 CIDR     IPv6 route advertised (default: ::/0).
#   --dns "a,b"         Comma-separated DNS servers for clients (default: 1.1.1.1).
#   --reuse-ca DIR      Reuse an existing CA from DIR (must contain ca.crt + ca.key)
#                       instead of creating a new one. Use this to add more clients
#                       later without invalidating existing certificates.
#   -h, --help          Show this help.
#
# Examples:
#   ./gen-config.sh --host vpn.example.com --ip 203.0.113.10
#   ./gen-config.sh --host 203.0.113.10 --clients 3
#   ./gen-config.sh --host vpn.example.com --reuse-ca ./out/ca --clients 1
#   ./gen-config.sh --host vpn.example.com --reuse-ca ./out/ca \
#       --client-only --android-only --index 9 --out /tmp/c9
#   ./gen-config.sh --host vpn.example.com --ech-bin ./vpn-server \
#       --server-cert /etc/letsencrypt/live/vpn.example.com/fullchain.pem \
#       --server-key /etc/letsencrypt/live/vpn.example.com/privkey.pem \
#       --client-root isrgrootx1.pem --cover-proxy http://127.0.0.1:8080
#

set -euo pipefail

# ---- defaults ---------------------------------------------------------------
HOST=""
PORT="4433"
ALT_PORT=""
HOP_PORTS=""
EXTRA_IP=""
DIAL_HOST=""
CLIENTS="1"
DAYS="825"
OUT="./out"
POOL="10.8.0.0/24"
TUN_ADDR="10.8.0.1/24"
ROUTE="0.0.0.0/0"
POOL_V6="fd00:8::/64"
TUN_ADDR_V6="fd00:8::1/64"
ROUTE_V6="::/0"
DNS="1.1.1.1"
REUSE_CA=""
INDEX=""
ANDROID_ONLY=0
CLIENT_ONLY=0
CA_NAME=""
ECH_BIN="${MASQUE_ECH_BIN:-${MASQUE_BIN:-}}"
ECH_NAME=""
ECH_CONFIG=""
NO_ECH=0
SERVER_CERT=""
SERVER_KEY=""
CLIENT_ROOT=""
COVER_PROXY=""

usage() { sed -n '2,/^set -euo pipefail$/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'; exit "${1:-0}"; }

# ---- parse args -------------------------------------------------------------
while [ $# -gt 0 ]; do
  case "$1" in
    --host)     HOST="$2"; shift 2 ;;
    --port)     PORT="$2"; shift 2 ;;
    --alt-port) ALT_PORT="$2"; shift 2 ;;
    --hop-ports) HOP_PORTS="$2"; shift 2 ;;
    --ip)       EXTRA_IP="$2"; shift 2 ;;
    --dial)     DIAL_HOST="$2"; shift 2 ;;
    --clients)  CLIENTS="$2"; shift 2 ;;
    --days)     DAYS="$2"; shift 2 ;;
    --out)      OUT="$2"; shift 2 ;;
    --pool)     POOL="$2"; shift 2 ;;
    --tun-addr) TUN_ADDR="$2"; shift 2 ;;
    --route)    ROUTE="$2"; shift 2 ;;
    --pool-v6)      POOL_V6="$2"; shift 2 ;;
    --tun-addr-v6)  TUN_ADDR_V6="$2"; shift 2 ;;
    --route-v6)     ROUTE_V6="$2"; shift 2 ;;
    --dns)      DNS="$2"; shift 2 ;;
    --reuse-ca)     REUSE_CA="$2"; shift 2 ;;
    --index)        INDEX="$2"; shift 2 ;;
    --android-only) ANDROID_ONLY=1; shift ;;
    --client-only)  CLIENT_ONLY=1; shift ;;
    --ca-name)      CA_NAME="$2"; shift 2 ;;
    --ech-bin)      ECH_BIN="$2"; shift 2 ;;
    --ech-name)     ECH_NAME="$2"; shift 2 ;;
    --ech-config)   ECH_CONFIG="$2"; shift 2 ;;
    --no-ech)       NO_ECH=1; shift ;;
    --server-cert)  SERVER_CERT="$2"; shift 2 ;;
    --server-key)   SERVER_KEY="$2"; shift 2 ;;
    --client-root)  CLIENT_ROOT="$2"; shift 2 ;;
    --cover-proxy)  COVER_PROXY="$2"; shift 2 ;;
    -h|--help)  usage 0 ;;
    *) echo "Unknown option: $1" >&2; usage 1 ;;
  esac
done

if [ -z "$HOST" ]; then
  echo "ERROR: --host is required." >&2
  usage 1
fi
command -v openssl >/dev/null 2>&1 || { echo "ERROR: openssl not found." >&2; exit 1; }

if [ -n "$INDEX" ]; then
  [[ "$INDEX" =~ ^[1-9][0-9]*$ ]] || { echo "ERROR: --index must be a positive integer." >&2; exit 1; }
  CLIENTS="1"
fi
if [ "$CLIENT_ONLY" -eq 1 ]; then
  [ -n "$REUSE_CA" ] || { echo "ERROR: --client-only requires --reuse-ca." >&2; exit 1; }
fi

# An existing (public) server certificate.
abs_path() { local d; d="$(cd "$(dirname "$1")" && pwd)"; printf '%s/%s' "$d" "$(basename "$1")"; }
if [ -n "$SERVER_CERT" ] || [ -n "$SERVER_KEY" ]; then
  if [ "$CLIENT_ONLY" -eq 1 ]; then
    echo "ERROR: --server-cert is not used with --client-only (the server is not touched)." >&2; exit 1
  fi
  { [ -n "$SERVER_CERT" ] && [ -n "$SERVER_KEY" ]; } || { echo "ERROR: --server-cert and --server-key go together." >&2; exit 1; }
  { [ -f "$SERVER_CERT" ] && [ -f "$SERVER_KEY" ]; } || { echo "ERROR: --server-cert/--server-key file not found." >&2; exit 1; }
  [ -n "$CLIENT_ROOT" ] || { echo "ERROR: --server-cert needs --client-root: the root certificate the clients trust for it." >&2; exit 1; }
fi
if [ -n "$CLIENT_ROOT" ]; then
  [ -f "$CLIENT_ROOT" ] || { echo "ERROR: --client-root $CLIENT_ROOT not found." >&2; exit 1; }
  CLIENT_ROOT="$(abs_path "$CLIENT_ROOT")"
fi
[ -z "$CA_NAME" ] || [[ "$CA_NAME" != */* ]] || { echo "ERROR: --ca-name must not contain '/'." >&2; exit 1; }
if [ -n "$COVER_PROXY" ]; then
  if [ "$CLIENT_ONLY" -eq 1 ] || [[ ! "$COVER_PROXY" =~ ^https?://[A-Za-z0-9.:-]+(:[0-9]+)?/?$ ]]; then
    echo "ERROR: --cover-proxy takes an http:// or https:// origin such as http://127.0.0.1:8080, and is not used with --client-only." >&2
    exit 1
  fi
fi

# Detect whether HOST is an IP address (so it goes into SAN as IP, not DNS).
is_ip() { [[ "$1" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]; }
is_ip6() { [[ "$1" == *:* ]]; }

# Client profile host:port. IPv6 literals need brackets.
client_addr() {
  local h="${DIAL_HOST:-$HOST}"
  if is_ip6 "$h"; then
    printf '[%s]:%s' "$h" "$PORT"
  else
    printf '%s:%s' "$h" "$PORT"
  fi
}

# Build a TOML dns array from a comma list: "1.1.1.1,8.8.8.8" -> "1.1.1.1", "8.8.8.8"
dns_toml() {
  local out="" first=1 d
  IFS=',' read -ra arr <<< "$DNS"
  for d in "${arr[@]}"; do
    d="$(echo "$d" | xargs)"   # trim
    [ -z "$d" ] && continue
    if [ $first -eq 1 ]; then out="\"$d\""; first=0; else out="$out, \"$d\""; fi
  done
  echo "$out"
}

# ech_offset FILE: where the ECHConfig starts. 0 for a bare ECHConfig (fe 0d
# ...), 2 when it is wrapped in an ECHConfigList (two bytes of length first).
# Fails for anything else.
ech_offset() {
  local h
  h="$(od -An -tx1 -N4 "$1" | tr -d ' \n')"
  if [[ "$h" == fe0d* ]]; then echo 0
  elif [[ "$h" == ????fe0d* ]]; then echo 2
  else return 1
  fi
}

# ech_u16 FILE OFFSET: the big-endian uint16 at OFFSET.
ech_u16() {
  local a b
  a=$(od -An -tu1 -j "$2" -N1 "$1" | tr -d ' \n')
  b=$(od -An -tu1 -j $(( $2 + 1 )) -N1 "$1" | tr -d ' \n')
  [ -n "$a" ] && [ -n "$b" ] || return 1
  echo $(( a * 256 + b ))
}

# ech_public_name FILE: the name an ECHConfig shows to the network. The fields
# are read from the start of the config (RFC 9849): config_id, KEM, the public
# key, the cipher suites, then the public name. The last three carry a
# two-byte length.
ech_public_name() {
  local f="$1" o n
  o="$(ech_offset "$f")" || return 1
  o=$((o + 2 + 2 + 1 + 2))                     # version, contents length, config_id, KEM
  n=$(ech_u16 "$f" "$o") || return 1; o=$((o + 2 + n))   # public key
  n=$(ech_u16 "$f" "$o") || return 1; o=$((o + 2 + n))   # cipher suites
  n=$(ech_u16 "$f" "$o") || return 1; o=$((o + 2))       # public name
  [ "$n" -gt 0 ] && [ $((o + n)) -le "$(wc -c < "$f")" ] || return 1
  dd if="$f" bs=1 skip="$o" count="$n" 2>/dev/null
}

echo "==> Output directory: $OUT"
mkdir -p "$OUT"

# ---- 1. Certificate Authority ----------------------------------------------
CADIR="$OUT/ca"
if [ "$CLIENT_ONLY" -eq 1 ]; then
  echo "==> Client-only: using CA from $REUSE_CA (server cert unchanged)"
  [ -f "$REUSE_CA/ca.crt" ] && [ -f "$REUSE_CA/ca.key" ] || { echo "ERROR: $REUSE_CA must contain ca.crt and ca.key." >&2; exit 1; }
  mkdir -p "$CADIR"
  cp "$REUSE_CA/ca.crt" "$CADIR/ca.crt"
  cp "$REUSE_CA/ca.key" "$CADIR/ca.key"
  chmod 600 "$CADIR/ca.key"
  # What the server was set up with, so new profiles match the older ones.
  if [ -z "$ECH_CONFIG" ] && [ "$NO_ECH" -eq 0 ] && [ -f "$REUSE_CA/echconfig.der" ]; then
    ECH_CONFIG="$REUSE_CA/echconfig.der"
  fi
  if [ -z "$CLIENT_ROOT" ] && [ -f "$REUSE_CA/client-root.crt" ]; then
    CLIENT_ROOT="$REUSE_CA/client-root.crt"
  fi
else
if [ -n "$REUSE_CA" ]; then
  echo "==> Reusing CA from: $REUSE_CA"
  [ -f "$REUSE_CA/ca.crt" ] && [ -f "$REUSE_CA/ca.key" ] || { echo "ERROR: $REUSE_CA must contain ca.crt and ca.key." >&2; exit 1; }
  mkdir -p "$CADIR"
  cp "$REUSE_CA/ca.crt" "$CADIR/ca.crt"
  cp "$REUSE_CA/ca.key" "$CADIR/ca.key"
else
  [ -n "$CA_NAME" ] || CA_NAME="$HOST CA"
  echo "==> Creating internal CA (EC P-256): CN=$CA_NAME"
  mkdir -p "$CADIR"
  openssl ecparam -name prime256v1 -genkey -noout -out "$CADIR/ca.key"
  openssl req -new -x509 -key "$CADIR/ca.key" -sha256 -days "$DAYS" \
    -subj "/CN=$CA_NAME" -out "$CADIR/ca.crt"
fi
chmod 600 "$CADIR/ca.key"
if [ -n "$CLIENT_ROOT" ]; then
  cp "$CLIENT_ROOT" "$CADIR/client-root.crt"
fi
fi

# ---- 2. Server certificate (with SAN) ---------------------------------------
ECH_B64=""
if [ "$CLIENT_ONLY" -eq 0 ]; then
SRVDIR="$OUT/server"
mkdir -p "$SRVDIR"

if [ -n "$SERVER_CERT" ]; then
  SERVER_CERT="$(abs_path "$SERVER_CERT")"
  SERVER_KEY="$(abs_path "$SERVER_KEY")"
  echo "==> Using the existing server certificate: $SERVER_CERT"
  # The key must belong to the certificate, the name must be in it, and the
  # clients' root must lead to it: a mistake here only shows on the clients.
  [ "$(openssl x509 -in "$SERVER_CERT" -pubkey -noout)" = "$(openssl pkey -in "$SERVER_KEY" -pubout)" ] \
    || { echo "ERROR: $SERVER_KEY is not the key of $SERVER_CERT." >&2; exit 1; }
  if is_ip "$HOST" || is_ip6 "$HOST"; then
    openssl x509 -in "$SERVER_CERT" -noout -checkip "$HOST" | grep -q 'does match' \
      || { echo "ERROR: $SERVER_CERT does not cover the IP address $HOST." >&2; exit 1; }
  else
    openssl x509 -in "$SERVER_CERT" -noout -checkhost "$HOST" | grep -q 'does match' \
      || { echo "ERROR: $SERVER_CERT does not cover the name $HOST." >&2; exit 1; }
  fi
  openssl verify -CAfile "$CLIENT_ROOT" -untrusted "$SERVER_CERT" "$SERVER_CERT" >/dev/null \
    || { echo "ERROR: $SERVER_CERT does not verify against --client-root $CLIENT_ROOT." >&2; exit 1; }
  echo "==> Clients will trust the root in: $CLIENT_ROOT"
else
echo "==> Creating server certificate for host: $HOST"

# Compose SAN entries.
SAN="DNS:localhost,IP:127.0.0.1"
if is_ip "$HOST" || is_ip6 "$HOST"; then
  SAN="IP:$HOST,$SAN"
else
  SAN="DNS:$HOST,$SAN"
fi
if [ -n "$EXTRA_IP" ]; then
  SAN="$SAN,IP:$EXTRA_IP"
fi
if [ -n "$DIAL_HOST" ] && [ "$DIAL_HOST" != "$HOST" ] && [ "$DIAL_HOST" != "$EXTRA_IP" ]; then
  if is_ip "$DIAL_HOST" || is_ip6 "$DIAL_HOST" ]; then
    SAN="$SAN,IP:$DIAL_HOST"
  fi
fi

openssl ecparam -name prime256v1 -genkey -noout -out "$SRVDIR/server.key"
openssl req -new -key "$SRVDIR/server.key" -subj "/CN=$HOST" -out "$SRVDIR/server.csr"
openssl x509 -req -in "$SRVDIR/server.csr" -CA "$CADIR/ca.crt" -CAkey "$CADIR/ca.key" \
  -CAcreateserial -sha256 -days "$DAYS" \
  -extfile <(printf "subjectAltName=%s\nextendedKeyUsage=serverAuth\n" "$SAN") \
  -out "$SRVDIR/server.crt"
rm -f "$SRVDIR/server.csr"
chmod 600 "$SRVDIR/server.key"
SERVER_CERT="/opt/masque/cert/server.crt"
SERVER_KEY="/opt/masque/cert/server.key"
fi
# Client certificates are verified against this CA, whichever certificate the
# server presents itself.
cp "$CADIR/ca.crt" "$SRVDIR/ca.crt"

# ---- 2b. ECH key and config -------------------------------------------------
# The public name is what an observer of the ClientHello sees. An IP address
# cannot be one, so an IP host only gets ECH with --ech-name.
if [ "$NO_ECH" -eq 0 ]; then
  if [ -z "$ECH_NAME" ]; then
    if is_ip "$HOST" || is_ip6 "$HOST"; then
      echo "==> ECH off: --host is an IP address and --ech-name was not given"
    else
      ECH_NAME="$HOST"
    fi
  fi
  if [ -n "$ECH_NAME" ]; then
    if [ "${ECH_NAME,,}" = "cloudflare-ech.com" ]; then
      echo "ERROR: --ech-name must be a domain this server answers for. cloudflare-ech.com is Cloudflare's own public name; on another server it marks the handshake as unusual." >&2
      exit 1
    fi
    if [ -z "$ECH_BIN" ] || [ ! -f "$ECH_BIN" ]; then
      echo "==> ECH off: no server binary to generate the key (pass --ech-bin /path/to/vpn-server)"
    else
      # The server bundle is made from scratch, so an ECH key of an earlier
      # run into the same directory goes.
      rm -f "$SRVDIR/ech.key" "$SRVDIR/echconfig.der"
      echo "==> Generating the ECH key for public name: $ECH_NAME"
      if ! "$ECH_BIN" -gen-ech -ech-name "$ECH_NAME" -ech-out "$SRVDIR" | sed 's/^/    /'; then
        echo "ERROR: ECH generation failed (is $ECH_BIN a vpn-server of this version?)." >&2
        exit 1
      fi
      cp "$SRVDIR/echconfig.der" "$CADIR/echconfig.der"
      chmod 600 "$SRVDIR/ech.key"
      ECH_B64="$(openssl base64 -A -in "$SRVDIR/echconfig.der")"
    fi
  fi
fi

# ---- 3. Server config -------------------------------------------------------
ECH_TOML=""
if [ -n "$ECH_B64" ]; then
  ECH_TOML="ech_config = \"/opt/masque/cert/echconfig.der\"   # ECH: the server name is encrypted in the ClientHello
ech_key    = \"/opt/masque/cert/ech.key\""
fi
COVER_TOML=""
if [ -n "$COVER_PROXY" ]; then
  COVER_TOML="cover_proxy = \"$COVER_PROXY\"   # non-VPN requests are answered by this site"
fi
cat > "$SRVDIR/config.server.toml" <<TOML
# MASQUE VPN server config (connect-ip-go, mTLS).
# Generated by gen-config.sh. Paths below assume the server bundle is deployed
# to /opt/masque/ (adjust if you use a different directory).
[server]
bind        = "[::]:$PORT"
server_name = "$HOST"

[tls]
cert      = "$SERVER_CERT"
key       = "$SERVER_KEY"
client_ca = "/opt/masque/cert/ca.crt"   # mTLS: clients are verified against this CA
$ECH_TOML
$COVER_TOML

[tun]
name = "masque0"
mtu  = 1369

[network]
tun_addr     = "$TUN_ADDR"
pool_cidr    = "$POOL"
route        = "$ROUTE"
tun_addr_v6  = "$TUN_ADDR_V6"
pool_cidr_v6 = "$POOL_V6"
route_v6     = "$ROUTE_V6"
TOML
else
  # Client-only: the ECH config the server already has. --ech-config names
  # it; without that, echconfig.der next to the reused CA is used.
  if [ "$NO_ECH" -eq 0 ] && [ -n "$ECH_CONFIG" ]; then
    [ -f "$ECH_CONFIG" ] || { echo "ERROR: --ech-config $ECH_CONFIG not found." >&2; exit 1; }
    ech_offset "$ECH_CONFIG" >/dev/null || { echo "ERROR: --ech-config $ECH_CONFIG is not an ECH config." >&2; exit 1; }
    ECH_B64="$(openssl base64 -A -in "$ECH_CONFIG")"
    if [ -z "$ECH_NAME" ]; then
      ECH_NAME="$(ech_public_name "$ECH_CONFIG")" || { echo "ERROR: cannot read the public name from $ECH_CONFIG." >&2; exit 1; }
    fi
  fi
fi

# ---- 4. Client bundles ------------------------------------------------------
DNS_ARR="$(dns_toml "$DNS")"
# The certificate the clients verify the server with: the internal CA, or
# --client-root when the server certificate is a public one.
ROOT_CRT="${CLIENT_ROOT:-$CADIR/ca.crt}"
[ -f "$ROOT_CRT" ] || { echo "ERROR: client root $ROOT_CRT not found." >&2; exit 1; }

make_client() {
  local idx="$1" cn windir anddir
  if [ -n "$INDEX" ]; then
    cn="masque-client-$INDEX"
    windir="$OUT/windows"
    anddir="$OUT/android"
  elif [ "$CLIENTS" -eq 1 ]; then
    cn="masque-client"
    windir="$OUT/windows"
    anddir="$OUT/android"
  else
    cn="masque-client-$idx"
    windir="$OUT/windows-$idx"
    anddir="$OUT/android-$idx"
  fi
  echo "==> Creating client certificate: $cn"

  local tmp
  tmp="$(mktemp -d)"
  openssl ecparam -name prime256v1 -genkey -noout -out "$tmp/client.key"
  openssl req -new -key "$tmp/client.key" -subj "/CN=$cn" -out "$tmp/client.csr"
  openssl x509 -req -in "$tmp/client.csr" -CA "$CADIR/ca.crt" -CAkey "$CADIR/ca.key" \
    -CAcreateserial -sha256 -days "$DAYS" \
    -extfile <(printf "extendedKeyUsage=clientAuth\n") \
    -out "$tmp/client.crt"

  if [ "$ANDROID_ONLY" -eq 0 ]; then
  # --- Windows bundle (backslash paths) ---
  mkdir -p "$windir/certs"
  cp "$ROOT_CRT" "$windir/certs/ca.crt"
  cp "$tmp/client.crt" "$windir/certs/client.crt"
  cp "$tmp/client.key" "$windir/certs/client.key"
  local alt_toml=""
  if [ -n "${ALT_PORT:-}" ] && [ "$ALT_PORT" != "$PORT" ]; then
    alt_toml="alt_port    = $ALT_PORT"$'\n'
  fi
  local hop_toml=""
  if [ -n "${HOP_PORTS:-}" ]; then
    hop_toml="hop_ports   = \"$HOP_PORTS\""$'\n'
  fi
  local ech_toml=""
  if [ -n "$ECH_B64" ]; then
    ech_toml="ech         = \"$ECH_B64\"   # Encrypted Client Hello; remove the line to turn it off"$'\n'
  fi
  cat > "$windir/profile.client.toml" <<TOML
# MASQUE VPN — Windows client profile.
# Place this file next to vpn-client.exe; keep the certs/ folder alongside it.
[server]
server      = "$(client_addr)"
server_name = "$HOST"
$alt_toml$hop_toml
[tls]
ca   = "certs\\\\ca.crt"
cert = "certs\\\\client.crt"
key  = "certs\\\\client.key"
$ech_toml
# Disable server certificate verification. INSECURE — troubleshooting only.
insecure = false

[tun]
tun_name = "masque0"
mtu      = 1369
dns      = [$DNS_ARR]
TOML
  fi

  # --- Android / Windows GUI bundle (self-contained profile.masque) ---
  # The Android app imports a SELF-CONTAINED .masque profile with inline PEM
  # blocks (it has no filesystem paths to certs). Keys: [server].address/name,
  # [tun].dns, [tls].ca/cert/key as triple-quoted PEM, and [tls].ech as base64.
  # See ProfileStore.kt.
  mkdir -p "$anddir/certs"
  cp "$ROOT_CRT" "$anddir/certs/ca.crt"
  cp "$tmp/client.crt" "$anddir/certs/client.crt"
  cp "$tmp/client.key" "$anddir/certs/client.key"

  local first_dns
  first_dns="$(echo "$DNS" | cut -d',' -f1 | xargs)"
  {
    echo "# MASQUE VPN — Android client profile. Import this file in the app."
    echo "[server]"
    echo "address = \"$(client_addr)\""
    echo "name    = \"$HOST\""
    if [ -n "${ALT_PORT:-}" ] && [ "$ALT_PORT" != "$PORT" ]; then
      echo "alt_port = $ALT_PORT"
    fi
    if [ -n "${HOP_PORTS:-}" ]; then
      echo "hop_ports = \"$HOP_PORTS\""
    fi
    echo ""
    echo "[tun]"
    echo "dns = \"$first_dns\""
    echo ""
    echo "[tls]"
    echo "ca = \"\"\""
    cat "$ROOT_CRT"
    echo "\"\"\""
    echo "cert = \"\"\""
    cat "$tmp/client.crt"
    echo "\"\"\""
    echo "key = \"\"\""
    cat "$tmp/client.key"
    echo "\"\"\""
    if [ -n "$ECH_B64" ]; then
      echo "# Encrypted Client Hello: the server name is encrypted in the ClientHello."
      echo "# Remove the line to turn it off."
      echo "ech = \"$ECH_B64\""
    fi
  } > "$anddir/profile.masque"

  chmod 600 "$anddir/profile.masque" "$anddir/certs/client.key"
  if [ "$ANDROID_ONLY" -eq 0 ]; then
    chmod 600 "$windir/certs/client.key"
  fi
  rm -rf "$tmp"
}

for i in $(seq 1 "$CLIENTS"); do
  make_client "$i"
done

# ---- 5. Summary -------------------------------------------------------------
ECH_LINE="off (the profiles have no ech key)"
if [ -n "$ECH_B64" ]; then
  ECH_LINE="on, public name ${ECH_NAME:-$(basename "$ECH_CONFIG")} (profiles carry it as [tls].ech)"
fi

cat <<EOF

==============================================================================
Done. Generated under: $OUT

Server bundle  -> $OUT/server/   (deploy to /opt/masque/: put certs in
                                  /opt/masque/cert/ and config.server.toml in
                                  /opt/masque/config.server.toml)
CA             -> $OUT/ca/       (KEEP ca.key SECRET; back it up to add clients later)
ECH            -> $ECH_LINE
Clients trust  -> $ROOT_CRT
Windows client -> $OUT/windows*/ (ship profile.client.toml + certs/ with vpn-client.exe)
Android client -> $OUT/android*/ (import profile.masque; certs/ travels with it)

SECURITY NOTES
  * Never commit or publish *.key files (ca.key, server.key, client.key, ech.key).
  * 'insecure = false' is the safe default. Only enable it to work around a
    certificate problem you understand.
  * To add more clients later without breaking existing ones:
      ./gen-config.sh --host $HOST --reuse-ca $OUT/ca --clients 1
==============================================================================
EOF
