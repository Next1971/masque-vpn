# Security policy

## Project status

MASQUE VPN is a self-hosted VPN in active development. Report suspected vulnerabilities through the channel below. What the transport hides from the network, and what it does not, is described in the censorship note linked here.

For a high-level discussion of how the transport stack interacts with known QUIC/HTTP3 censorship mechanisms (including GFW QUIC SNI–based blocking), see [CENSORSHIP.md](docs/CENSORSHIP.md).

## Reporting a vulnerability

Please do not open a public GitHub issue for a suspected vulnerability, private key exposure, authentication bypass, traffic leak, or other security-sensitive report.

Use GitHub's private vulnerability reporting feature for this repository when available. If it is unavailable, contact the repository owner privately through the GitHub profile and include:

- A concise description of the issue
- Affected component and version/commit
- Reproduction steps or proof of concept
- Expected and observed behaviour
- Security impact and suggested mitigation, if known

Do not include live credentials, private keys, client profiles, or personal data.

## Security practices

- Keep all private keys, certificates, tokens, and production profiles out of Git.
- Verify release checksums when they are published.
- Rotate credentials immediately if they are exposed. On v1.5.1+, append the client certificate CN to `/opt/masque/blocked_cns` and restart `masque.service` (or use **Revoke certificate** in `masque-setup.exe`). That denylist is not a PKI CRL.
- Apply operating-system and dependency updates promptly.
- Test changes on a non-production server before deployment.
