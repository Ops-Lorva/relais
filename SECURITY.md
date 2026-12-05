# Security policy

## Reporting a vulnerability

Please **do not open a public issue** for a security problem.

Report it privately through GitHub: on the repository page, **Security** tab, then **Report a vulnerability**. Include the affected component (hub or agent), the version (`relais-hub version` / `relais-agent version`), the steps to reproduce and the impact you observed.

You will get an acknowledgement, and a fix or a decision will be published in a release (`hub-X.Y.Z` or `agent-X.Y.Z`) once the issue is understood. Please give us reasonable time before any public disclosure.

## Supported versions

Only the latest `hub-X.Y.Z` and `agent-X.Y.Z` releases receive security fixes.

## Trust model

**An admin account on the hub holds root on every box.** This is the design, not a flaw: the hub pushes the SSH keys of its users to the boxes, opens the SSH jump to them, and the `tech` account on a box is root through `sudo`. A technician holds root on the boxes of the sites they are allowed on. Whoever takes the hub, or an admin account on it, takes the fleet.

What the master key, offline signing, box trust, the per-box PIN verifier and the management Wi‑Fi protect, and what they do not (a box stolen with its SD card, the Wi‑Fi passphrase common to the fleet); the ports exposed by the hub and the box; what the agent relays at the client; what to do after a stolen box or a compromised account: [`docs/en/security.md`](docs/en/security.md) ([français](docs/fr/security.md)).

## Scope

In scope: the hub (`relais-hub`, image `ghcr.io/ops-lorva/relais-hub`), the agent (`relais-agent`), `relais-sign`, the pairing and agent protocol, and the configuration files shipped in this repository (`docker-compose.yml`, `.env.example`, `deploy/`).

Out of scope: vulnerabilities of the reverse proxy, the host or Docker themselves, and deployments that ignore [`docs/en/hub-install.md`](docs/en/hub-install.md) (hub exposed without TLS, `RELAIS_COOKIE_SECURE=false` in production, untrusted networks in `RELAIS_TRUSTED_PROXIES`).
