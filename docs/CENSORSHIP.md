# Censorship resistance and limitations

This document describes how MASQUE VPN's transport interacts with known network
censorship mechanisms, and what it does not do.

## Summary

- The tunnel is standard HTTP/3 CONNECT-IP (RFC 9484) over QUIC, with HTTP/2
  over TCP as a fallback on the same port number.
- Since v2.3.0: the ClientHello can be encrypted with ECH, QUIC version 2 is
  tried first, there is no probe before the handshake, and the server can use
  a public certificate and show a website to visitors.
- Since v2.4.0: on TCP the TLS handshake has the shape of a desktop Chrome's,
  the server's name is resolved over DNS-over-HTTPS, the keepalive rhythm is
  drawn at random per connection, and the server can offer a whole port range.
- The project uses no custom obfuscation layer and no active attacks against
  censorship systems.
- One thing stays outside the transport's reach: a server address that is
  blocked outright cannot be reached by any protocol. Move the server to a
  fresh address then, or give it the port range.

## Background: QUIC SNI censorship

Research from GFW Report, published at USENIX Security 2025, shows that the
Great Firewall of China can decrypt QUIC Initial packets, read the server name
(SNI), and block connections to blacklisted domains regardless of the server
IP address. The paper also describes weaknesses in that system, including
limited handling of fragmented Client Hellos and of unusual flow patterns.

Paper and artifacts:
[Exposing and Circumventing SNI-based QUIC Censorship of the Great Firewall of China](https://gfw.report/publications/usenixsecurity25/en/).

Other networks may use different methods, such as IP or port blocking, UDP
throttling, or blocking all QUIC. These are not covered by that research.

## How MASQUE VPN is built

- **QUIC and HTTP/3** through `quic-go`. In the source tree the client offers
  QUIC version 2 first and starts a version 1 dial one second later.
- **CONNECT-IP** through `connect-ip-go`.
- **Mutual TLS** with a private CA. Every VPN session needs a valid client
  certificate. The server asks for it without naming the CA.
- **Encrypted Client Hello (ECH)**, in the source tree, when the profile
  carries the server's ECH config. On both transports the ClientHello is split
  in a half a middlebox can read and an encrypted half. The readable half
  shows the public name of the config and ordinary parameters (ALPN, key
  shares); the encrypted half holds the server name the handshake is really
  for. The config travels in the profile, not in DNS. The public name is
  always a domain of the server's own; the generator refuses Cloudflare's.
- **Transport selection** on Android, Android TV, and Windows: Automatic,
  UDP only, or TCP only. Automatic starts QUIC at once and adds TCP after
  1.2 seconds; the first handshake to finish wins.
- **Configurable MTU** (default 1340). Some paths drop larger UDP packets; see
  the [roadmap](ROADMAP.md) for one measured example.
- **Optional alternate port** and documented port redirects.
- **Optional public certificate and cover site**, in the source tree. The
  server can use a Let's Encrypt certificate, and every TCP request that is
  not a VPN session can be answered by a website on the same host.

The traffic is ordinary QUIC/HTTP/3 or HTTP/2 over TLS. That may make it harder
to distinguish by protocol alone than a dedicated VPN handshake, but this has
not been independently verified, and a network that blocks all QUIC or all
traffic to your VPS will block it.

## What the network sees

Measured on 4 December 2026 between a Windows PC and a server built from this
tree, with a packet capture on the server. This is one path and one build.

- The first datagram of a session is a QUIC version 2 packet carrying the
  ClientHello, padded to at least 1200 bytes (1350 in this capture). Nothing
  is sent before it: the probe datagrams that clients used to send from a
  fresh socket are gone.
- Without ECH the ClientHello is in clear: the server name, ALPN `h3` on UDP
  or `h2` on TCP, the key shares, and the rest.
- With ECH the readable half of the ClientHello carries the ECH extension,
  the public name as its one server name, ALPN, and the key shares. The
  encrypted half holds the real server name and the same parameters again.
- When the server rejects the config, the client sends a second ClientHello
  without ECH about 80 ms after the first one.
- On TCP the ClientHello is, since v2.4.0, the one of a desktop Chrome (the
  measurement below was made before that change, with a Go client's), with or
  without the ECH extension, and its first record comes in two TCP segments.
  On both transports the client certificate follows in the next flight,
  inside Handshake packets.

So ECH changes the fingerprint of the ClientHello and can show the network a
name other than the one in the server's certificate. With the default public
name, the server's own domain, it hides nothing that was not visible before,
and a client that falls back to plain TLS shows the same name in clear. What a
network makes of this is up to the network.

## What the server reveals

Be aware of these properties when choosing a deployment:

- The server certificate is signed by your private CA, not by a public one. A
  browser opening the TCP port sees a certificate warning, then an HTML page.
  An observer who probes the server can tell it is not an ordinary public
  website.
- UDP does not serve a website. Without a valid client certificate there is no
  VPN access.
- Your VPS IP address is visible to the network between you and the server.
  If that address is blocked, the tunnel will not connect.
- DNS inside the tunnel is visible to the VPS operator by design.

## Mitigations you can try

- Switch transport to TCP only, or leave it on Automatic, if UDP is throttled.
- Run the server on a different port, or enable the optional second port.
- Lower MTU (for example 1280) if UDP is slow or unstable on your path.
- Enable the port range (`MASQUE_HOP_PORTS`) so that the connection does not depend on one port, or use a fresh VPS address if the current one is blocked.


## Out of scope

MASQUE VPN does not:

- implement active attacks such as flooding, degradation, or other availability
  attacks on censorship equipment;
- use packet-level tricks that depend on bugs in a specific censor;
- provide anonymity. Traffic exits at your VPS, which you operate;
- provide domain fronting, traffic shaping to imitate a specific website, or
  multi-hop chaining.


## Reporting results

Reports of what works and what does not on specific networks are useful.
Please open an issue with the country or network type, transport (UDP/TCP),
port, MTU, client version, and server version. Do not include private keys,
profiles, or full IP addresses of other people.

## See also

- [Roadmap](ROADMAP.md)
- [Security policy](../SECURITY.md)
- [Server guide](../server/README.md)
