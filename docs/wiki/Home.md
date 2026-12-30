# MASQUE VPN Wiki

MASQUE VPN is a self-hosted VPN using MASQUE CONNECT-IP with client-certificate authentication. Run the server on your own VPS and issue a separate profile for each device.

Current GitHub Latest: [v2.4.0](https://github.com/Next1971/masque-vpn/releases/tag/v2.4.0): the server, Docker sources, Android phone, Android TV, Windows, and the `masque-setup.exe` helper. iOS is [2.4.0 on TestFlight](https://testflight.apple.com/join/x52N41V1). No IPA is attached to GitHub Releases.

## What changed in v2.4.0

- **The TCP transport looks like a browser:** a ClientHello with the shape of a desktop Chrome, sent in two TCP segments.
- **The server's name is resolved over DNS-over-HTTPS**, so the network's own resolver does not see it.
- **Keepalives do not keep a rhythm:** the ping interval and the silence limits are drawn at random per connection.
- **Port range (optional):** the server can redirect a whole range to its port, and every connection picks its own port from it.
- Server and Docker sources are in this release again; the Windows client runs the same Go core as the other clients.

## What changed in v2.3.0

- **Encrypted Client Hello (ECH)** on both transports, with the config carried in profiles rather than DNS.
- **QUIC version 2 first**, and no probe before the handshake.
- **A CA name per installation**, and no CA name in the handshake.
- **An optional public server certificate with a cover site.**
- **Windows and iOS reconnect by themselves** after a dropped connection.

## Start here

1. Read the [repository README](https://github.com/Next1971/masque-vpn#readme) and [v2.4.0 release notes](https://github.com/Next1971/masque-vpn/releases/tag/v2.4.0).
2. Choose an installation path in the [server guide](https://github.com/Next1971/masque-vpn/blob/main/server/README.md): manual SSH, Docker Compose, or the Windows VPS Setup Helper.
3. [Issue a separate configuration bundle for each device](https://github.com/Next1971/masque-vpn/blob/main/docs/CLIENTS.md). Keep profiles and private keys private.
4. Follow the relevant client guide: [Android / Android TV](https://github.com/Next1971/masque-vpn/blob/main/android/README.md), [Windows](https://github.com/Next1971/masque-vpn/blob/main/windows/README.md), or [iOS](https://github.com/Next1971/masque-vpn/blob/main/ios/README.md).

## Compatibility and upgrades

Profiles and certificates do not change. The v2.4.0 clients use the v2.4.0 server, and connect to servers from v2.0.0 on over UDP and TCP. Older UDP clients, including v1.7.1, still work with that server over UDP. iOS 2.4.0 on TestFlight uses the same server over UDP or TCP.

install.sh is a fresh-install path and refuses to overwrite an existing CA, configuration, or service. Read the server documentation before upgrading; do not regenerate the CA just to update the server binary.

## Documentation source of truth

Exact commands, supported options, and configuration formats are maintained beside the code. Use documentation for the release you deploy when it differs from main.

- [Server installation](https://github.com/Next1971/masque-vpn/blob/main/server/README.md)
- [Client profiles](https://github.com/Next1971/masque-vpn/blob/main/docs/CLIENTS.md)
- [Censorship resistance and limitations](https://github.com/Next1971/masque-vpn/blob/main/docs/CENSORSHIP.md)
- [Roadmap](https://github.com/Next1971/masque-vpn/blob/main/docs/ROADMAP.md)
- [Benchmarks](https://github.com/Next1971/masque-vpn/tree/main/docs/benchmarks)
- [Security policy](https://github.com/Next1971/masque-vpn/blob/main/SECURITY.md)
- [Contributing](https://github.com/Next1971/masque-vpn/blob/main/CONTRIBUTING.md)
- [Changelog](https://github.com/Next1971/masque-vpn/blob/main/CHANGELOG.md)

## Wiki navigation

- [[Getting Started]] — prerequisites and links to current installation instructions.
- [[Architecture]] — transport and authentication concepts.
- [[Troubleshooting]] — reachability, certificates, logs, and client checks.
- [[MTU Testing]] — network-path testing and MTU observations.
- [[Security Model]] — trust boundaries, credentials, and operator responsibilities.
- [[FAQ]] — project scope and common questions.

## Before opening an issue

1. Check the latest release notes and the matching server/client guides.
2. Record client and server versions, platform, chosen transport, and MTU.
3. Note whether the issue occurs on UDP, TCP, or both. A visible TCP webpage does not prove VPN authentication or tunnel routing works.
4. Include reproducible steps and relevant logs with secrets removed. Never attach private keys or an unredacted real profile.
5. Use [Issues](https://github.com/Next1971/masque-vpn/issues) for bugs and [Discussions](https://github.com/Next1971/masque-vpn/discussions) for questions and deployment notes. Report security vulnerabilities through the security policy.

## Project status

Traffic exits at your VPS, and the VPS owner remains responsible for credentials, updates, and deployment security.
