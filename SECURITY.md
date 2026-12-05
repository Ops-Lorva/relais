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

**Technician PIN.** A new PIN has 8 to 12 digits (an older, shorter PIN still works; the account is asked to change it and admins see it in the user list). The hub hashes it with argon2id (19 MiB, 2 passes; kept at that level so a Raspberry Pi checks a PIN in about a second) and, for agents 0.8.0 and later, sends each box its own verifier: HMAC-SHA256 of that hash under a key specific to the box, the key kept beside the list in a separate file, never in `techniciens.json`. What this protects: a copied `techniciens.json` alone allows no PIN search, and the verifiers of one box are worthless on another; the hash common to the fleet no longer leaves the hub. What it does not protect: a thief holding the whole SD card has the box key too, and can search the PIN offline at the argon2 cost (8 digits: 10⁸ candidates); a PIN found that way opens technician mode on every box of that technician's sites. After a box is lost, revoke it and have its technicians draw a new PIN. Agents 0.7.x keep receiving the common hash until they are updated.

**Management Wi‑Fi.** Once paired, every box broadcasts the management Wi‑Fi defined on the hub: the same network name and passphrase for the whole fleet (owner's choice). Whoever knows it, or reads it from a stolen box, joins the management Wi‑Fi of any box; there he reaches that box only (nothing is forwarded to the client network): the local page in client mode (status lights, network profiles prepared by the hub, prepared operation with its Start button, read-only settings), while technician mode asks for a PIN and SSH for a key. An admin draws a new passphrase in one click on the hub; the Wi‑Fi can be turned off from the hub, for the fleet or one box.

## Behind a reverse proxy

Set `RELAIS_TRUSTED_PROXIES` to the network of the reverse proxy (see `INSTALL.md`, section 5). Without it, every request seems to come from the proxy: the rate limits on sign-in, second factor, elevation and pairing are shared by all clients (one client, or an attacker, locks everyone out), and the audit log and notifications record the proxy address instead of the client's. Only list proxies you control: `X-Forwarded-For` is trusted from them.

## Scope

In scope: the hub (`relais-hub`, image `ghcr.io/ops-lorva/relais-hub`), the agent (`relais-agent`), the pairing and agent protocol, and the configuration files shipped in this repository (`docker-compose.yml`, `.env.example`, `deploy/`).

Out of scope: vulnerabilities of the reverse proxy, the host or Docker themselves, and deployments that ignore `INSTALL.md` (hub exposed without TLS, `RELAIS_COOKIE_SECURE=false` in production, untrusted networks in `RELAIS_TRUSTED_PROXIES`).
