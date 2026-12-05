# v2.3.0 — 5 December 2026

GitHub **Latest**. Server and clients together: Linux server binaries, `install.sh`, `gen-config.sh`, Android phone APK, Android TV APK, Windows MSI, and the `masque-setup.exe` helper. Replaces clients [v2.2.0](https://github.com/Next1971/masque-vpn/releases/tag/v2.2.0) and server [v2.1.0](https://github.com/Next1971/masque-vpn/releases/tag/v2.1.0).

**iOS 2.3.0 (Apple build 47) is on [TestFlight](https://testflight.apple.com/join/x52N41V1).** iOS 2.2.0 was never uploaded; 2.3.0 carries the multiple-profile menu as well. No IPA in this drop.

## Transport hardening

- **Encrypted Client Hello (ECH)** on both transports. The server holds an ECH key and every profile carries its config (`[tls]` `ech`); nothing is published in DNS. The public name, the one name a network sees, is the server's own domain unless `--ech-name` names another; Cloudflare's is refused. When the server rejects the config, the client reconnects without ECH.
- **QUIC version 2 first.** The client offers version 2 and starts version 1 one second later.
- **No UDP probe.** The signature datagrams (version `0a0a0a0a`) from a fresh socket are gone. Automatic starts QUIC at once and adds TCP after 1.2 s.
- **A CA name per installation**, and the server no longer names the CA when it asks for a client certificate.
- **Optional public server certificate and cover site.** `install.sh` can point the server at a Let's Encrypt certificate (`server/roots/letsencrypt-roots.pem` is bundled) and at a web server on the host that answers every request that is not a VPN session.

What ECH does and does not hide is described in [What the network sees](https://github.com/Next1971/masque-vpn/blob/v2.3.0/docs/CENSORSHIP.md#what-the-network-sees). No guarantee of bypassing any particular firewall.

## Reconnect fixes

- **Windows** reconnects after 45 seconds without a packet from the server. Before, a Wi-Fi drop that left the socket open was followed by the three-minute QUIC idle timeout, and only a manual Disconnect and Connect brought the tunnel back.
- **iOS** reconnects after 25 seconds without a packet from the server, for the same kind of drop.
- `install.sh` allows traffic arriving on the tunnel interface when ufw is present, so a ping to the server's tunnel address is answered.

## Upgrading

- **Clients:** install the v2.3.0 APK or MSI over the previous client. Profiles and certificates do not change. The v2.3.0 clients connect to the v2.3.0 server and to v2.0.0 and v2.1.0 servers.
- **Server, existing installation:** replace the binary with v2.3.0; the old configuration file is accepted and no profiles need to be reissued. Do not run `install.sh` on an existing server: it refuses to overwrite the CA, configuration, and service and is for fresh installations. ECH, the cover site, and the public certificate stay off until they are configured; see the [server guide](https://github.com/Next1971/masque-vpn/blob/v2.3.0/server/README.md).
- **Server, fresh installation:** `install.sh` creates the ECH key by default when the host is a domain.
- Older clients connect to the v2.3.0 server as before. They ignore the `ech` key in a new profile. Console clients built before this change reject that key: rebuild them or remove the `ech` line.
- Android `2.3.0` / `2.3.0-tv` (`versionCode` 31). Windows product **2.3.0**; the MSI is not Authenticode-signed.

## Files

- `vpn-server-linux-amd64`, `vpn-server-linux-arm64` — Linux server
- `install.sh`, `gen-config.sh`, `letsencrypt-roots.pem` — fresh installation
- `masque-phone-2.3.0.apk` — Android phone
- `masque-tv-2.3.0.apk` — Android TV
- `masque-2.3.0.msi` — Windows VPN client
- `masque-setup.exe` — Windows VPS installer (deploys the v2.3.0 server)
- `SHA256SUMS`
