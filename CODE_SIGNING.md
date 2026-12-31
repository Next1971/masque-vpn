# Code signing policy

Free code signing provided by [SignPath.io](https://signpath.io), certificate by [SignPath Foundation](https://signpath.org).

Status: signing is not active yet; the application to SignPath Foundation is pending. Until it is approved, the Windows MSI is not Authenticode-signed.

## What is signed

Windows binaries built from this repository by GitHub Actions: `masque-svc.exe`, `masque-gui.exe`, `vpn-client.exe`, `masque-setup.exe` and `masque.msi`. Third-party files (`wintun.dll`) are not re-signed. Android, iOS and Linux artifacts are not covered by this policy.

## How signing works

- Signed files are built only by GitHub Actions from a release tag of this repository.
- The workflow uploads the unsigned artifacts; SignPath fetches them from that run and verifies the origin.
- Every signing request requires manual approval by the approver.
- Releases also carry `SHA256SUMS` and GitHub build provenance attestations.

## Team roles

- Author, reviewer and signing approver: [Next1971](https://github.com/Next1971) (sole maintainer).
- Multi-factor authentication is enabled for the GitHub and SignPath accounts.

## Privacy

The Windows client connects only to the server configured in the user's profile. The server name is resolved over DNS-over-HTTPS (the system resolver is the fallback). The project does not include telemetry.

## Reporting

Report a suspicious build via the [security policy](SECURITY.md).
