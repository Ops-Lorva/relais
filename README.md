<p align="center"><b>English</b> · <a href="README.fr.md">Français</a> · <a href="README.es.md">Español</a></p>

# Relais

**A self-hosted hub and a small agent for a Debian box, letting a remote technician reach the equipment at a client site (serial console, SSH/Telnet, network) through a box installed on site.**

A Relais box is installed on site, by anyone, plugged into the client's network and into the serial console ports of their switches and routers. It calls home to your hub. From a browser, your technicians work remotely: they open those consoles, keeps a record of every session, and shares the files and scripts they need — without a VPN into the client's network and without opening any inbound port there.

---

## How it works

Relais comes in two pieces:

| | Role |
|---|---|
| **The hub** (`relais-hub`) | A Docker container on a server you control. Web interface, accounts, sites, file library, script catalogue, session recordings. Everything it stores is encrypted with a master key you provide. |
| **The agent** (`relais-agent`) | A Debian package (arm64, armhf, amd64) on the box. It pairs with the hub once, then keeps an outbound WireGuard tunnel to the hub, relays the USB serial consoles plugged into it and serves prepared files to the equipment. On site, it offers a management Wi‑Fi, a local web page and an SSH menu. |

**The box always calls the hub, never the other way round.** Nothing is opened inbound on the client's network.

```
   Technician (browser)
          │  HTTPS
          ▼
  ┌──────────────────┐      reverse proxy (TLS)
  │    relais-hub    │◄──── :8470  web interface, /api/v1/pairing, /agent/v1
  │  (Docker, SQLite,│
  │  encrypted data, │◄──── :51820/udp  WireGuard, served by the hub process
  │  WireGuard)      │
  └──────────────────┘
          ▲
          │  WireGuard tunnel opened by the box (outbound only);
          │  WebSocket over the public URL as a fallback
  ┌───────┴──────────┐   client site
  │   relais-agent   │──── USB serial ──► switch / router console ports
  │  (Debian box)    │──── Ethernet  ──► client network
  └──────────────────┘
```

The wire protocol between agent and hub is documented in [`docs/protocole-agent.md`](docs/protocole-agent.md).

## Features

What is shipped today (hub 1.0.0, agent 1.0.0). The hub is an access point for remote maintenance through a box: it keeps no inventory of the client's equipment. The interface has five sections (Devices, Sites, Scripts, Library, Activity), plus Settings and My account.

### Hub

