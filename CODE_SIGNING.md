# Code signing

Status: the Windows binaries and `masque.msi` are not Authenticode-signed, so Windows may show an "unknown publisher" or SmartScreen warning. A free certificate from the SignPath Foundation was requested and declined for now because the project does not yet have enough public visibility. The project may reapply later.

## How to verify a download

- Each release carries `SHA256SUMS`; compare the hash of the file you downloaded with it.
- Release artifacts built by GitHub Actions carry GitHub build provenance attestations.
- Third-party files (`wintun.dll`) keep their upstream signature.

## Privacy

The Windows client connects only to the server configured in the user's profile. The server name is resolved over DNS-over-HTTPS (the system resolver is the fallback). The project does not include telemetry.

## Reporting

Report a suspicious build via the [security policy](SECURITY.md).
