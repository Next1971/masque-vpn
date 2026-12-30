# Changelog

All notable changes to MASQUE VPN are documented here.

## [v2.4.1] - 2026-12-30

**GitHub Latest. Server and clients.** Replaces [v2.4.0](https://github.com/Next1971/masque-vpn/releases/tag/v2.4.0) with a dependency update; no feature changes.

### Security

- `github.com/klauspost/compress` 1.17.4 → 1.21.0 and `github.com/andybalholm/brotli` 1.0.6 → 1.3.0. Both came in with uTLS in v2.4.0 and had open Dependabot alerts: a panic on malformed zstd and brotli input. The client advertises brotli certificate compression, so a server, or whoever answers in its place before the certificate is verified, could reach that decoder and crash the client process. Not a code execution or an information leak.
- `install.sh` and the setup helper download the v2.4.1 server by default when no binary is supplied.
- Android `versionName` 2.4.1 / 2.4.1-tv, `versionCode` 33. Windows shows v2.4.1. iOS 2.4.1 through TestFlight. Docker image tag `masque-vpn-server:2.4.1`.

## [v2.4.0] - 2026-12-30

**GitHub Latest. Server and clients.** Replaces [v2.3.0](https://github.com/Next1971/masque-vpn/releases/tag/v2.3.0). What the tunnel looks like on the wire, on top of the hardening of v2.3.0. iOS 2.4.0 is on [TestFlight](https://testflight.apple.com/join/x52N41V1); no IPA is attached. Docker sources are back in the release, built against this tree.

### Added

- **A browser-shaped handshake on the TCP transport.** The TLS handshake is made with uTLS and carries a ClientHello with the shape of a desktop Chrome: its cipher, group, and signature lists, GREASE values, and an extension order shuffled for every connection. The first record leaves in two TCP segments. The HTTP/2 session runs on a small client of this project, which sends the request headers a browser sends to the CONNECT-IP endpoint. Verified against the reference ClientHello captured from Chrome 159.
- **The server's name is resolved over DNS-over-HTTPS.** A hostname in the profile is looked up through two public resolvers by address, with the same handshake and HTTP/2 the VPN connection uses. The network's own resolver does not see the name, and a plain DNS answer cannot be rewritten on the way. When both resolvers fail, the system resolver is asked as before. iOS asks through Network Extension connections so the lookup stays on the physical path. `[server] lookup = "system"` keeps the system resolver alone.
- **Port hopping.** `install.sh` takes `MASQUE_HOP_PORTS=FIRST-LAST` (for example `20000-29999`): the range is redirected to the server's port for UDP and TCP, opened in the firewall, and written into profiles as `[server].hop_ports` (`gen-config.sh --hop-ports`). A profile with the range draws one port of it for every connection and goes there first; a reconnect draws another. The profile ports follow when the range does not answer: on QUIC once every attempt on it has failed or after 3 seconds, on TCP in address order. The range must not hold port 22 or the server's own port. Off until configured.
- `Docker sources for this tree` (`masque-docker-2.4.0.zip`): the image tag is `masque-vpn-server:2.4.0`.

### Changed

- **Keepalives do not keep a rhythm.** The TCP ping interval is drawn from 12 to 28 seconds and the QUIC idle timeout from 25 to 50 seconds for every connection, where both were fixed before. A silent session is given up sooner: a TCP session after three unanswered pings, QUIC as before after 45 seconds without a packet from the server.
- The Windows client now uses the same Go core as Android and iOS; its own copy of the core is gone.
- The fallback connection made without ECH carries no ECH extension at all. Before, an empty placeholder was sent, which a network that drops ECH dropped as well.
- Dependencies: quic-go 0.67.0 and connect-ip-go 0.9.0.

### Fixed

- Two defects in the HTTP/2 client that carried the TCP session: data that had arrived before the end of the stream was dropped when the end was seen first, and the headers of two parallel streams could go out in another order than their numbers, which a server must reject. The first could lose the last capsules of a burst.
- `install.sh` and the setup helper download the v2.4.0 server by default when no binary is supplied (was v2.3.0).

### Compatibility

- Existing profiles and certificates work unchanged. The lookup of the server's name now goes over DNS-over-HTTPS for every profile that names a host; profiles that name an address are not affected.
- The name may now resolve to an IPv6 address the system resolver did not return. The core lists IPv6 first, as before.
- Old clients connect to the new server as before. A client from this tree connects to a v2.0.0 or later server as the v2.3.0 client did.
- Android: `versionName` 2.4.0 / 2.4.0-tv, `versionCode` 32. Windows shows v2.4.0. iOS 2.4.0 through TestFlight.

## [v2.3.0] - 2026-12-05

**GitHub Latest. Server and clients.** Replaces Latest [v2.2.0](https://github.com/Next1971/masque-vpn/releases/tag/v2.2.0) and the server [v2.1.0](https://github.com/Next1971/masque-vpn/releases/tag/v2.1.0). Transport hardening on the server and in the clients, plus reconnect fixes for Windows and iOS. iOS 2.3.0 (Apple build 47) is on [TestFlight](https://testflight.apple.com/join/x52N41V1); no IPA is attached.

### Added

- **Encrypted Client Hello (ECH)** on both transports. The server holds an ECH key (`[tls]` `ech_config` and `ech_key`; `vpn-server -gen-ech -ech-name NAME` creates one) and every profile carries its config as `[tls].ech` (base64). Nothing is published in DNS.
  - `gen-config.sh` makes the key when it has the server binary (`--ech-bin`, which `install.sh` always passes). `--ech-name` sets the public name, the one name a network sees; the default is `--host` when that is a domain. `--no-ech` turns ECH off. `issue-client.sh` copies the server's config into every new profile.
  - Android, Windows, and iOS import the key from `profile.masque` and hand it to the Go core.
  - When the server rejects the config (the key was rotated), the client reconnects without ECH on the same transport instead of failing. Automatic mode also starts a TCP connection without ECH after 4 s.
- **A cover site.** `[tls]` `cover_proxy` is a web server on the host (for example Caddy on 127.0.0.1:8080) that answers every TCP request which is not a VPN session, HTTP/1.1 and HTTP/2, with the visitor's own Host header. `gen-config.sh --cover-proxy`, `install.sh` `MASQUE_COVER_PROXY`. Without it the server keeps its built-in page. UDP still requires a client certificate before any HTTP.
- **A public server certificate.** `gen-config.sh --server-cert`, `--server-key` and `--client-root` (`install.sh` `MASQUE_SERVER_CERT`, `MASQUE_SERVER_KEY`, `MASQUE_CLIENT_ROOT`) point the server at a Let's Encrypt certificate where the ACME client keeps it. Profiles then trust that public root instead of the private CA, and the server reloads the two files when they change (checked at most once a minute; the last valid pair is kept on a bad file). `server/roots/letsencrypt-roots.pem` holds the four Let's Encrypt roots (X1, X2, YE, YR), each compared with the files on letsencrypt.org on 4 December 2026; X1 and X2 also with Ubuntu's trust store.

### Changed

- **QUIC version 2 first.** The client offers version 2 and starts a version 1 dial one second later; the first handshake to finish wins. The server already accepted both.
- **No UDP probe.** A client no longer sends its signature datagrams (version `0a0a0a0a`) from a fresh socket before connecting. Automatic mode starts QUIC v2 at once, QUIC v1 after 1 s, TCP after 1.2 s, and TCP without ECH after 4 s when the profile has ECH. UDP only never opens TCP. TCP only starts at once.
- **No CA name in the handshake.** The server asks for a client certificate without naming the private CA on UDP or TCP, so the CA's name is no longer broadcast to the network.
- **A CA name of its own per installation:** `gen-config.sh --ca-name` (default `<host> CA`), `install.sh` `MASQUE_CA_NAME`. Before, every installation called its CA `MASQUE-Internal-CA`.
- `gen-config.sh` checks that `--ech-config` is an ECH config and prints the public name in its summary, also when it only issues clients.
- `install.sh` allows traffic arriving on the tunnel interface when ufw is present. Before, the default deny policy dropped what a client sent to the server's own tunnel address, such as a ping to `fd00:8::1`; forwarded traffic was not affected. Existing installations need `ufw allow in on masque0` once.

### Compatibility

- Old clients connect to the new server as before. A client from this tree connects to a v2.1.0 server: with ECH in the profile the old server ignores it and the client retries without ECH.
- The released apps import a profile that carries `ech`; they do not read the key. Console clients built before this change reject it as an unknown key: rebuild them or remove the `ech` line.
- ECH needs a domain as its public name. With an IP as `--host` there is no ECH unless `--ech-name` names a domain.
- ECH changes the ClientHello's fingerprint and can show the network a name other than the server's: the public name is the server's own domain unless `--ech-name` names another one, and the generator refuses Cloudflare's. With the default, nothing is hidden that was not visible before, and a client that falls back to plain TLS shows the name in clear.
- A fresh installation is not an upgrade. Replacing the CA, as on any reinstall, invalidates the profiles issued before.

### Fixed

- **Windows reconnects when the server goes silent.** The Windows client did not have the QUIC silence watch that Android has since v2.1.2: after a Wi-Fi drop that left the socket open, it waited for the three-minute QUIC idle timeout and only a manual Disconnect and Connect brought it back. It now redials after 45 seconds without a packet from the server, like Android.
- **iOS reconnects when the server goes silent.** After a Wi-Fi drop that left the socket looking ready, the app waited for the QUIC idle timeout of three minutes, because its watchdog looked at a cached RTT that stays non-zero. It now also watches for the server's packets: 25 seconds without one, with two keepalives expected in that time, is a reconnect. Android had its own data-plane watch since v2.2.0; Windows reconnects on the connection error.
- `install.sh` and the setup helper download the v2.3.0 server by default when no binary is supplied (was v2.1.0).

## [v2.2.0] - 2026-11-28

**GitHub Latest. Client-only.** Replaces Latest [v2.1.3](https://github.com/Next1971/masque-vpn/releases/tag/v2.1.3) for Android phone, Android TV, and Windows, and attaches `masque-setup.exe` again. The published **server stays v2.1.0** — do not replace the VPS binary for this release. iOS 2.2.0 ships through TestFlight by 7 December 2026. No IPA in this drop.

### Added

- Multi-profile clients on all platforms: store several imported profiles and pick the active one in the app UI.
  - Profiles live one directory each (certificates plus metadata) with a single active-profile pointer. The profile id combines the server name with the client certificate hash, so re-importing a bundle updates that entry instead of creating a duplicate. Pre-2.2 single-profile installs migrate automatically on first use.
  - Windows: profile dropdown and Delete in the GUI. The service answers `list_profiles`, `set_active`, and `delete_profile` over the named pipe, and refuses switching or deleting the active profile while connected, so the GUI disconnects first.
  - Android phone: profile spinner with a Delete button. Switching while connected disconnects the current session after a confirmation.
  - Android TV: a compact picker row one D-pad press above Connect; Connect stays the first control.
  - iOS: profile menu with Delete; switching while connected disconnects first and applies the switch when the stop finishes. The Packet Tunnel extension needs no update and reads the active profile.
  - Transport, MTU, kill switch, autoconnect, and traffic counters remain global per-device settings.

### Fixed

- masque-setup.exe: the embedded install script downloaded the v2.0.0 server by default when no Linux binary sat beside the EXE. It now defaults to v2.1.0, like `server/install.sh`. (The v2.1.0 release asset was replaced accordingly in November 2026.) The wizard layout also fits smaller 14-inch displays.

### Changed

- Dependency updates since v2.1.3: connect-ip-go 0.7.0 with quic-go v0.65.0 (Windows and Android Go modules), golang.org/x/net 0.63.0 (Windows and Android), golang.org/x/crypto 0.59.0 (Windows), golang.org/x/sys 0.50.0 (Android), Android Gradle plugin 9.5.2, Gradle wrapper 9.9.1.

### Compatibility

- Profiles and certificates do not change. Keep the v2.1.0 server.
- Install the v2.2.0 APK or MSI over the previous client. A v1.7.1 client still reaches the v2.1.0 server over UDP; TCP needs a v2.0.0 or v2.1.0 server.
- Android `2.2.0` and `2.2.0-tv` (`versionCode` 30). Windows product **2.2.0**.

## [v2.1.3] - 2026-11-07

**GitHub Latest. Client-only.** Replaces Latest [v2.1.0](https://github.com/Next1971/masque-vpn/releases/tag/v2.1.0) for Android phone, Android TV, and Windows. The published **server stays v2.1.0**. No Linux binary, `install.sh`, Docker zip, or `masque-setup.exe` in this drop. iOS stays on [TestFlight 2.1.1](https://testflight.apple.com/join/x52N41V1).

### Fixed

- Android phone: Dial no longer blocks the UI thread. On filtered mobile data (whitelist) Connect no longer freezes the app, and Disconnect still works while a handshake is in flight. `versionCode` 29, version `2.1.3`.
- Android TV: the same Dial/Disconnect fix, on top of the v2.1.2 wake lock and silent-path redial and the v2.1.1 Connect layout. `versionCode` 29, version `2.1.3-tv`.
- Windows: the tunnel rebuilds after sleep instead of sitting dead until a manual Connect. Double-clicking a newer MSI stops the old service, replaces the files, and starts the new service. The GUI shows `v2.1.3`.

### Compatibility

- Profiles and certificates do not change. Keep the v2.1.0 server.
- A v2.1.3 client reaches a v2.1.0 server over UDP and TCP.

## [v2.1.2] - 2026-11-04

**Optional Android TV release. Not Latest.** Latest stays [v2.1.0](https://github.com/Next1971/masque-vpn/releases/tag/v2.1.0). Replaces the v2.1.1 TV APK for new installs. No phone APK, MSI, server binary, installer, or IPA.

### Fixed

- Android TV: a frozen set no longer leaves a dead VPN up. The service holds a partial wake lock and a Wi-Fi lock while the tunnel is up, so QUIC keepalives still go out. If no QUIC packet arrives for 45 seconds, or TCP PINGs fail, the client drops the session and dials again. `versionCode` 28, version `2.1.2-tv`.
- Android TV TCP: cancelling the dial timeout no longer resets the HTTP/2 CONNECT stream immediately after a successful handshake.
- Android TV layout from v2.1.1 is included: Connect is the first control and stays on a 540dp screen.

## [v2.1.1] - 2026-10-31

**GitHub pre-release. Not Latest.** Latest stays [v2.1.0](https://github.com/Next1971/masque-vpn/releases/tag/v2.1.0). Optional Android TV APK for sets where Connect is below the screen. No phone APK, MSI, server binary, installer, or IPA.

### Fixed

- Android TV: Connect is the first control and the column fits a 540dp TV screen. v2.1.0 drew Connect and Settings below the panel after the traffic lines were added. `versionCode` 27, version `2.1.1-tv`.

## [v2.1.0] - 2026-10-15

**GitHub Latest.** Replaces [v1.7.1](https://github.com/Next1971/masque-vpn/releases/tag/v1.7.1). Phone APK, TV APK, Windows MSI, `masque-setup.exe`, Linux server (amd64 and arm64), `install.sh`, `gen-config.sh`, and Docker sources. [iOS 2.0](https://testflight.apple.com/join/x52N41V1) stays on TestFlight. No IPA.

The published server had never carried a TCP tunnel, and it had never answered a browser. v2.0.0 was a pre-release that opened a TCP port and still rejected any handshake without a client certificate. v2.1.0 keeps that TCP tunnel and serves a website to everyone else.

### Added

- TCP 443 (or whichever port the server binds) asks for a client certificate and does not require one. A certificate signed by the private CA, plus an HTTP/2 CONNECT-IP request to `/vpn`, opens the tunnel. A missing, foreign, or revoked certificate gets an HTML page (`Notes`). A normal browser GET gets the same page.
- TCP accepts HTTP/2 and HTTP/1.1, so a browser can load that page.
- Client settings on Android phone, Android TV, Windows, and iOS: transport (Automatic, UDP only, TCP only), MTU (default 1340, range 1280–1500), kill switch (default off).
- Day and month traffic on the main screen, in MB.
- Ping during a TCP session (HTTP/2 PING), same display as the QUIC RTT.
- `masque-setup.exe` installs the UDP+TCP server, optional second port, and shows a profile QR for the phone and iOS.

### Changed

- Android `2.1.0` (`versionCode` 26). Windows product **2.1.0**. `install.sh` defaults to release **v2.1.0**. Docker image tag `masque-vpn-server:2.1.0`.
- UDP is unchanged: the private CA is required, and there is no website on UDP.

### Compatibility

- A 1.7.1 or older UDP client still reaches a 2.1.0 server over UDP.
- A 2.0.0 or 2.1.0 client reaches this server over UDP and over TCP.
- A 2.1.0 client still reaches an older UDP-only server over UDP. TCP needs a 2.0.0 or 2.1.0 server.
- iOS 2.0 on TestFlight uses the private CA and works with this server. It does not need a new profile.

## [v2.0.0] - 2026-10-11

**GitHub pre-release. Latest stays [v1.7.1](https://github.com/Next1971/masque-vpn/releases/tag/v1.7.1).** Full experimental drop: phone APK, TV APK, Windows MSI, Linux server, `install.sh`, and Docker sources. `masque-setup.exe` is not attached. Profiles and certificates are unchanged.

### Added

- Server listens for CONNECT-IP on UDP (HTTP/3) and TCP (HTTP/2) on the same bind port. An alternate port redirects both UDP and TCP to that process.
- Clients open TCP only when a short UDP probe gets no reply. The TCP dial uses the same host and the same ports (profile port, then optional `alt_port`).
- Docker image `masque-vpn-server:2.0.0` sets `GODEBUG=http2xconnect=1` and exposes `443/tcp`.

### Changed

- Tunnel MTU is **1340** on Android, Android TV, and Windows. The client forces this value. There is no MTU control and no TCP/UDP switch.
- Android `2.0.0` (`versionCode` 25). Windows product **2.0.0**.
- iOS stays UDP-only (TestFlight **v1.7**). A packet-pipe session does not fall back to TCP.

### Fixed

- A UDP probe that loses the race (another address already answered, or Connect was cancelled) no longer blocks forever on its completion signal. The socket closes when that probe finishes.

## [v1.7.1] - 2026-09-29

**GitHub Latest.** Client drop (APK + MSI). Replaces [v1.5.3](https://github.com/Next1971/masque-vpn/releases/tag/v1.5.3). The Linux server already running stays on 1.5.x. Android and Windows use `connect-ip-go` v0.4.0 but only wait for the server's address assignment, so they still connect to a v0.3.0 server. Android `1.7.1` (`versionCode` 23); Windows product **1.7.1**.

### Fixed

- Android no longer shows Connected before the QUIC socket is excluded from the VPN. `protect` and bind to the physical network happen before the TUN route. Connected is shown only after an ICMP echo to the server tunnel address (`10.8.0.x.1`) comes back. Two automatic redials if that probe fails.

### Changed

- Android and Windows clients: `connect-ip-go` v0.3.0 → v0.4.0 (`ReceiveAddressAssignment` only; no `ADDRESS_REQUEST`).
- Android Gradle Plugin 9.3.2 → 9.4.1. Wrapper is already Gradle 9.8.0.
- `quic-go` 0.63.0 is already on main.

## [v1.7] - 2026-09-15

**GitHub pre-release; Latest stays [v1.5.3](https://github.com/Next1971/masque-vpn/releases/tag/v1.5.3).** iOS TestFlight only. No APK, MSI, or Linux server on this tag. Optional IPv6 QUIC remains [v1.5.6](https://github.com/Next1971/masque-vpn/releases/tag/v1.5.6).

### Added

- Public TestFlight: [https://testflight.apple.com/join/x52N41V1](https://testflight.apple.com/join/x52N41V1). Marketing **1.7.0**, Apple build **20** (external testing approved). Built from [Actions run 20](https://github.com/Next1971/masque-vpn/actions/runs/33980112341) on `e708ea7`. **Expires in 80 days (4 December 2026)**; after that a new TestFlight build will be published for 90 days.

### Notes

- Android, Windows, and the Linux server stay on Latest **v1.5.3** (or optional **v1.5.6**). This TestFlight binary does not include later `main` iOS work (`alt_port`, QUIC over IPv6). Use an IPv4 profile and a single UDP port.

## [v1.5.6] - 2026-09-14

**GitHub release; Latest stays [v1.5.3](https://github.com/Next1971/masque-vpn/releases/tag/v1.5.3).** QUIC to the server over IPv6 (AAAA or an IPv6 literal). Linux full-route adds a `/128` host bypass so the UDP socket does not loop into TUN. Same CONNECT-IP protocol as v1.5.4. Android `1.5.6` (`versionCode` 22); Windows product **1.5.6**. **If a previous version already works, you do not need to install 1.5.6.**

### Fixed

- Windows: **Disconnect** closes the CONNECT-IP/QUIC session immediately. Previously the service only cancelled a context while `ReadPacket` stayed blocked, so the GUI stayed on Connected until a packet arrived or you stopped the `MasqueVpn` service.

### Added

- Client resolves A and AAAA; IPv6 is preferred. The QUIC UDP socket matches the peer family (`udp4` / `udp6`).
- `gen-config.sh --dial` writes a bracketed IPv6 address into client profiles. Server bind defaults to `[::]:port`.
- `install.sh` accepts optional `MASQUE_IP` (extra SAN) and `MASQUE_DIAL` (client QUIC address).

### Notes

- All earlier 1.5.x clients reach a 1.5.6 server over IPv4; a 1.5.6 client reaches an older IPv4-only server when the profile is IPv4 (or a name without a real AAAA). Do not publish AAAA for hostnames still used by pre-1.5.6 clients.
- `masque-setup.exe` still picks one UDP port and an IPv4/DNS public host. Dual-port and IPv6 literals stay in `gen-config.sh` / `install.sh`.

## [v1.5.5] - 2026-09-11

**Not published as a GitHub tag.** Server install packaging (`install.sh`, SHA256SUMS, Sigstore). Same CONNECT-IP protocol as v1.5.4. Those files ship in **v1.5.6**. v1.5.3 remains **Latest**.

### Added

- Public `server/install.sh`: as root, with `MASQUE_HOST` and `MASQUE_PORT`, downloads the matching Linux server binary and `gen-config.sh` from this GitHub Release, verifies `SHA256SUMS`, and installs `/opt/masque` (same layout as `masque-setup.exe`). If those files are already on disk (Windows helper upload), it skips the download.
- `SHA256SUMS` on the release. Sigstore / GitHub artifact attestations on the CI-built Linux server binaries and install scripts (`gh attestation verify <file> --repo Next1971/masque-vpn`).
- `.github/workflows/release.yml` on `v*` tags: Linux amd64/arm64, checksums, attestations, upload.

### Changed

- `masque-setup.exe` accepts Ubuntu **26.04** LTS (in addition to 22.04 / 24.04 and Debian 12). Clients stay **v1.5.4** (no APK/MSI rebuild).

### Notes

- Next on main, no extra pre-release: AGP 9.4 / Gradle 9.6 (Dependabot #75). **v1.5.6** is QUIC over IPv6.

## [v1.5.4] - 2026-09-10

**GitHub pre-release.** Library bump (`connect-ip-go` v0.3.0) plus dual-port QUIC dial. Same CONNECT-IP protocol; existing profiles keep working. **New Linux server binary** (first server drop since v1.5.1). v1.5.3 remains **Latest** until this soaks.

### Added

- Optional `[server].alt_port` in the profile: Android, Windows, and Linux clients race that UDP port and `[server].server`. First successful QUIC handshake wins; CONNECT-IP runs only on the winner. Omit `alt_port` for a single port (same as v1.5.3). iOS stores the field but still dials the profile port only.

### Changed

- `connect-ip-go` **v0.2.0 → v0.3.0** (server and clients). `quic-go` stays **v0.62.0** (what v0.3.0 pins).
- Android `1.5.4` (`versionCode` 21); Windows product **1.5.4**.

### Notes

- Dual-port is not guessed: write `alt_port = 2053` (or any other port) in the profile, and open that port on the VPS (listen or DNAT). `gen-config.sh --alt-port` writes the field.
- DoH/DoT and extra numbered-profile UI are not in this tag.

## [v1.5.3] - 2026-09-09

**GitHub Latest.** Client line after v1.5.2: Android TV Connect no longer crashes. Ships optional **kill switch** (default off) and optional IPv6 in the tunnel. Same CONNECT-IP protocol; existing profiles keep working. No new Linux server binary is required.

### Fixed

- Android TV: Connect crashed when building the VPN notification — TV has only `LEANBACK_LAUNCHER`, so `getLaunchIntentForPackage()` was null. Use the leanback launch intent.
- Android TV: skip the battery-exemption Settings screen (often missing on leanback).
- Android: if `VpnService` rejects IPv6 addresses or `::/0`, continue with IPv4 only.

### Changed

- Android `1.5.3` (`versionCode` 20); Windows product **1.5.3**.

### Notes

- Next client/server slice is **v1.5.4**: library bump, then Android dual-port. Numbered issue files already ship; DoH/DoT is out of scope (self-hosted VPS). iOS TestFlight stays **v1.7** (not later than **12 October 2026**).

## [v1.5.2] - 2026-09-09

**GitHub pre-release.** Optional **kill switch** on Android and Windows. Same CONNECT-IP protocol; existing profiles keep working. Default is **off**. Superseded as Latest by **v1.5.3**.

### Added

- Android phone/TV: checkbox **Kill switch**. While the VPN session is up, `VpnService.setBlocking(true)` and a held TUN so apps cannot fall back to the underlay if the QUIC session dies. Disconnect still tears the TUN down.
- Windows GUI/service: the same toggle in `settings.json` (`kill_switch`). Routes go up before the first dial; they stay until **Disconnect**, so a dead tunnel blackholes traffic instead of restoring the physical default gateway.

### Notes

- Kill switch does not survive a killed VPN process (OEM battery saver, `taskkill`). On Android, also enable system **Always-on VPN** and **Block connections without VPN**.
- Changing the checkbox while already connected applies on the next Connect (Android blocking flag is set when TUN is established).

## [v1.5.1] - 2026-09-06

**GitHub pre-release.** Maintenance line after v1.5.0. Same CONNECT-IP protocol; existing profiles keep working. v1.5.0 remains **Latest**.

### Added

- Server CN denylist: `/opt/masque/blocked_cns` (one Common Name per line) plus optional `tls.blocked_cns` in `config.server.toml`. Reload requires a process restart.
- `masque-setup.exe`: **Revoke certificate** writes the CN to that file and restarts `masque.service`.
- Documented VPS UDP redirect when outbound **UDP 443** is dropped: listen on 443, DNAT/REDIRECT an alternate port (typically **2053**) to 443, point the client profile at `:2053`.

### Changed

- Client tunnel MTU default **1369** (Android `versionCode` 18, Windows product **1.5.1**, new `gen-config.sh` profiles). Chosen from path MTU tests: MTS mobile data DF-safe at 1370, loss at 1380; one-byte margin. See `docs/benchmarks/mtu.md`.
- Docker image tag `masque-vpn-server:1.5.1`.

### Notes

- First successful **iOS** on-device result. No iOS binary is attached to this GitHub release. TestFlight access is planned for **v1.6** (not later than **12 October 2026**).
- Android simultaneous dual-port (UDP 443 and the alternate port at once) is planned for **v1.6**. Until then use the VPS redirect and a single port in the profile.

## [v1.5.0] - 2026-08-30

**Was GitHub Latest** until v1.5.3. Optional **IPv6 inside the tunnel**. Existing IPv4-only server configs (no `tun_addr_v6` / `pool_cidr_v6`) behave as before. Client profiles do not change. QUIC to the server stays on IPv4; do not add an AAAA for the VPN hostname in this release.

### Added

- Server: optional ULA pool `fd00:8::/64`, sticky `/128` per client CN, `route_v6` (`::/0` by default).
- NAT66 (ip6tables MASQUERADE) in systemd, Docker entrypoint, and `gen-config.sh`.
- Android 1.5.0 (`versionCode` 17): assigned IPv6 on TUN, forward instead of sink when the server hands out v6.
- Windows GUI and console clients: IPv6 address on Wintun plus `::/0` through the tunnel.
- Linux console `vpn-client`: IPv6 address and default (or test) route through TUN.

### Changed

- Android NDK pin **29.0.13599879** (AGP 9; local and CI).
- Windows product version **1.5.0** (winres / MSI).

## [v1.4.2] - 2026-08-29

**Experimental GitHub pre-release.** This tag is a test of the Windows VPS installer (`masque-setup.exe`), not a promotion of the Android/Windows VPN clients. Clients stay on **v1.4.0** (stable) / **v1.4.1** (maintenance pre-release). The setup tool can brick a misconfigured VPS, stores SSH host keys locally, and has **no certificate revocation**. Use only on machines you can wipe.

### Added

- **Windows VPS installer** (`masque-setup.exe`): SSH as root (password or key), refuse OS other than Ubuntu 22.04/24.04 or Debian 12, suggest free UDP ports (443, 2053, 8443, 41234), open ufw if present, install the MASQUE server, then **OK / not OK** only after a QUIC probe to the live listener. The CA key stays on the VPS.
- Setup app **does not overwrite** an existing `/opt/masque` install: Connect detects the service/config and goes straight to issuing keys.
- Setup app **issues `profile.masque` from #9** (`masque-client-9` …): numbers **1–8 are reserved test CNs**. Shows app-issued count out of 253 pool slots. Windows GUI imports the same `profile.masque` (no separate toml bundle).
- `gen-config.sh`: `--index`, `--android-only`, `--client-only` so later clients do not replace `server.crt`.

### Requirements (setup EXE)

Put the matching **Linux server binary next to** `masque-setup.exe` (`vpn-server-linux-amd64` or `vpn-server-linux-arm64` from this release), or choose the file in the UI. The EXE does not embed the server.

## [v1.4.1] - 2026-08-28

Maintenance / packaging pre-release. Same CONNECT-IP protocol as v1.4.0; existing profiles keep working.

### Added

- **Docker** image and Compose for the server (`server/Dockerfile`, `server/docker-compose.yml`): host network, TUN, NAT via entrypoint.
- Android UI shows **version** (`v1.4.1 (16)`) on phone and TV.
- High-contrast **blue mask** launcher / TV banner icons.

### Fixed

- Server **graceful shutdown** on `SIGTERM`/`SIGINT` (no more `select {}`).
- Android **IPv6 sink** (`::/0` + ULA address) so apps cannot bypass the VPN on dual-stack networks; Go core drops IPv6 datagrams and rewrites wrong IPv4 TUN sources.
- Android TUN uses **`/24`** on-link (server still assigns `/32`) to avoid OEM Wi-Fi source addresses.
- Rebuild TUN when reconnect assigns a different IP (`assigned-ip-changed`).

### Changed

- Android toolchain: **AGP 9.3.2**, **Gradle 9.5.0**, built-in Kotlin (no separate `kotlin-android` plugin). NDK pinned to **27.0.12077973**.
- Windows installer / EXE product version **1.4.1**.

## [v1.4.0] - 2026-08-25

### Added

- **App icon** on Android (launcher, adaptive icon, notification, TV banner) and Windows (tray, window, Start menu, MSI Add/Remove Programs, EXE resources).
- **Ping to server** on the Android and Windows screens: smoothed QUIC RTT to the MASQUE node (not ICMP through the tunnel).
- CI now publishes **linux-amd64** and **linux-arm64** server binaries as workflow artifacts (no certificates inside).
- Repository renamed from `masque-vpn-mvp` to `masque-vpn` (GitHub redirects the old URL).

### Changed

- Server install now **requires 64 MiB UDP socket buffers** (`rmem_max` / `wmem_max`). Documented in `server/README.md`; `masque.service` and `server/sysctl/99-masque-udp.conf` apply `67108864`.

### Tests

- Android stability for this line is complete. After **8 hours of airplane mode** the tunnel came back cleanly.

## [v1.3.1] - 2026-08-23

Pre-release. Automated GitHub Actions checks on this repository pass; there is still no third-party security audit.

### Added

- **Windows desktop client:** LocalSystem service + Fyne GUI (no UAC for daily use) + per-machine MSI. Import `.masque` or toml+`certs/`; the tunnel survives closing the GUI.
- **Android TV:** “Paste config from clipboard” so TVs without working IME paste can import a profile in one click.

### Changed

- README wording: GitHub CI is acknowledged; lack of an independent pentest is still stated plainly.

## [v1.3] - 2026-08-21

Requires a **server upgrade** together with the Android client. A v1.2 server will still accept clients, but reconnect after sleep or a network change can assign a new `/32` and leave the phone TUN silent (`datagram source address not allowed`).

### Added

- **QUIC keepalive** on the client and server (`KeepAlivePeriod` 15s, `MaxIdleTimeout` 3 minutes).
- **Android battery-exemption** prompt before Connect (`REQUEST_IGNORE_BATTERY_OPTIMIZATIONS`).
- **Session reconnect** in the gomobile bridge: the TUN fd stays up; only QUIC/CONNECT-IP is redialed. The VPN service is not stopped on a transport error.
- **Underlying network tracking** on Android (`NetworkCallback`, `setUnderlyingNetworks`, `protect` / `bindSocket` on the QUIC UDP fd) so Wi-Fi → LTE does not leave the socket on a dead path.
- **Sticky tunnel addresses** on the server: the same client certificate CN gets the same `/32` across reconnects.

### Fixed

- Android UI no longer shows “profile ready” / Connect after sleep while the VPN is still running.
- `poc-client` no longer defaults to `InsecureSkipVerify`; a CA (`-ca`) is required (closes CodeQL `go/disabled-certificate-check` on that tool).

### Known limitations

- Long OEM Doze freezes can still halt keepalives; the exemption dialog is not honored on every vendor.
- Airplane mode for many minutes is not a dedicated code path; recovery is the same reconnect + sticky IP.

## [v1.2] - 2026-08-16

### Fixed

- **Android multi-device:** the Android client now uses the address assigned by
  the server (via a two-phase connect) instead of a hardcoded TUN address, so
  multiple Android devices can be connected at the same time. Previously the
  second device connected but received no traffic.
- **Android TV:** "Import from file" no longer freezes the app on TVs without a
  file manager; it detects the missing handler and guides the user to paste-text
  import.

### Added

- **Android TV build** — a dedicated `tv` product flavor (application id
  `com.next1971.masque.tv`) with a leanback launcher, D-pad UI, and paste-text
  profile import. Installs side by side with the phone build.

### Known limitations

- Importing a profile from a file on Android TV is not supported yet (many TVs
  have no file manager). Use paste-text import instead.

### Documentation

- Added [docs/CLIENTS.md](docs/CLIENTS.md): how to issue one config bundle per
  device and add more devices reusing the same CA.

## [v1.1] - 2026-08-16

### Fixed

- **Multi-client routing (server):** a single TUN reader now demultiplexes
  return traffic to the correct client by destination IP, fixing concurrent
  connections from multiple clients.

## [v1.0] - 2026-08-14

### Added

- Initial public MASQUE VPN MVP release.
- Server, Windows client, and Android application sources.
- QUIC + HTTP/3 CONNECT-IP transport with mutual TLS, as described in the project README.

### Notes

- This release is experimental and has not received an independent security audit.