| Area | Description |
|---|---|
| **Boxes** | List of boxes with online state, site, consoles, client side and agent version, filters (online, offline, to update) and site filter, side panel; per-box page with tabs Overview, Terminal, Scripts, Tools, Network and History, the tunnel state and a “ready to ship” check that lists what is missing; revocation of a box |
| **Pairing** | One-time code created in the hub (valid 24 h); the box receives its tunnel address and WireGuard configuration |
| **WireGuard tunnel** | Served inside the hub process (one published UDP port, no privilege, no kernel module on the host). Tunnel network proposed without overlapping the host's networks, changeable later with boxes renumbered one by one. If UDP is blocked, the box falls back to the public URL and retries the tunnel every 5 minutes |
| **Terminal** | One terminal per box, in the browser, on a serial console, the box shell or a declared SSH address. Stable port IDs (`console1`…) that follow the adapter, not the USB socket; speed detected by the box; host name read on the equipment prompt, renamable, never overwritten. SSH from the hub through the box (agent 0.7.0): host key trusted on first use, a changed key refused until an admin accepts it, older algorithms of old network equipment tolerated as a last resort and logged. From the terminal: Save the configuration, Update IOS, Run a script. Opening a terminal asks for a recent second factor. See [`docs/en/box-usage.md`](docs/en/box-usage.md) |
| **Remote work** | Box shell in the browser (dedicated `relais-shell` account), `ssh -J` jump through the hub (port 2222), tools started from the box page (ping, traceroute, DNS, scan, capture; captures kept encrypted). Everything also works over the HTTPS fallback link. Shell and jump are closed as soon as a right is lost |
| **Session recording** | Every console session is recorded, encrypted, listed and replayable in the browser, including sessions opened on the box itself |
| **Network profiles** | Site templates and per-box profiles: several addresses per interface, VLANs, routes, gateway, DNS, MTU, speed and duplex. Activated from the hub with automatic rollback; profile planned for arrival on site |
| **Box settings** | Time zone, NTP, fallback DNS, management Wi‑Fi, SSH password login and access to the local web page from the client network; pushed to the boxes and applied there, with the applied state shown per box. New Wi‑Fi password for the whole fleet in one click |
| **Two-factor authentication** | Mandatory for every account: TOTP apps and passkeys (several per account), backup codes, passkey-only sign-in. Re-check every 15 minutes, per browser tab, before a terminal and sensitive actions. Reset by an admin or with `relais-hub reset-2fa` |
| **Accounts and invitations** | `admin` and `technicien` roles; new users invited by a single-use link (72 h), sent by e-mail, in the language of the admin who invites them; each user picks their language in My account |
| **SSH keys** | Public keys in My account, distributed to the boxes of the sites the user can see; removed within a minute when the user loses access |
| **Sites and access** | Boxes grouped by client site; site page with tabs Overview, Files, Network profiles, Credentials and Access. A default site, created at installation, holds the boxes not yet at a client: renamable, never deleted. Technician accounts restricted to some sites, directly or through site groups, or open to all; a lost right closes terminals and jumps at once |
| **Technician identifier and PIN** | Each technician has a short identifier and a personal PIN of 8 to 12 digits (drawn at random with 8, or chosen); boxes receive the list of technicians allowed on their site |
| **Notifications** | SMTP e-mail and webhooks (two chat formats, or HMAC-signed JSON), with a test button, a persistent queue and retries; each user picks their events, including a profile rollback and an SSH login on a box |
| **File library** | Folders and files (firmware, images…), encrypted at rest, streamed on upload, drag and drop. Each site's files live in its site page (Files tab), walled off from other sites: the library shows no site folder, and a site file only goes to a box of that site |
| **Files to the equipment** | A library file is prepared on a box for a chosen window; the box downloads it through the tunnel, checks SHA-512 and MD5, and serves it to the equipment over TFTP (port 69; uploads from the equipment only during an action that expects them) and HTTP (port 8069, read-only) |
| **Script and configuration sources** | Public or private GitHub repositories (read-only token) and HTTPS `tar.gz` archives, synced on demand and periodically; shown read-only in the script catalogue and under Scripts › Files, with “copy to my library”. The official Relais source is declared by default |
| **Script catalogue** | Import of scripts with a manifest, versioned and stored encrypted; signed with Ed25519 by a publishing key (created by the hub and encrypted by its master key, publication by an admin after 2FA confirmation, or offline with `relais-sign`), then published to the whole fleet or a selection of boxes |
| **Executions** | A script is started on a box through a form generated from its manifest; live progress by steps, output kept with secrets masked, cancellation, history; results stored in the library or the site folder |
| **Credential vault** | Equipment credentials, per site only, managed in the site page by admins; encrypted, picked at launch, sent to the box in memory only. Anyone who sees the site can display the values on demand (under elevation, logged, hidden again after 30 s); they are never in a page. A vault credential only goes to a declared connection |
| **Connections** | Consoles of a box and SSH addresses declared by an admin (private IPv4 only), with the host name read on the prompt and a chosen name; the only targets of a vault credential |
| **Saved configurations** | Files named after the host name and the date (`sw-01_2026-12-05_1430.cfg`, running and startup) in the site's Files, “Configurations” folder; sensitive: download, sending to a box, upload and move ask for an identity confirmation and are logged |
| **Prepared operations** | Assisted IOS upgrade on a connection, prepared by a technician and started by the client with one button on the box, credentials leaving the hub only at start; compatibility and space checked by the script on the equipment at start. They need agent 0.6.0: an older agent is flagged “to update” |
| **Agent updates** | Version picked from the published Releases, or an uploaded package, checked then signed; staged rollout (`auto`) or box by box (`manuel`). An agent older than 0.5.0 is left out and flagged on its page |
| **Backup and restore** | Complete, self-contained ZIP archive of the hub (database, library, recordings, sources), scheduled by rhythm, time, day or cron expression (names and aliases accepted) in the hub time zone, 7 archives kept by default, archive names in UTC; downloadable (optionally AES-256 sealed), `relais-hub backup`, `backups` and `restore`; the master key is never in it |
| **Languages** | Interface in French, English and Spanish, chosen in My account; before sign-in, the browser's language |
| **Audit log** | In Activity, with session recordings: sign-ins, pairings, technician mode, SSH logins on boxes, downloads of sensitive files, profile and settings changes, administrative actions |

