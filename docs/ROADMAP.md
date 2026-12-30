# Roadmap

> Status: 30 December 2026, after release v2.4.0. This page has three parts: what is released, what the product does today, and what is planned. Version-by-version history is in the [changelog](../CHANGELOG.md) and in [GitHub Releases](../../../releases).

## Current releases

| Release | Status | Scope |
|---|---|---|
| [v2.4.0](../../../releases/tag/v2.4.0) | GitHub Latest: server and all clients | A browser-shaped TLS handshake on TCP, DNS-over-HTTPS for the server's name, jittered keepalives, an optional server port range. Linux server, `install.sh`, `gen-config.sh`, Docker sources, Android phone and TV APKs, Windows MSI, `masque-setup.exe`. iOS 2.4.0 on [TestFlight](https://testflight.apple.com/join/x52N41V1). |
| [v2.3.0](../../../releases/tag/v2.3.0) | Previous release, replaced by v2.4.0 | ECH on both transports, QUIC version 2 first, no UDP probe, a CA name per installation, an optional public certificate with a cover site, self-reconnect for Windows and iOS. |

Older releases are listed in the [changelog](../CHANGELOG.md).

## What is delivered

Everything in this section is in v2.4.0.

### Transport and what the network sees

- [x] HTTP/3 CONNECT-IP (RFC 9484) over QUIC/UDP as the normal transport, and HTTP/2 CONNECT-IP over TLS/TCP on the same port number.
- [x] Automatic / UDP only / TCP only on every client. Automatic starts QUIC version 2 at once, version 1 after one second, TCP after 1.2 seconds, and keeps the first connection that is established. No probe is sent before the handshake.
- [x] Encrypted Client Hello on both transports. The config travels in the profile, not in DNS; the public name is the server's own domain unless another one is set; a client whose config the server rejects reconnects without ECH.
- [x] On TCP, a ClientHello with the shape of a desktop Chrome (uTLS): its cipher, group, and signature lists, GREASE values, an extension order shuffled per connection, and the first record in two TCP segments. The HTTP/2 session is a client of this project with the request headers a browser sends.
- [x] The server's name is resolved over DNS-over-HTTPS through two public resolvers by address; the system resolver is the fallback; `lookup = "system"` asks for it alone. On iOS the lookup goes through Network Extension connections.
- [x] Keepalives without a rhythm: the TCP ping interval is drawn from 12 to 28 seconds and the QUIC idle timeout from 25 to 50 seconds per connection.
- [x] An optional second port (`alt_port`) and an optional port range (`MASQUE_HOP_PORTS`, `[server].hop_ports`): one drawn port per connection, the profile ports as the fallback.
- [x] The server asks for the client certificate without naming the CA.

What this hides and what it does not is measured and described in [Censorship resistance](CENSORSHIP.md#what-the-network-sees).

### Authentication and certificates

- [x] A private certificate authority per installation, with a name of its own. It signs the server certificate and one client certificate per device.
- [x] On UDP a valid client certificate is required before any HTTP. On TCP the handshake asks for it, and a valid certificate plus a CONNECT-IP request opens the VPN; browsers and other connections receive a website.
- [x] An optional public server certificate (Let's Encrypt and the like, kept where the ACME client renews it) with a cover site on the host, so that the server's address shows an ordinary website.
- [x] Client certificates are issued one per device (`masque-client-N`); the server keeps an address per certificate and can block a client by name.

### Clients

| Platform | Delivered |
|---|---|
| Android phone and TV | Two-phase connection setup, network-change reconnect without closing TUN, data-plane watch with redial, battery-optimization prompt (phone), optional kill switch, transport and MTU controls, day/month traffic statistics, paste import on TV. |
| Windows | Service, GUI and MSI; Wintun; optional kill switch; sleep reconnect; the silence watch; transport and MTU controls; day/month traffic statistics. The same Go core as the other clients. |
| iOS | Packet Tunnel client on TestFlight, with UDP and TCP. The silence watch with a 25-second limit. |
| All | Several profiles per device with an active-profile picker; ping (the smoothed QUIC RTT on UDP, the last HTTP/2 ping on TCP). |

### Server and deployment

- [x] One Linux binary (amd64, arm64): QUIC and HTTP/2 listeners, address assignment, return-path demultiplexing, graceful shutdown, optional IPv6 pools and forwarding.
- [x] `install.sh` for a fresh Ubuntu/Debian installation, with checksums and a refusal to overwrite an existing CA, configuration, or service. `gen-config.sh` and `issue-client.sh` for certificates and profiles, with QR display in the Windows helper.
- [x] `masque-setup.exe`: installs or issues from Windows over SSH.
- [x] Docker Compose sources (host networking, NET_ADMIN, /dev/net/tun). Sources only: no prebuilt image is published.
- [x] Checksums and build attestations on every release.

## Planned work

No release numbers or dates are assigned to the items below.

- [ ] Windows: before connecting, detect another VPN that already owns the default route and ask whether to continue (the dialog in English, like the rest of the GUI). Do not disconnect the other VPN. If the user confirms, pin the MASQUE server bypass to the physical gateway.
- [ ] Sign the Windows binaries and MSI with a code-signing certificate. Without a signature SmartScreen warns about an unknown publisher, and a quiet install can be blocked by policy.
- [ ] Find out why the Windows service log (`%ProgramData%\MASQUE\masque-svc.log`) has received no entries since 7 November 2026. A client-side record of each reconnect is needed to diagnose drops.
- [ ] User-selected app exclusions on Android phone (`VpnService.Builder.addDisallowedApplication`), applied on the next Connect. Android TV is not included; excluded apps are outside the tunnel and its kill switch.
- [ ] Capsule padding on the TCP transport: the first record is already split in two segments, the capsules themselves are not padded.
- [ ] The setup helper does not deploy the port range; it is set through `install.sh` or by hand.
- [ ] A prebuilt Docker image.
- [ ] More troubleshooting pages and platform-specific FAQs.

## Decisions and limits

- An address that is blocked outright cannot be reached by any transport: the answer is a fresh address or the port range, not another protocol trick.
- The project sends no active attacks against censorship equipment and uses no trick that depends on a bug in one censor.
- In-tunnel DNS is plaintext and visible to the VPS operator. DNS-over-HTTPS is used for the server's name only. DoH or DoT inside the tunnel is not planned.
- The kill switch is an application-level feature and depends on the service staying alive; OS-level always-on VPN is separate.
- GUI certificate management beyond the Windows setup helper, numbered-profile renaming, and multi-hop chaining are not planned.

## Dependency policy

quic-go and connect-ip-go versions are pinned deliberately. Their APIs and release schedules do not always move together. Dependency upgrades require end-to-end testing across the affected clients and server before adoption; historical upgrade tasks are not future release commitments.

## Measurements

MTU observations from the network paths that were tested are in [benchmarks](benchmarks/). They describe those paths, not every deployment.
