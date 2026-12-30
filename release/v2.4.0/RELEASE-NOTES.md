# v2.4.0 — 30 December 2026

GitHub **Latest**. Server and clients together: Linux server binaries, `install.sh`, `gen-config.sh`, Docker sources, Android phone APK, Android TV APK, Windows MSI, and the `masque-setup.exe` helper. Replaces [v2.3.0](https://github.com/Next1971/masque-vpn/releases/tag/v2.3.0). Existing profiles and certificates do not change.

**iOS 2.4.0 is on [TestFlight](https://testflight.apple.com/join/x52N41V1).** No IPA in this drop.

## What the tunnel looks like on the wire

- **A browser-shaped handshake on the TCP transport.** The TLS handshake carries a ClientHello with the shape of a desktop Chrome: its cipher, group, and signature lists, GREASE values, and an extension order shuffled for every connection. The first record leaves in two TCP segments. The HTTP/2 session sends the request headers a browser sends.
- **The server's name is resolved over DNS-over-HTTPS.** A hostname in the profile is looked up through two public resolvers by address. The network's own resolver does not see the name, and a plain DNS answer cannot be rewritten on the way. The system resolver is the fallback; `[server] lookup = "system"` keeps it alone.
- **Keepalives do not keep a rhythm.** The ping interval and the silence limits are drawn at random for every connection.
- **Port hopping (optional).** `install.sh` takes `MASQUE_HOP_PORTS=20000-29999`: the range is redirected to the server's port for UDP and TCP, and every connection picks its own port from it. The profile ports remain the fallback. Off until configured.

The hardening of v2.3.0 stays: ECH on both transports, QUIC version 2 first, no UDP probe, an optional public certificate with a cover site, and self-reconnect after a dropped connection.

## Server

- **Fresh installation:** `install.sh` as before, with the optional `MASQUE_HOP_PORTS`.
- **Existing installation:** replace the binary with v2.4.0. The configuration file is accepted and no profiles need to be reissued. Do not run `install.sh` on an existing server. The port range is not added by a binary update; the [server guide](https://github.com/Next1971/masque-vpn/blob/v2.4.0/server/README.md#port-range-port-hopping) lists the redirect rules.
- **Docker:** sources in `masque-docker-2.4.0.zip`, image tag `masque-vpn-server:2.4.0`. Host networking, NET_ADMIN, and /dev/net/tun are required. No image tarball is attached.
- Old clients connect to the new server as before.

## Clients

- **Android:** `2.4.0` / `2.4.0-tv` (`versionCode` 32). Install the APK over the previous client.
- **Windows:** product **2.4.0**; the MSI replaces the previous service automatically. The MSI is not Authenticode-signed.
- **iOS:** 2.4.0 through TestFlight.
- The Windows client now runs the same Go core as Android and iOS.

## Fixed

- Two defects in the HTTP/2 client of the TCP session: data that had arrived before the end of the stream was dropped when the end was seen first, and the headers of two parallel streams could go out in another order than their numbers.
- The fallback connection made without ECH carries no ECH extension at all, so a network that drops ECH does not drop the fallback.

Details are in the [changelog](https://github.com/Next1971/masque-vpn/blob/v2.4.0/CHANGELOG.md).