### Box

| Area | Description |
|---|---|
| **Package and installation** | `relais-agent` Debian package (arm64, armhf, amd64) and `install.sh`: package from the signed APT repository, local settings before attachment, secrets drawn once, pairing. Security updates of Debian only, applied automatically |
| **System settings applied** | Firewall (`nftables`), SSH password login, time zone and NTP, applied by a single-use root helper that re-validates every request; the agent itself is not root |
| **Management Wi‑Fi** | WPA2 access point on `wlan0` (`10.42.0.1`, DHCP for clients); the box's own Wi‑Fi before attachment, the hub's afterwards (then read-only on the box). Can be disabled from the hub, fleet-wide or for a single box; it comes back if the box is revoked. Nothing is forwarded from the Wi‑Fi to the client network |
| **Local web page** | Phone-first. Over HTTP on the management Wi‑Fi, over HTTPS on the client network (certificate fingerprint printed on the label). Client mode: status lights, prepared profiles; technician mode: identifier and PIN checked on the box |
| **SSH menu** | `tech` account, key-based login with the keys distributed by the hub; menu with network, console, files, capture, scan, hub and shell; `scp`/`sftp` pass through; it never locks the user in |
| **Network profiles on the box** | Edited and activated from the web page or the menu, turned into NetworkManager connections; back to the previous profile after 90 s without link or gateway, even across a reboot |
| **Shared console** | One console per port, shared between the hub, the web page and the menu, one keyboard holder at a time; local sessions recorded and uploaded to the hub |
| **Local tools** | Capture (`dumpcap`), scan (`nmap`, three profiles), ping, traceroute, DNS, with bounded duration, size and targets; CDP/LLDP neighbours heard on eth0 |
| **Files** | Exchange folder for technicians (web page, `scp`), TFTP uploads from the equipment, captures |
| **Operations and TFTP uploads** | Operation prepared on the hub, started on site; while it runs, the box accepts no other action. Files the equipment writes over TFTP during an action that expects them are uploaded to the hub, and kept while it is unreachable; outside an action, TFTP writes are refused |
| **Label** | Printable PDF: box name, Wi‑Fi name and password, Wi‑Fi QR code, address, certificate fingerprint |
| **Revocation** | A revoked box renames its identity and hub data (nothing is deleted), goes back to its installation settings and can be paired again from the web page, the menu or the command line |
| **Scripts** | Signed scripts checked against the box's trusted key (first key received, then a signed rotation or one accepted on site); run under the `relais-script` account, without root or direct access to the serial port; helper library in shell and Python (console, SSH, telnet, file upload); started from the web page or the SSH menu, offline included; unsigned local scripts for technicians |
| **Agent updates** | Package received from the hub, signature checked again as root, installed, then automatic rollback to the previous version if the new one does not start |

Full documentation, in English and French: [`docs/en/index.md`](docs/en/index.md). Using a box on site: [`docs/en/box-usage.md`](docs/en/box-usage.md).

## Installation

### Hub (Docker)

Requirements: Docker with Compose v2, a domain name served over HTTPS by a reverse proxy that reaches port 8470 of the container, and one UDP port (51820) open towards the host for the tunnel.

```sh
mkdir relais && cd relais
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.0.0/docker-compose.yml
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.0.0/.env.example
cp .env.example .env && chmod 600 .env
echo "RELAIS_MASTER_KEY=$(openssl rand -base64 32)" >> .env
# edit .env: RELAIS_PUBLIC_URL, RELAIS_WG_ENDPOINT, RELAIS_AGENT_URL
docker compose up -d
docker compose logs relais-hub | grep "jeton d'installation" | tail -n 1
```

Then open `https://relais.example.com/setup`, paste the setup token and follow the wizard: first administrator, second factor, tunnel network, management Wi-Fi. The image `ghcr.io/ops-lorva/relais-hub` is public.

