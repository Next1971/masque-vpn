# v2.4.1 — 30 December 2026

GitHub **Latest**. Same content as [v2.4.0](https://github.com/Next1971/masque-vpn/releases/tag/v2.4.0) with a dependency update; install it over v2.4.0 or any earlier client.

**iOS 2.4.1 is on [TestFlight](https://testflight.apple.com/join/x52N41V1).** No IPA in this drop.

## Security

- `github.com/klauspost/compress` 1.17.4 → 1.21.0 and `github.com/andybalholm/brotli` 1.0.6 → 1.3.0. Both came in with uTLS in v2.4.0 and had open Dependabot alerts: a panic on malformed zstd and brotli input. The client advertises brotli certificate compression, so a server, or whoever answers in its place before the certificate is verified, could reach that decoder and crash the client process. Not a code execution or an information leak.

## Files

- **Server:** `vpn-server-linux-amd64`, `vpn-server-linux-arm64`, `install.sh`, `gen-config.sh`, `letsencrypt-roots.pem`. An existing installation takes the new binary in place; do not run `install.sh` on it.
- **Docker:** sources in `masque-docker-2.4.1.zip`, image tag `masque-vpn-server:2.4.1`. No image tarball.
- **Android:** `masque-phone-2.4.1.apk`, `masque-tv-2.4.1.apk` (`versionCode` 33).
- **Windows:** `masque-2.4.1.msi`; the MSI replaces the previous service automatically. Not Authenticode-signed.
- **Helper:** `masque-setup.exe`.

What v2.4.0 added is described in its [release notes](https://github.com/Next1971/masque-vpn/releases/tag/v2.4.0).
