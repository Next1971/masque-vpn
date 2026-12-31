# MASQUE VPN

[![Donate Bitcoin](https://img.shields.io/badge/Donate-Bitcoin-F7931A?logo=bitcoin&logoColor=white)](DONATE.md#bitcoin-btc)
[![Donate Monero](https://img.shields.io/badge/Donate-Monero-FF6600?logo=monero&logoColor=white)](DONATE.md#monero-xmr)

Self-hosted MASQUE CONNECT-IP VPN: your VPS, your certificate authority, one profile per device. HTTP/3 over QUIC (UDP) is the normal transport; HTTP/2 over TCP is available on the same port number. VPN access requires a valid client certificate.

Clients: Android, Android TV, Windows, and iOS 2.4.1 via TestFlight. No IPA is attached to GitHub Releases.

Open source: the server runs on a VPS you control. Security reports go through the [security policy](SECURITY.md).

## Quick start

1. **Server:** run `install.sh` on a Linux VPS (or follow the manual guide) → [server/README.md](server/README.md)
2. **Profile:** `gen-config.sh` creates one `profile.masque` per device → [client configurations](docs/CLIENTS.md)
3. **Client:** install the app for your platform and import the profile → [Android](android/README.md) / [Android TV](android/README.md) / [Windows](windows/README.md) / [iOS](ios/README.md)

<p>
  <img src="docs/screenshots/masque1.jpg" alt="MASQUE VPN Windows client: disconnected" width="32%">
  <img src="docs/screenshots/masque2.jpg" alt="MASQUE VPN Windows client: connected" width="32%">
  <img src="docs/screenshots/masque3.jpg" alt="MASQUE VPN Windows client: settings" width="32%">
</p>

The Windows client is a GUI application: disconnected, connected, and settings.

## Platform guides

Generate a separate profile.masque bundle for each device; see [issuing client configurations](docs/CLIENTS.md). Transfer profiles privately.

| Platform | Start here |
|---|---|
| Android | Install the v2.4.1 phone APK, import the profile, grant VPN permission, connect. [Android guide](android/README.md) |
| Android TV | Install the v2.4.1 TV APK. Clipboard/paste-text import is available. [Android guide](android/README.md) |
| Windows | Install the v2.4.1 MSI (one UAC prompt). It replaces the previous service automatically. Open MASQUE VPN, import the profile, connect. Daily use does not require administrator privileges; closing the window leaves the tunnel running. The MSI is not Authenticode-signed. [Windows guide](windows/README.md) |
| iOS | Install iOS 2.4.1 through [TestFlight](https://testflight.apple.com/join/x52N41V1), then import a device-specific profile. [iOS guide](ios/README.md) |

<details>
<summary>Server: manual installation in short</summary>

Download `vpn-server-linux-amd64` or `vpn-server-linux-arm64` from [v2.4.1](../../releases/tag/v2.4.1) and check it against `SHA256SUMS`. Then, from `server/scripts/`:

```bash
./gen-config.sh --host vpn.example.com --ip 203.0.113.10 --clients 1
```

Replace the example host and IP. Keep `ca.key` secret and backed up. Copy the generated files to `/opt/masque/`, install `server/systemd/masque.service`, and start it with `systemctl enable --now masque.service`. Allow the configured port for both UDP and TCP in the host firewall and the cloud security group. Review every privileged command first; the full steps are in the [server guide](server/README.md).

</details>

<details>
<summary>Server: Docker in short</summary>

Use a Linux host with Docker Engine; host networking, NET_ADMIN, and /dev/net/tun are required. After generating the configuration with `gen-config.sh`, copy `config.server.toml`, `server.crt`, `server.key`, and `ca.crt` to `server/data/` as described in the [Docker guide](server/README.md#docker), then:

```bash
docker compose -f server/docker-compose.yml up -d --build
docker logs -f masque
```

</details>

## Current release: v2.4.1

[Download v2.4.1](../../releases/tag/v2.4.1) · [Latest release](../../releases/latest) · [Changelog](CHANGELOG.md)

**In Latest:** the server and all clients, **v2.4.1**: Linux server binaries, `install.sh`, `gen-config.sh`, Docker sources, Android phone, Android TV, Windows, and the `masque-setup.exe` helper. iOS: **2.4.1 on [TestFlight](https://testflight.apple.com/join/x52N41V1)**. No IPA in this drop.

### What changed in v2.4.0

- **The TCP transport looks like a browser.** The TLS handshake carries a ClientHello with the shape of a desktop Chrome, sent in two TCP segments, and the HTTP/2 session sends the request headers a browser sends.
- **The server's name is resolved over DNS-over-HTTPS.** The network's own resolver does not see the name, and a plain DNS answer cannot be rewritten on the way. The system resolver is the fallback; a profile can ask for it alone with `lookup = "system"`.
- **Keepalives do not keep a rhythm.** The ping interval and the silence limits are drawn at random for every connection.
- **Port hopping (optional).** `install.sh` can redirect a whole port range to the server's port (`MASQUE_HOP_PORTS=20000-29999`), and every connection then picks its own port from it; the profile ports follow when the range does not answer.
- The hardening of v2.3.0 stays: ECH, QUIC version 2 first, no UDP probe, an optional public certificate with a cover site, and self-reconnect after a dropped connection.

### Server

- HTTP/3 CONNECT-IP over UDP and HTTP/2 CONNECT-IP over TCP on the same port number.
- VPN access requires a valid client certificate. Without one, a TCP connection receives a website: the built-in page, or the operator's cover site when one is configured.
- The server certificate is signed by the private CA by default. A browser shows a certificate warning before the page; this is not a publicly trusted HTTPS website. UDP does not serve a website.

Android, Android TV, and Windows offer Automatic / UDP only / TCP only, configurable MTU (default 1340), kill switch (off by default), daily/monthly traffic statistics, and multiple profiles. QUIC ping is the smoothed QUIC RTT; do not interpret TCP ping as QUIC RTT.

### Compatibility and upgrades

Existing profiles and certificates remain unchanged. Install the v2.4.1 APK or MSI over the previous client. An existing server takes the v2.4.1 binary in place of v2.0.0, v2.1.0, or v2.3.0; do not run `install.sh` on it. The new options stay off until configured: a profile issued earlier works as it did, and the DNS-over-HTTPS lookup is the only change it will notice. Older clients connect to the v2.4.1 server as before.



## Choose your installation path

| Path | Status and requirements | Guide |
|---|---|---|
| Manual SSH installation | Recommended; Linux VPS you control; review commands before running them | [Server guide](server/README.md) |
| Docker Compose | Linux host; host networking, NET_ADMIN, /dev/net/tun; sources in masque-docker-2.4.1.zip, image tag masque-vpn-server:2.4.1 | [Docker guide](server/README.md#docker) |
| Windows VPS Setup Helper | masque-setup.exe with the Linux server binary beside it; deploys UDP and TCP and an optional second port | [Setup Helper guide](windows/README.md#install-the-server-from-windows-masque-setupexe) |

v2.4.1 attaches the server binaries, `install.sh`, `gen-config.sh`, the Docker sources, the phone APK, TV APK, Windows MSI, and `masque-setup.exe`.

install.sh is for a new server installation: it verifies SHA256SUMS and refuses to replace an existing CA, configuration, or service. Do not treat it as an in-place upgrade command. Follow the [server guide](server/README.md) for deployment details.

## Code signing policy

Free code signing provided by [SignPath.io](https://signpath.io), certificate by [SignPath Foundation](https://signpath.org). See the [code signing policy](CODE_SIGNING.md). Signing is not active yet: the application to SignPath Foundation is pending.

## Security and limitations

- A private CA signs the server and client certificates unless the server is configured with a public one. Clients trust that CA; VPN sessions require client authentication. The website served on TCP does not grant access to the tunnel.
- Never publish private keys, real client profiles, Android keystores, or signing credentials. Distribute bundles out-of-band.
- Back up ca.key securely. Losing it prevents issuing new client certificates under the existing CA.
- Keep insecure = false. Do not disable server verification just to suppress a browser warning.
- Traffic exits at your VPS. This is not anonymous access or a public VPN service.
- Read the [security policy](SECURITY.md). CI builds and tests are not a third-party penetration test.

## Repository layout

| Directory | Contents |
|---|---|
| server/ | Server deployment, systemd, Docker, configuration generator |
| android/ | Android and Android TV clients; shared Go source |
| windows/ | Windows service, GUI, MSI |
| ios/ | Swift client and Packet Tunnel |

The Go server and shared client core live in android/go-src/masque-vpn/ (module github.com/Next1971/masque-vpn).

## Documentation and community

- [Server installation](server/README.md)
- [Client configuration bundles](docs/CLIENTS.md)
- [Wiki](https://github.com/Next1971/masque-vpn/wiki)
- [Roadmap](docs/ROADMAP.md)
- [Censorship resistance and limitations](docs/CENSORSHIP.md)
- [Security policy](SECURITY.md)
- [Contributing](CONTRIBUTING.md)
- [Report a bug](../../issues/new/choose)
- [Discussions](../../discussions)
- [Support the project](DONATE.md)

Versioned documentation beside the code is the source of truth for exact commands and configuration formats.

## Support the project

MASQUE VPN is developed independently. If it is useful to you, you can support its development with [Bitcoin or Monero](DONATE.md).