**Back up the master key outside the server.** Without it, the library, the recordings, the scripts and the settings secrets can no longer be read.

Full procedure, reverse proxy, backups, restore, updates: [`docs/en/hub-install.md`](docs/en/hub-install.md).

### Agent (on the box)

On a Debian 13 or Raspberry Pi OS 13 box, as root, with a pairing code created in the hub (Boxes, Add):

```sh
curl -fsSL https://raw.githubusercontent.com/Ops-Lorva/relais/agent-1.0.0/deploy/install.sh \
  | sudo sh -s -- --version 1.0.0 --hub https://relais.example.com --code XXXX-XXXX
```

The script adds Relais's signed APT repository (`https://ops-lorva.github.io/relais/apt/`, suite `stable`; the signing key is checked against a fingerprint fixed in the script) and installs the `relais-agent` package from it with its dependencies (NetworkManager, nftables, wireguard-tools, tshark, nmap, OpenSSH…). It asks for the host name, time zone, SSH password login and access to the web page from the client network, draws the management Wi‑Fi and the `tech` password, writes the certificate and the label (`/root/relais-etiquette.pdf`), pairs the box and starts the service. The Wi‑Fi and `tech` passwords are shown once, at the end: write them down. Run it again to update; an agent 0.2 installation is taken over without losing its pairing. To keep the code out of `ps`, pass it in `RELAIS_PAIRING_CODE` instead of `--code`. Non-interactive options, workshop preparation, troubleshooting: [`docs/en/box-install.md`](docs/en/box-install.md).

## Configuration

The hub reads its configuration from the environment (`.env` with Docker Compose).

| Variable | Default | Description |
|---|---|---|
| `RELAIS_MASTER_KEY` | — | Master key, 32 bytes in base64. Required, unless `RELAIS_MASTER_KEY_FILE` is set |
| `RELAIS_MASTER_KEY_FILE` | — | File holding the master key (Docker secret). Do not set both |
| `RELAIS_PUBLIC_URL` | scheme and host of `RELAIS_AGENT_URL` if `https` | Public URL of the hub. Required behind a proxy: invitation and notification links and the box pairing command are built on it |
| `RELAIS_WEBAUTHN_RP_ID` | host of `RELAIS_PUBLIC_URL` | Passkey identifier (domain name). Empty: passkeys disabled |
| `RELAIS_WG_ENDPOINT` | empty | Public `host:port` UDP of the tunnel, as boxes reach it (direct DNS, no HTTP proxy or CDN). Empty: tunnel disabled, boxes use `RELAIS_AGENT_URL` |
| `RELAIS_WG_PORT` | `51820` | UDP port of the tunnel inside the container |
| `RELAIS_HOST_NETWORKS` | empty | Networks of the host (CIDR, comma-separated), so that the proposed tunnel network does not overlap them |
| `RELAIS_AGENT_URL` | `http://relais-hub:8444/agent/v1` | Fallback URL given to the boxes, used when the tunnel does not come up; behind a proxy, `https://<hub>/agent/v1`. Boxes never try an `http://` fallback URL unless paired with `--insecure-http` (test benches) |
| `RELAIS_TRUSTED_PROXIES` | empty | CIDRs or addresses of trusted reverse proxies, comma-separated. `X-Forwarded-For` is only read from them, taking the rightmost address that is not a trusted proxy. Empty: the header is ignored |
| `RELAIS_AGENT_APT_URL` | `https://ops-lorva.github.io/relais/apt` | HTTPS APT repository whose signed index (`InRelease`, then `Packages`) authenticates agent packages fetched from the GitHub Releases. Change it only to publish your own agent packages |
| `RELAIS_AGENT_APT_KEY_FILE` | official key, built in | File holding the armored public key of that repository |
| `RELAIS_COOKIE_SECURE` | `true` | Session cookies over HTTPS only. Set `false` only for a plain-HTTP trial |
| `RELAIS_LISTEN` | `:8470` | Listen address of the web interface and the pairing API |
| `RELAIS_AGENT_LISTEN` | `:8444` | Listen address of the agents, inside the tunnel; never published |
| `RELAIS_DATA_DIR` | `/data` | Data directory (database, encrypted files) |
| `RELAIS_BACKUP_DIR` | `/backup` | Backup archives (own volume); the master key is never in them. Restore with `relais-hub restore`, see [`docs/en/hub-install.md`](docs/en/hub-install.md) |
| `RELAIS_MAX_UPLOAD` | `4294967296` | Largest library upload, in bytes |
| `TZ` | `Europe/Paris` | Time zone of the container logs. Times shown in the interface follow the hub time zone, set in Settings › Devices (`Europe/Paris` by default) |

