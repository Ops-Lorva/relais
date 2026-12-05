# Security policy

## Reporting a vulnerability

Please **do not open a public issue** for a security problem.

Report it privately through GitHub: on the repository page, **Security** tab, then **Report a vulnerability**. Include the affected component (hub or agent), the version (`relais-hub version` / `relais-agent version`), the steps to reproduce and the impact you observed.

You will get an acknowledgement, and a fix or a decision will be published in a release (`hub-X.Y.Z` or `agent-X.Y.Z`) once the issue is understood. Please give us reasonable time before any public disclosure.

## Supported versions

Only the latest `hub-X.Y.Z` and `agent-X.Y.Z` releases receive security fixes.

## Behind a reverse proxy

Set `RELAIS_TRUSTED_PROXIES` to the network of the reverse proxy (see `INSTALL.md`, section 5). Without it, every request seems to come from the proxy: the rate limits on sign-in, second factor, elevation and pairing are shared by all clients (one client, or an attacker, locks everyone out), and the audit log and notifications record the proxy address instead of the client's. Only list proxies you control: `X-Forwarded-For` is trusted from them.

## Scope

In scope: the hub (`relais-hub`, image `ghcr.io/ops-lorva/relais-hub`), the agent (`relais-agent`), the pairing and agent protocol, and the configuration files shipped in this repository (`docker-compose.yml`, `.env.example`, `deploy/`).

Out of scope: vulnerabilities of the reverse proxy, the host or Docker themselves, and deployments that ignore `INSTALL.md` (hub exposed without TLS, `RELAIS_COOKIE_SECURE=false` in production, untrusted networks in `RELAIS_TRUSTED_PROXIES`).
