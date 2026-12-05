# Security policy

## Reporting a vulnerability

Please **do not open a public issue** for a security problem.

Report it privately through GitHub: on the repository page, **Security** tab, then **Report a vulnerability**. Include the affected component (hub or agent), the version (`relais-hub version` / `relais-agent version`), the steps to reproduce and the impact you observed.

You will get an acknowledgement, and a fix or a decision will be published in a release (`hub-X.Y.Z` or `agent-X.Y.Z`) once the issue is understood. Please give us reasonable time before any public disclosure.

## Supported versions

Only the latest `hub-X.Y.Z` and `agent-X.Y.Z` releases receive security fixes.

## Trust model

**An admin account on the hub holds root on every box.** This is the design, not a flaw: the hub pushes the SSH keys of its users to the boxes, opens the SSH jump to them, and the `tech` account on a box is root through `sudo`. A technician holds root on the boxes of the sites he is allowed on (his SSH key is pushed there). Whoever takes the hub, or an admin account on it, takes the fleet.

What the offline signature (`docs/signature.md`) protects: scripts and agent packages. With an offline publishing key, a compromised hub cannot make the boxes run a script or install an agent version it wrote itself. What it does not protect: everything the hub does by design (SSH keys, jump, launching already signed scripts with its own parameters, offering an already signed newer agent version). With the default key held by the hub, whoever holds the hub and its master key signs what he wants.

Protect the hub accordingly:

- second factor for every account (passkey or TOTP), elevation for sensitive actions, few admin accounts;
- the hub behind a TLS reverse proxy, `RELAIS_TRUSTED_PROXIES` set (below);
- backups kept off the server; the master key (`RELAIS_MASTER_KEY`) kept outside the server and outside the backups (password vault): with the database it reads every stored secret;
- for a fleet that must survive a hub compromise for scripts and packages, an offline publishing key (`relais-sign`).

**Management Wi‑Fi.** Once paired, every box broadcasts the management Wi‑Fi defined on the hub: the same network name and passphrase for the whole fleet (owner's choice). Whoever knows it, or reads it from a stolen box, joins the management Wi‑Fi of any box; there he reaches that box only (nothing is forwarded to the client network): the local page in client mode (status lights, network profiles prepared by the hub, prepared operation with its Start button, read-only settings), while technician mode asks for a PIN and SSH for a key. An admin draws a new passphrase in one click on the hub; the Wi‑Fi can be turned off from the hub, for the fleet or one box.

## Behind a reverse proxy

Set `RELAIS_TRUSTED_PROXIES` to the network of the reverse proxy (see `INSTALL.md`, section 5). Without it, every request seems to come from the proxy: the rate limits on sign-in, second factor, elevation and pairing are shared by all clients (one client, or an attacker, locks everyone out), and the audit log and notifications record the proxy address instead of the client's. Only list proxies you control: `X-Forwarded-For` is trusted from them.

## Scope

In scope: the hub (`relais-hub`, image `ghcr.io/ops-lorva/relais-hub`), the agent (`relais-agent`), the pairing and agent protocol, and the configuration files shipped in this repository (`docker-compose.yml`, `.env.example`, `deploy/`).

Out of scope: vulnerabilities of the reverse proxy, the host or Docker themselves, and deployments that ignore `INSTALL.md` (hub exposed without TLS, `RELAIS_COOKIE_SECURE=false` in production, untrusted networks in `RELAIS_TRUSTED_PROXIES`).