On the box, the agent reads `RELAIS_AGENT_STATE_DIR` (the systemd unit sets `/var/lib/relais`): where its identity, tunnel configuration, technician list, SSH keys, profiles, prepared files and received settings are kept. The values set by `install.sh` before attachment are in `/etc/relais/installation.json`.

## Versions

The hub and the agent are released separately, each with its own tag:

| Tag | Publishes |
|---|---|
| `hub-X.Y.Z` | Docker image `ghcr.io/ops-lorva/relais-hub:X.Y.Z` |
| `agent-X.Y.Z` | Agent binaries, `relais-agent_X.Y.Z_<arch>.deb` packages and `SHA256SUMS` in the GitHub Release |

The version printed by `relais-hub version` and `relais-agent version` comes from the tag, injected at build time (`-ldflags`). There is no `latest` image: pin the version in `docker-compose.yml`.

## Security

- All data stored by the hub (library, recordings, scripts, secrets of the settings) is encrypted with the master key.
- Passwords are hashed with argon2id; concurrent password checks are capped to keep memory bounded.
- Two-factor authentication is mandatory; opening a terminal, downloading a backup and other sensitive actions ask for a recent second factor. The identity confirmation token travels in a header or a form field, never in the address. Saved configurations are sensitive files: downloading, sending, uploading or moving them asks for that confirmation and is logged.
- Technician PINs (8 to 12 digits) are never stored in clear: each box receives a verifier keyed for that box only, and limits attempts per identifier and per client.
- Sign-in, setup and pairing are rate-limited per client address (per /64 in IPv6). Behind a reverse proxy, set `RELAIS_TRUSTED_PROXIES`, otherwise every client shares the proxy's counter.
- On the box, the firewall accepts everything from the management Wi‑Fi, only SSH, TFTP, file HTTP and (if enabled) the web page from private addresses on the client network, nothing from public addresses, and never forwards between interfaces.
- SSH logins on a box use the shared `tech` account and are reported to the hub anonymously, as “tech (SSH)”; only technician mode (identifier and PIN) names the person.
- The box only makes outbound connections; agents authenticate with a per-box token issued at pairing, and through the tunnel the hub also checks that the source address is that box's. A revoked box loses its token and its WireGuard peer at once.

Whoever holds an admin account on the hub holds the boxes as root: the trust model, what each mechanism protects and what it does not, is in [`docs/en/security.md`](docs/en/security.md). To report a vulnerability, see [`SECURITY.md`](SECURITY.md). Please do not open a public issue.

## Development

```sh
make test    # go vet and go test
make build   # bin/relais-hub
make image   # Docker image tagged with the hub version
make agent   # agent binaries and SHA256SUMS in bin/
```

`make` goes through `scripts/go`, which caps the machine at two concurrent compilations. Go 1.27 or later.

## Roadmap

Milestones:

1. **Remote work** (shipped in 0.4.0): box shell and local tools started from the hub, SSH jump through the hub to the box, terminals closed when a right is lost.
2. **Script execution** (shipped in 0.5.0): signed scripts run on the box from the hub, the web page or the menu, generated forms, credential vault, choice of where the report goes (library or site folder), agent updates driven by the hub. Documentation: [`docs/en/scripts.md`](docs/en/scripts.md) and [`docs/en/signing.md`](docs/en/signing.md).
3. **Equipment and IOS** (shipped in 0.6.0): equipment tracked by serial number, configuration history and comparison, prepared operations, assisted IOS upgrade.
4. **Back to access** (shipped in 0.7.0): no more inventory of the client's equipment, saved configurations as site files, maintenance actions from the terminal, SSH terminal to a declared address, credentials per site, site groups, scheduled hub backups, new navigation.
5. **v1** (shipped in 1.0.0): public documentation, security audit, published official catalogue.

## License

MIT, see [`LICENSE`](LICENSE).
