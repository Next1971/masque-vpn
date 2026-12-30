# Roadmap

> Status snapshot: 2026-12-30. This document covers current release status, project decisions, and future work. See [CHANGELOG.md](../CHANGELOG.md) and [GitHub Releases](../../../releases) for detailed release history. Release notes take precedence over older platform-guide introductions.

## Current releases

| Release | Status | Scope |
|---|---|---|
| [v2.4.0](../../../releases/tag/v2.4.0) | GitHub Latest, server and clients | Browser-shaped TLS handshake on TCP, DNS-over-HTTPS for the server's name, jittered keepalives, an optional server port range. Linux server, install.sh, gen-config.sh, Docker sources, Android phone/TV APKs, Windows MSI, masque-setup.exe. |
| iOS 2.4.0 | Current TestFlight client | Public [join link](https://testflight.apple.com/join/x52N41V1). In step with the other clients, and the lookup of the server's name over DNS-over-HTTPS through Network Extension connections. No GitHub IPA. |
| [v2.3.0](../../../releases/tag/v2.3.0) | Previous server and clients | Replaced by v2.4.0. ECH on both transports, QUIC version 2 first, no UDP probe, a CA name per installation, optional public certificate with a cover site. Reconnect fixes for Windows and iOS. Linux server, install.sh, gen-config.sh, Android phone/TV APKs, Windows MSI, masque-setup.exe. |
| iOS 2.3.0 | Previous TestFlight client | Public [join link](https://testflight.apple.com/join/x52N41V1). Apple build 47, uploaded 5 December 2026. UDP and TCP, multiple profiles, the 25-second silence watch. No GitHub IPA. |
| [v2.2.0](../../../releases/tag/v2.2.0) | Superseded client drop | Install v2.4.0 instead. Multi-profile clients; dependency updates. No server binary. iOS 2.2.0 was never uploaded. |
| [v2.1.3](../../../releases/tag/v2.1.3) | Superseded client drop | Install v2.4.0 instead. Phone whitelist freeze, TV keep-alive, Windows sleep reconnect and MSI service upgrade. No server binary. |
| [v2.1.0](../../../releases/tag/v2.1.0) | Earlier server | Replaced by v2.3.0 and v2.4.0. Linux server, install.sh, gen-config.sh, checksums, and the Docker sources of that release. |
| [v2.0.0](../../../releases/tag/v2.0.0) | Earlier pre-release | First TCP CONNECT-IP experiment; fixed client MTU 1340 and automatic fallback after an unanswered UDP probe. TCP required a client certificate at the handshake and did not serve a website. Not Latest. |
| [v1.7.1](../../../releases/tag/v1.7.1) | Previous Latest | Android phone/TV and Windows clients; UDP-only. No server binary in that release. |
| [v1.7](../../../releases/tag/v1.7) | Older iOS TestFlight release | Apple build 20, UDP-only. Its 4 December 2026 expiry refers to that older build, not to the current TestFlight build. |
| [v1.5.6](../../../releases/tag/v1.5.6) | Earlier release | IPv6 QUIC transport, dual-stack server bind, Windows Disconnect fix, and server installation packaging. |


## v2.1.0: delivered

### Transport, authentication, and client controls

- HTTP/3 CONNECT-IP over QUIC/UDP remains the normal tunnel transport.
- The server also listens for HTTP/2 CONNECT-IP over TCP on the same port number.
- On UDP, a valid client certificate from the private CA is required.
- On TCP, the TLS handshake requests but does not require a client certificate. A valid client certificate and an HTTP/2 CONNECT-IP request are required to open the VPN. Browsers, missing certificates, and invalid certificates receive an HTML page rather than tunnel access.
- The server certificate is still signed by the private CA. A browser shows a certificate warning before the page. UDP does not serve a website.
- Android phone, Android TV, and Windows expose Automatic / UDP only / TCP only transport selection and a configurable MTU with default 1340.
- These clients also expose a kill switch (off by default), day/month traffic statistics, and ping on TCP sessions. QUIC ping remains the smoothed QUIC RTT; TCP ping must not be described as QUIC RTT.
- The v2.1.0-era iOS TestFlight build (iOS 2.0) was UDP only at that time. Current TestFlight builds carry UDP and TCP; see the current releases table.

### Compatibility and deployment

- Existing profiles and certificates do not change. An existing v2.0.0 server can be replaced with the v2.1.0 binary without issuing new client bundles.
- Older UDP clients, including v1.7.1, still connect to a v2.1.0 server over UDP.
- v2.0.0 and v2.1.0 clients can connect to the v2.1.0 server over UDP and TCP. v2.1.0 clients can still use older servers over UDP; TCP requires a v2.0.0 or v2.1.0 server.
- Linux amd64/arm64 server binaries, install.sh, gen-config.sh, SHA256SUMS, and Docker sources are included.
- install.sh verifies SHA256SUMS and refuses to overwrite an existing CA, configuration, or service. It is a fresh-install path, not an in-place upgrade command.
- masque-setup.exe is included in v2.1.0. With the Linux binary beside it, the Windows wizard deploys UDP and TCP, supports an optional second port, and displays a profile QR code.
- Docker sources are in masque-docker-2.1.0.zip; image tag masque-vpn-server:2.1.0. Host networking, NET_ADMIN, and /dev/net/tun are required. No image tarball is attached.

See the [v2.1.0 release notes](../../../releases/tag/v2.1.0) for files and deployment details.

## MTU observations and earlier experiment

The v2.0.0 experiment forced client MTU 1340 and did not expose manual transport or MTU controls. Those restrictions are historical, not the v2.1.0 interface.

A phone-path sweep on 2026-10-11 found UDP usable at MTU 1280 and 1340, slow at 1359, and unusable at 1365 and 1369. TCP remained usable at every tested MTU and was fastest at 1280. These are observations from that tested path, not universal protocol rankings or a promise that TCP is always faster. See [benchmarks](benchmarks/) for supporting measurements.

## v2.2.0: delivered — 28 November 2026

Both committed items shipped in [v2.2.0](../../../releases/tag/v2.2.0).

- [x] Multi-profile clients on every platform: store several imported profiles per device and choose which one Connect uses.
  - Profiles are stored in per-profile directories (certificates plus a metadata file), and one active-profile pointer selects what Connect uses. Importing a profile that matches an existing server and certificate updates that entry instead of creating a duplicate.
  - Existing single-profile installs migrate automatically on first launch of the updated client. The shared Go core is unchanged: it keeps receiving certificate paths.
  - Android phone: a profile picker ahead of Connect. Android TV: a picker row in the existing D-pad layout; Connect stays the first control. Windows: a profile dropdown in the GUI plus service IPC commands to list, switch, and delete profiles. iOS: the picker lives in the host app; the Packet Tunnel extension reads the active profile from the shared app group.
  - Switching to another profile while connected disconnects first, after a confirmation dialog. Transport, MTU, and kill switch remain global per-device settings in this release, and traffic statistics remain cumulative. This is client-side storage of already issued profiles; it does not change server-side issuance numbering (masque-client-N) or the bootstrap profile flow.
- [x] masque-setup.exe fixes, already implemented on the working branch: the embedded install script downloads the [v2.1.0](../../../releases/tag/v2.1.0) server by default (it previously fell back to v2.0.0 when no Linux binary sat beside the EXE), and the wizard window and profile QR dialog fit smaller 14-inch displays. These changes ship in the v2.2 assets; the v2.1.0 release asset was replaced in November 2026.

## Transport hardening: delivered in v2.3.0 — 5 December 2026

Started on 3 December 2026 with a review of what other proxies do; shipped two days later. Verified on one Ubuntu server and three devices behind one home network, with packet captures on the server.

- [x] ECH on both transports, with the config carried in profiles rather than DNS. The public name defaults to the server's domain, can be another domain of the same operator, and is never Cloudflare's. A profile without the key connects as before, and a client whose config the server rejects reconnects without ECH.
- [x] QUIC version 2 first, version 1 one second later.
- [x] No probe before the handshake: the signature datagrams from a fresh socket are gone, and Automatic starts QUIC at once and adds TCP after 1.2 s.
- [x] A CA name per installation, and no CA name in the CertificateRequest on either transport.
- [x] An optional public server certificate with a cover site: Let's Encrypt roots in `server/roots/`, certificate reload, and `tls.cover_proxy`.
- [x] Reconnect after a silent drop: the Windows port gained the QUIC silence watch that Android has had since v2.1.2, and iOS now reconnects after 25 seconds without a packet from the server.

Not done from the review of 3 December 2026 at that time: keepalive jitter, a TCP ClientHello that does not look like Go's, capsule padding, port hopping, and encrypted DNS for the server name. All but capsule padding shipped in v2.4.0 (next section). ECH hides the inner ClientHello only; the outer one still shows the public name, ALPN, and key shares. Running the server on 443 is a deployment choice, described in the [server guide](../server/README.md).

Not verified in v2.3.0: the Windows reconnect after a real drop was tested by code review and unit test only, because the build with it was made after the last drop of the test day.

## Transport masking: delivered in v2.4.0 — 30 December 2026

The remaining items of the review of 3 December 2026. Tested by the project owner on Windows and Android against one server, and by end-to-end tests in the core; the iOS build is compiled by CI and distributed through TestFlight.

- [x] A TCP handshake with the shape of a desktop Chrome: uTLS with the cipher, group, and signature lists and the shuffled extension order of Chrome 159, the first record in two TCP segments, and an HTTP/2 client of this project for the session. One extension of unidentified type that Chrome sends is left out.
- [x] The server's name resolved over DNS-over-HTTPS through two public resolvers, with the system resolver as the fallback. On iOS the lookup goes through Network Extension TCP connections, because a socket opened by the extension is captured by its own tunnel.
- [x] Keepalive jitter: the TCP ping interval from 12 to 28 seconds, the QUIC idle timeout from 25 to 50 seconds, drawn per connection.
- [x] Port hopping: a redirected range on the server, and one drawn port per connection in the clients, with the profile ports as the fallback.
- [x] The Windows client on the shared Go core; its own copy of the core is gone.
- [x] Docker sources built against the current tree.

Not done: capsule padding. The core's race detector could not be run on the development machine for this work (no C compiler there); CI builds and tests ran on every target.

## Planned work

No committed release numbers or dates are assigned to the items below.

- [ ] Windows: before connecting, detect another VPN that already owns the default route. Ask whether to continue: another VPN is already connected, and continuing builds a tunnel inside a tunnel. Connect only after confirmation. Do not disconnect the other VPN. The Windows GUI is English, so the dialog copy should match that UI. If the user confirms, pin the MASQUE server bypass to the physical gateway. Checked before `CreateTUN`

- [ ] Sign the Windows binaries and MSI with a code-signing certificate. Without a signature SmartScreen shows its warning for an unknown publisher, and a quiet install can be blocked by policy.

- [ ] Find out why the Windows service log (`%ProgramData%\MASQUE\masque-svc.log`) stopped receiving entries after 7 November 2026; a client-side record of each reconnect is needed to diagnose drops like those of 5 December.

- [ ] Expand troubleshooting documentation and platform-specific FAQs. The stale release-status and transport descriptions were removed in the November documentation pass across the repository guides and Wiki; keep new pages consistent at each release.

- [ ] Add user-selected app exclusions on Android phone using VpnService.Builder.addDisallowedApplication. The MASQUE package itself remains excluded. Apply changes on the next Connect. Android TV is not included; excluded apps are outside the tunnel and its kill switch.


## Delivered foundation

This is a capability summary, not a second changelog.

| Area | Delivered capabilities |
|---|---|
| Core tunnel | HTTP/3 CONNECT-IP over QUIC/UDP, HTTP/2 CONNECT-IP over TCP, private-CA client authentication, and a shared Go client core. |
| Server | Config/certificate generator, systemd/NAT setup, multi-client return-path demultiplexing, sticky addresses by client certificate CN, graceful shutdown, optional IPv6 pools/forwarding, and a TCP website for unauthenticated/non-VPN connections. |
| Profiles | Multi-profile storage with an active-profile picker on Android phone/TV, Windows, and iOS; per-profile directories, re-import updates in place, automatic migration of pre-2.2 single-profile installs; global transport/MTU/kill-switch settings. Delivered in v2.2.0. |
| Android and TV | Server-assigned addresses, two-phase connection setup, TV flavor and paste import, network-change reconnect without closing TUN, tunnel data-plane watch with redial, battery-exemption prompt on phones, optional kill switch, IPv6 handling, transport/MTU controls, and day/month traffic statistics. |
| Windows | Service + GUI + MSI, Wintun, optional kill switch, IPv6 tunnel routes, immediate QUIC session closure on Disconnect, sleep-reconnect rebuild, the QUIC silence watch since v2.3.0, transport/MTU controls, and day/month traffic statistics. |
| Connectivity | QUIC keepalive, optional dual-port QUIC dialing, IPv6 QUIC transport, TCP CONNECT-IP, documented alternate-port redirects, since v2.3.0 ECH on both transports with QUIC version 2 first, and since v2.4.0 a browser-shaped TCP handshake, DNS-over-HTTPS for the server's name, jittered keepalives, and an optional port range. |
| Operations | Windows VPS installer with certificate issuance/revocation, UDP/TCP deployment and profile QR display; server CN denylist; install.sh; checksums/attestations; Docker/Compose sources. |
| User interface | Android/Windows icons, version display, QUIC RTT display, and TCP-session ping in the Android/TV/Windows clients. |
| iOS | Public TestFlight distribution with a Packet Tunnel client and shared Go core.  |

The initial public v1.0 release shipped on 14 August 2026. Detailed version-by-version changes belong in the [changelog](../CHANGELOG.md).

## Dependency policy

quic-go and connect-ip-go versions are pinned deliberately. Their APIs and release schedules do not always move together. Dependency upgrades require end-to-end testing across the affected clients and server before adoption; historical upgrade tasks are not future release commitments.

## Out of scope for now

- Additional numbered-profile UI or rename work. Issuance already writes masque-client-N.profile.masque with CN masque-client-N; revocation uses that index. Bootstrap remains profile.masque.
- DoH/DoT inside the tunnel. This is a self-hosted VPS model; plaintext DNS carried inside the tunnel is visible to the VPS operator by design, rather than to the local ISP on the client-to-VPS path.
- GUI certificate management beyond the Windows VPS installer. Credentials are generated and distributed out of band.
- Multi-hop or chained proxy support.
