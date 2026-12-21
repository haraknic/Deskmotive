# Security policy

## Supported versions

Only the latest release receives security fixes.

## Reporting a vulnerability

Please do not open a public issue for security problems. Use GitHub's private reporting instead: **Security → Report a vulnerability** on this repository. Include the version, your OS and steps to reproduce.

You can expect an acknowledgement within a week. Fixes ship as a patch release, with credit if you want it.

## Threat model

Deskmotive is designed for a trusted home or office LAN.

- Viewers must present the pairing code shown on the host. Five wrong codes lock that address out for a minute.
- The dashboard and its API only answer requests from the host itself, check the `Host` header against DNS rebinding, and require a custom header on state-changing requests against CSRF.
- Network traffic is encrypted with TLS using a self-signed certificate (Game mode video with DTLS-SRTP). This protects against eavesdropping. An attacker able to actively intercept the LAN could present another certificate; users can compare the fingerprint shown on the dashboard. `--no-tls` disables encryption.
