# MASQUE VPN server installation

This guide describes the server in [v2.4.0](../../releases/tag/v2.4.0): Encrypted Client Hello, a cover site, an optional public server certificate, QUIC version 2, and an optional port range redirected to the server's port, with HTTP/3 CONNECT-IP over QUIC/UDP and HTTP/2 CONNECT-IP over TLS/TCP on the same port number (see [v2.4.0](../CHANGELOG.md#v240---2026-12-30) in the changelog).

By default the server certificate is signed by the private CA. On TCP, a valid client certificate plus an HTTP/2 CONNECT-IP request opens the VPN. Browsers and connections without a valid client certificate receive an HTML page, not tunnel access, and a browser shows a certificate warning first. UDP does not serve a website. [A public certificate with a cover site](#public-certificate-and-a-cover-site) is an optional setup for a server on port 443.

Review privileged commands before use.

## Choose a deployment path

- Manual installation below: Linux VPS with systemd, a public address, and /dev/net/tun. The manual guide was tested on Ubuntu 22.04.
- install.sh from [v2.4.0](../../releases/tag/v2.4.0): fresh Ubuntu/Debian installation as root, with MASQUE_HOST and MASQUE_PORT. It checks SHA256SUMS and refuses to overwrite an existing CA, configuration, or service. Review the script before running it; it is not an in-place upgrade command.
- [Windows VPS Setup Helper](../windows/README.md#install-the-server-from-windows-masque-setupexe): Ubuntu 22.04/24.04/26.04 or Debian 12. The v2.4.0 wizard deploys UDP and TCP, an optional second port, and displays a profile QR code.
- [Docker](#docker): Linux-host deployment; the sources are in masque-docker-2.4.0.zip and in the `server/` tree of this repository.

For an existing installation, preserve the CA, certificates, profiles, and configuration. Inspect the actual systemd ExecStart path before replacing its binary; do not generate a new CA merely to upgrade. A v2.0.0 or v2.1.0 server can be replaced with the v2.4.0 binary without issuing new profiles: the old configuration file is accepted, and the new options stay off until they are set. Back up credentials/configuration securely and plan a maintenance window.

## 1. Prerequisites and network access

Run administrative commands as root or with sudo. Install git, build-essential, openssl, and iptables through the distribution package manager. A source build requires Go 1.25.5 or later. Prebuilt binaries do not require a Go compiler.

Allow the configured port separately for UDP and TCP in both the host firewall and cloud security group. This guide uses 4433 as an example; use the actual port from your configuration and profiles.

### UDP socket buffers

From the repository root:

```bash
cp server/sysctl/99-masque-udp.conf /etc/sysctl.d/99-masque-udp.conf
sysctl --system
sysctl net.core.rmem_max net.core.wmem_max
# Reference ceiling for both: 67108864 (64 MiB)
```

These ceilings help QUIC avoid kernel queue drops under load. The supplied systemd unit also applies them at startup. They are not TCP tuning or a guarantee of throughput.

## 2. Obtain the server

Download vpn-server-linux-amd64 or vpn-server-linux-arm64 for the VPS architecture from [v2.4.0](../../releases/tag/v2.4.0), and check the matching SHA256SUMS entry before deployment. The binary contains no certificates or keys.

To build the tagged release instead:

```bash
git clone --branch v2.4.0 --depth 1 https://github.com/Next1971/masque-vpn.git
cd masque-vpn/android/go-src/masque-vpn
go build -trimpath -ldflags "-s -w" -o vpn-server ./cmd/poc-server
```

For a fresh manual installation, put the resulting binary at the path used by the supplied unit:

```bash
mkdir -p /opt/masque
install -m 0755 vpn-server /opt/masque/vpn-server
```

For a downloaded binary, substitute its actual filename. Do not overwrite a running binary as an unplanned upgrade; stop the service and preserve a rollback copy first.

## 3. Generate certificates and configuration

For a fresh installation, from server/scripts/:

```bash
./gen-config.sh --host vpn.example.com --ip 203.0.113.10 --clients 1
```

Replace the example host and IP. The server identity must match its certificate SAN. The generator produces out/ca/, out/server/, and client bundles. Keep ca.key secret and backed up. Issue a separate bundle for every device; see [client configurations](../docs/CLIENTS.md).

```bash
mkdir -p /opt/masque/cert
cp out/server/server.crt out/server/server.key out/server/ca.crt /opt/masque/cert/
cp out/server/config.server.toml /opt/masque/config.server.toml
chmod 600 /opt/masque/cert/server.key
# With ECH, the key pair as well (see below):
cp out/server/echconfig.der out/server/ech.key /opt/masque/cert/
chmod 600 /opt/masque/cert/ech.key
```

Transfer profile.masque privately for Android, Windows, or iOS. To issue additional credentials under the same CA, reuse the original CA rather than regenerating it:

```bash
./gen-config.sh --host vpn.example.com --reuse-ca ./out/ca --clients 1
```

The CA directory must be the original one. Check the generator's output and the client guide before distributing new bundles.

Each installation now gives its CA a name of its own, `<host> CA` by default (`--ca-name NAME`, or `MASQUE_CA_NAME` for install.sh). The server no longer sends that name in its CertificateRequest, on UDP or TCP, so the network does not learn which CA signed the client certificates.

### Encrypted Client Hello (ECH)

ECH splits the ClientHello in two halves, on both transports. The half a middlebox can read holds the public name of the ECH config and ordinary parameters (ALPN, key shares); the encrypted half holds the server name the handshake is really for. The config travels inside the profile as `[tls].ech`, so nothing has to be published in DNS, and a profile without the key connects as before.

The generator makes the key when it has the server binary; install.sh always passes it:

```bash
./gen-config.sh --host vpn.example.com --ip 203.0.113.10 --clients 1 \
  --ech-bin /path/to/vpn-server
```

- `--ech-name NAME` is the public name, the one server name a middlebox can read. The default is `--host` when that is a domain. An IP address cannot be a public name, so with an IP as `--host` ECH stays off unless `--ech-name` names a domain. The name has to be one this server answers for; Cloudflare's own public name is refused.
- `--no-ech` leaves ECH off.
- `out/server/echconfig.der` goes to `/opt/masque/cert/echconfig.der`, and `out/server/ech.key` to `/opt/masque/cert/ech.key` with mode 0600. Keep `out/ca/echconfig.der` beside the CA: `issue-client.sh` copies it into every new profile.
- The server configuration gets `ech_config` and `ech_key`; see the [reference](#6-configuration-reference).

With the default public name, the server's own domain stays readable in the ClientHello and ECH changes only the ClientHello's fingerprint. `--ech-name` can show a different domain of yours instead, and then the server's name is visible only in the encrypted half; this was measured with a public name of `www.example.com` and a server named otherwise. gen-config.sh makes the private-CA certificate for `--host` and `--ip` only, so a certificate that also covers the public name comes from a public CA or your own tooling; put the public name in it if browsers are expected to open that name. A client which falls back to plain TLS shows the real name in clear. See [what the network sees](../docs/CENSORSHIP.md#what-the-network-sees).

When the server rejects a profile's config, because the ECH key was replaced, the client reconnects without ECH and keeps working. Such profiles get ECH back only when they are re-issued.

To add ECH to an installation that already runs a server from this tree:

```bash
rm -rf /tmp/ech   # the command below refuses to replace existing files
/opt/masque/vpn-server -gen-ech -ech-name vpn.example.com -ech-out /tmp/ech
install -m 0644 /tmp/ech/echconfig.der /opt/masque/cert/echconfig.der
install -m 0600 /tmp/ech/ech.key /opt/masque/cert/ech.key
install -m 0644 /tmp/ech/echconfig.der /opt/masque/ca/echconfig.der
rm -rf /tmp/ech
```

Add the two paths under `[tls]` in `/opt/masque/config.server.toml` and restart `masque.service`. Existing profiles keep connecting without ECH; new ones carry it.

### Public certificate and a cover site

A server that answers on TCP and UDP 443 can use a Let's Encrypt certificate and show a real website to every visitor that is not a VPN client. install.sh takes four variables:

```bash
MASQUE_PORT=443 MASQUE_HOST=vpn.example.com \
MASQUE_SERVER_CERT=/path/to/fullchain.pem MASQUE_SERVER_KEY=/path/to/privkey.pem \
MASQUE_CLIENT_ROOT=server/roots/letsencrypt-roots.pem \
MASQUE_COVER_PROXY=http://127.0.0.1:8080 \
bash install.sh
```

- `MASQUE_SERVER_CERT` is the certificate with its chain in one PEM file, and `MASQUE_SERVER_KEY` its key. `MASQUE_HOST` must be a name in that certificate. The configuration points at these files where the ACME client keeps them; the server loads them again when either file changes, checking at most once a minute and keeping the last valid pair when a file is bad.
- `MASQUE_CLIENT_ROOT` is what the clients trust for the server instead of the private CA: the root that signed the public certificate. `server/roots/letsencrypt-roots.pem` holds the four Let's Encrypt roots (ISRG Root X1, X2, YE, YR); server releases carry it as `letsencrypt-roots.pem` beside `install.sh`.
- `MASQUE_COVER_PROXY` is a web server on the host. Every TCP request that does not open a tunnel is forwarded to it, over HTTP/1.1 and HTTP/2, with the visitor's own Host header. Without it the server shows its built-in page. UDP still requires a client certificate before any HTTP.
- Client certificates stay signed by the private CA. Only the server certificate is public.

The three certificate variables go together; install.sh refuses one or two of them. With `gen-config.sh` directly the options are `--server-cert`, `--server-key`, `--client-root`, and `--cover-proxy`.

One way to keep the certificate issued and renewed is Caddy, confined to localhost, with MASQUE owning both 443s. This Caddyfile was run on one Ubuntu server in December 2026; the HTTP-01 challenge was answered through the port-80 block:

```
{
	email you@example.com
	auto_https disable_redirects
	servers { protocols h1 h2 }
}

http://vpn.example.com {
	redir https://vpn.example.com{uri} permanent
}

# Only keeps the certificate issued and renewed. Not reachable from outside.
vpn.example.com:8443 {
	bind 127.0.0.1
	tls {
		issuer acme {
			disable_tlsalpn_challenge
		}
	}
	respond 200
}

# The site, as plain HTTP for MASQUE's cover proxy.
http://:8080 {
	bind 127.0.0.1
	root * /var/www/vpn.example.com
	file_server
}
```

`MASQUE_SERVER_CERT` and `MASQUE_SERVER_KEY` are then that certificate and key in Caddy's storage, `/var/lib/caddy/caddy/certificates/` on the tested server (`find /var/lib -path '*caddy/certificates*' -name '*.crt'` finds them elsewhere). Stop or rebind whatever listened on 443 before installing; back up its configuration first.

## 4. Install the service

From the repository root, inspect the unit first. Check ExecStart, configuration paths, tunnel settings, and the WAN interface used by its NAT rules. Find the WAN interface with ip route get 1.1.1.1.

```bash
cp server/systemd/masque.service /etc/systemd/system/masque.service
systemctl daemon-reload
systemctl enable --now masque.service
systemctl status masque.service --no-pager
```

The supplied unit configures forwarding, UDP buffer ceilings, and NAT. Graceful shutdown is supported on SIGTERM/SIGINT.

## Port range (port hopping)

`install.sh` can redirect a whole range of ports to the server's port, so that a client is not tied to one port:

```bash
MASQUE_HOST=vpn.example.com MASQUE_PORT=443 MASQUE_HOP_PORTS=20000-29999 bash install.sh
```

- The range is `FIRST-LAST`. It must not hold port 22 (redirecting it would lock SSH out) or the server's own port.
- UDP and TCP are redirected with iptables and ip6tables rules that the service adds again before every start; ufw, when present, allows the range.
- `gen-config.sh` writes the range into every profile as `[server] hop_ports`. `gen-config.sh --hop-ports FIRST-LAST` sets it when issuing profiles later.
- A client with the range draws one port of it for every connection. When the range does not answer, it falls back to the profile ports.
- An existing installation does not get the range from a binary update. The redirect rules above are what `install.sh` adds to the service unit; add them by hand, the same way, if you want the range on a server that was installed without it.


## Docker

Use a Linux host with Docker Engine. Host networking, NET_ADMIN, and /dev/net/tun are required. Docker Desktop is not the reference deployment.

The release provides masque-docker-2.4.0.zip with the Docker sources, not a prebuilt image tarball. The documented image tag is masque-vpn-server:2.4.0. Build against the matching release tree.

After generating configuration, from the repository root, adjust the source paths below if your out/ directory is under server/scripts/:

```bash
mkdir -p server/data/cert
cp server/scripts/out/server/config.server.toml server/data/
cp server/scripts/out/server/server.crt server/scripts/out/server/server.key server/scripts/out/server/ca.crt server/data/cert/
chmod 600 server/data/cert/server.key
# With ECH, the key pair as well:
# cp server/scripts/out/server/echconfig.der server/scripts/out/server/ech.key server/data/cert/
# chmod 600 server/data/cert/ech.key
docker compose -f server/docker-compose.yml up -d --build
docker logs -f masque
```

The entrypoint configures forwarding, UDP buffers, and NAT on the default WAN interface; MASQUE_WAN_IF overrides the interface. Mount configuration and certificates separately; do not bake credentials into the image.

## 5. Verify both transports

For the example port 4433:

```bash
ss -ulnp | grep ':4433'
ss -tlnp | grep ':4433'
journalctl -u masque -f
```

Check the actual configured port, not just the example. Listening locally does not prove the cloud firewall allows traffic. Test an authenticated client over UDP and TCP separately, then verify the exit address, DNS, and application traffic. The TCP page alone is not a VPN test.

## 6. Configuration reference

```toml
[server]
bind = "0.0.0.0:4433" # UDP and TCP port for this example
server_name = "vpn.example.com"

[tls]
cert = "/opt/masque/cert/server.crt"
key = "/opt/masque/cert/server.key"
client_ca = "/opt/masque/cert/ca.crt"
# blocked_cns = ["masque-client-7"]
# Optional, both together: the server's ECH key. Clients get the config
# through [tls].ech in their profiles.
# ech_config = "/opt/masque/cert/echconfig.der"
# ech_key = "/opt/masque/cert/ech.key"
# Optional: a web server on the host that answers every TCP request
# which is not a VPN session.
# cover_proxy = "http://127.0.0.1:8080"

[tun]
name = "masque0"
mtu = 1369

[network]
tun_addr = "10.8.0.1/24"
pool_cidr = "10.8.0.0/24"
route = "0.0.0.0/0"
# Optional IPv6 inside the tunnel:
# tun_addr_v6 = "fd00:8::1/64"
# pool_cidr_v6 = "fd00:8::/64"
# route_v6 = "::/0"
```

Server TUN MTU is separate from the v2.4.0 Android/TV/Windows client default of 1340. Preserve the values appropriate for the deployed configuration.

IPv6 transport to the VPS and IPv6 inside the tunnel are separate. QUIC over IPv6 is supported in the newer client line; the old IPv4-only warning is not a blanket restriction on current clients. IPv6 inside the tunnel requires WAN IPv6, IPv6 forwarding, matching client routes, and appropriate NAT66/firewall rules. Account for older clients before publishing AAAA records.

With ufw active, allow the tunnel interface itself, or the default deny policy drops what a client sends to the server's own tunnel address (a ping to `fd00:8::1` gets no answer; forwarded traffic is unaffected). `install.sh` adds this rule:

```bash
ufw allow in on masque0
```

### UDP 443 blocked on the client path

First test TCP only with a compatible server. Another option is an alternate external port mapped to the same listener. For example, with the process bound to 443, allow 2053 in both firewalls and redirect both transports if both are needed:

```bash
ufw allow 2053/udp
ufw allow 2053/tcp
iptables -t nat -C PREROUTING -p udp --dport 2053 -j REDIRECT --to-ports 443 2>/dev/null \
  || iptables -t nat -A PREROUTING -p udp --dport 2053 -j REDIRECT --to-ports 443
iptables -t nat -C PREROUTING -p tcp --dport 2053 -j REDIRECT --to-ports 443 2>/dev/null \
  || iptables -t nat -A PREROUTING -p tcp --dport 2053 -j REDIRECT --to-ports 443
```

These iptables commands describe IPv4 redirection. Configure and test IPv6 separately if required. Persist firewall rules using the mechanism appropriate for your VPS. Do not flush unrelated firewall rules.

Use the reachable external port in the profile, or generate optional alt_port with gen-config.sh --alt-port 2053. Keep server_name matching the certificate; a port change does not change TLS identity.

### Revoking a client CN

The server denylist is not a PKI CRL. Add the exact CN and restart during a maintenance window:

```bash
printf '%s\n' 'masque-client-7' >> /opt/masque/blocked_cns
chmod 0644 /opt/masque/blocked_cns
systemctl restart masque.service
```

The process reads the file at startup. Restart interrupts existing sessions. Certificate files are not deleted.

## Troubleshooting

| Symptom | Check |
|---|---|
| No connection | Configured port, UDP/TCP listener, host and cloud firewall, selected client transport |
| TCP page but no VPN | Client certificate, CA, CONNECT-IP request, blocked CN; page access is not tunnel authorization |
| Certificate failure | Server identity/SAN, CA, client credentials, validity dates and clock |
| Connects, but without ECH | `ech_config` and `ech_key` in the configuration and both files present; the client log then says the server rejected the ECH config, or the profile has no `ech` line (issued before ECH was added) |
| Cover site missing | `cover_proxy` in the configuration, the web server behind it, the journal line about proxied requests |
| Public certificate not renewed | The files at `cert` and `key` still exist and match the name; the server keeps the last valid pair for one bad file |
| Connected but no internet | Forwarding, WAN interface, NAT, routes, DNS |
| QUIC loss or poor throughput | UDP buffer ceilings, MTU, path conditions; compare TCP separately |
| Service fails | systemctl status masque.service and journalctl -u masque |

Keep insecure = false. Remove credentials and identifying information from shared logs. See [security policy](../SECURITY.md) and [roadmap](../docs/ROADMAP.md).
