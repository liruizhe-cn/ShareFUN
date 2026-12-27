# Security Policy

## Supported Versions

| Version | Supported |
| ------- | --------- |
| 2.0.x   | Yes       |

## Reporting a Vulnerability

Please **do not** open a public GitHub issue for security vulnerabilities.

Instead, report vulnerabilities privately via **GitHub Security Advisories** ("Security" → "Advisories" → "Report a vulnerability") on this repository. Include:
- Affected component and version
- Reproduction steps or proof of concept
- Potential impact

We aim to acknowledge reports within 72 hours and provide a fix or mitigation plan promptly.

## Security Model & Boundaries

ShareFUN 2.0 is a self-hosted, single-binary file transfer service designed for high reliability and strict capability separation between Send, Receive (blind inbox), and Relay (split A/B) links.

- **Not End-to-End Encrypted (E2EE):** The server stores and serves files in plaintext so it can support resumable tus uploads, HTTP Range downloads, streaming ZIP archives, and server-side previews. Use disk encryption on the host if you require encryption at rest.
- **Not an Anonymity Network:** Guest links require no registration, email, or personal identity, but the server and reverse proxy still observe transport-layer IP addresses for rate limiting and abuse protection.
- **Keep Secrets Private:** Protect `<SHAREFUN_DATA_DIR>/meta/.setup-token` and `<SHAREFUN_DATA_DIR>/meta/.instance.key` (`0600`). Never expose the local preview mode to the public internet.
- **Always Use HTTPS in Production:** Deploy behind Caddy, Nginx, or another TLS-terminating reverse proxy, configure `SHAREFUN_PUBLIC_URL`, narrow `SHAREFUN_TRUSTED_PROXIES` to your actual proxy subnet, and enable TOTP 2FA on the owner account.
