<p align="center"><b>English</b> · <a href="README.fr.md">Français</a> · <a href="README.es.md">Español</a></p>

# Relais

**A self-hosted hub and a small agent for a Raspberry Pi box, letting a remote technician reach the equipment at a client site (serial console, SSH/Telnet, network) through a box installed on site.**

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
  │  (Raspberry Pi)  │──── Ethernet  ──► client network
  └──────────────────┘
```

The wire protocol between agent and hub is documented in [`docs/protocole-agent.md`](docs/protocole-agent.md).

## Features

What is shipped today (hub 0.6.1, agent 0.6.1):

### Hub

| Area | Description |
|---|---|
| **Fleet** | List of boxes with online state, site, active network profile, detected addresses and gateway; per-box page with the tunnel state and a “ready to ship” check that lists what is missing; revocation of a box |
| **Pairing** | One-time code created in the hub (valid 24 h); the box receives its tunnel address and WireGuard configuration |
| **WireGuard tunnel** | Served inside the hub process (one published UDP port, no privilege, no kernel module on the host). Tunnel network proposed without overlapping the host's networks, changeable later with boxes renumbered one by one. If UDP is blocked, the box falls back to the public URL and retries the tunnel every 5 minutes |
| **Serial consoles in the browser** | Terminal (xterm.js) on any USB serial adapter of a box; stable port IDs (`console1`…) that follow the adapter, not the USB socket; speed detected by the box. Opening a terminal asks for a recent second factor |
| **Remote work** | Box shell in the browser (dedicated `relais-shell` account), `ssh -J` jump through the hub (port 2222), tools started from the box page (ping, traceroute, DNS, scan, capture; captures kept encrypted). Everything also works over the HTTPS fallback link. Shell and jump are closed as soon as a right is lost |
| **Session recording** | Every console session is recorded, encrypted, listed and replayable in the browser, including sessions opened on the box itself |
| **Network profiles** | Site templates and per-box profiles: several addresses per interface, VLANs, routes, gateway, DNS, MTU, speed and duplex. Activated from the hub with automatic rollback; profile planned for arrival on site |
| **Box settings** | Time zone, NTP, fallback DNS, management Wi‑Fi, SSH password login and access to the local web page from the client network; pushed to the boxes and applied there, with the applied state shown per box. New Wi‑Fi password for the whole fleet in one click |
| **Two-factor authentication** | Mandatory for every account: TOTP apps and passkeys (several per account), backup codes, passkey-only sign-in. Re-check every 15 minutes, per browser tab, before a terminal and sensitive actions. Reset by an admin or with `relais-hub reset-2fa` |
| **Accounts and invitations** | `admin` and `technicien` roles; new users invited by a single-use link (72 h), sent by e-mail; language on the profile |
| **SSH keys** | Public keys on the user profile, distributed to the boxes of the sites the user can see; removed within a minute when the user loses access |
| **Sites and access** | Boxes grouped by client site; technician accounts restricted to some sites, or all of them |
| **Technician identifier and PIN** | Each technician has a short identifier and a personal PIN (drawn at random, or chosen); boxes receive the list of technicians allowed on their site |
| **Notifications** | SMTP e-mail and webhooks (Discord, Slack, HMAC-signed JSON), with a test button, a persistent queue and retries; each user picks their events, including a profile rollback and an SSH login on a box |
| **File library** | Folders and files (firmware, configs…), encrypted at rest, streamed on upload, drag and drop; one folder per site, reachable from the site page, with the site's access rights |
| **Files to the equipment** | A library file is prepared on a box for a chosen window; the box downloads it through the tunnel, checks SHA-512 and MD5, and serves it to the equipment over TFTP (port 69, with an upload folder) and HTTP (port 8069, read-only) |
| **Script and configuration sources** | Public or private GitHub repositories (read-only token) and HTTPS `tar.gz` archives, synced on demand and periodically; shown read-only in the script catalogue and the library, with “copy to my library”. The official Relais source is declared by default |
| **Script catalogue** | Import of scripts with a manifest, versioned and stored encrypted; signed with Ed25519 by a publishing key (created by the hub and encrypted by its master key, publication by an admin after 2FA confirmation, or offline with `relais-sign`), then published to the whole fleet or a selection of boxes |
| **Executions** | A script is started on a box through a form generated from its manifest; live progress by steps, output kept with secrets masked, cancellation, history; results stored in the library or the site folder |
| **Credential vault** | Equipment credentials, global or per site, encrypted, picked at launch; sent to the box in memory only, never displayed |
| **Equipment** | Cisco IOS and IOS-XE equipment behind the consoles and on the site network, known by serial number; read by scripts (interfaces, VLANs, neighbours, storage), read again on demand or automatically; discovered hosts listed as “to identify”, manual addition restricted to the admin and the site's technician, after re-authentication. See [`docs/equipements.md`](docs/equipements.md) |
| **Configurations** | Collected by a script or uploaded over TFTP by the equipment, attached to the equipment, versioned and encrypted; compared with secrets masked, shown in clear after re-authentication, with the display logged |
| **Prepared operations** | Assisted IOS upgrade, prepared by a technician (image checked as compatible and fitting) and started by the client with one button on the box, credentials leaving the hub only at start; storage inventory of a piece of equipment, with removal of inactive files. They need agent 0.6.0: an older agent is flagged “to update” |
| **Agent updates** | Version picked from the published Releases, or an uploaded package, checked then signed; staged rollout (`auto`) or box by box (`manuel`). An agent older than 0.5.0 is left out and flagged on its page |
| **Backup and restore** | Complete, self-contained ZIP archive of the hub (database, library, recordings, sources), scheduled with retention, downloadable (optionally AES-256 sealed), `relais-hub backup`, `backups` and `restore`; the master key is never in it |
| **Languages** | Interface in French, English and Spanish, chosen on the profile; before sign-in, the browser's language |
| **Audit log** | Sign-ins, pairings, technician mode, SSH logins on boxes, profile and settings changes, administrative actions |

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
| **Operations and TFTP uploads** | Operation prepared on the hub, started on site; while it runs, the box accepts no other action. Files written by the equipment over TFTP are uploaded to the hub, and kept while it is unreachable |
| **Label** | Printable PDF: box name, Wi‑Fi name and password, Wi‑Fi QR code, address, certificate fingerprint |
| **Revocation** | A revoked box renames its identity and hub data (nothing is deleted), goes back to its installation settings and can be paired again from the web page, the menu or the command line |
| **Scripts** | Signed scripts checked against the box's trusted key (first key received, then a signed rotation or one accepted on site); run under the `relais-script` account, without root or direct access to the serial port; helper library in shell and Python (console, SSH, telnet, file upload); started from the web page or the SSH menu, offline included; unsigned local scripts for technicians |
| **Agent updates** | Package received from the hub, signature checked again as root, installed, then automatic rollback to the previous version if the new one does not start |

The box is described for technicians in [`docs/boitier.md`](docs/boitier.md) (French).

## Installation

### Hub (Docker)

Requirements: Docker with Compose v2, a domain name served over HTTPS by a reverse proxy (Traefik, Caddy, nginx…) that reaches port 8470 of the container, and one UDP port (51820) open towards the host for the tunnel.

```sh
mkdir relais && cd relais
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-0.6.1/docker-compose.yml
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-0.6.1/.env.example
cp .env.example .env && chmod 600 .env
echo "RELAIS_MASTER_KEY=$(openssl rand -base64 32)" >> .env
# edit .env: RELAIS_PUBLIC_URL, RELAIS_WG_ENDPOINT, RELAIS_AGENT_URL
docker compose up -d
docker compose logs relais-hub | grep "jeton d'installation" | tail -n 1
```

Then open `https://relais.example.com/setup`, paste the setup token and follow the wizard: first administrator, second factor, tunnel network, management Wi-Fi. The image `ghcr.io/ops-lorva/relais-hub` is public.

**Back up the master key outside the server.** Without it, the library, the recordings, the scripts and the settings secrets can no longer be read.

Full procedure, reverse proxy notes, updates, backups: [`INSTALL.md`](INSTALL.md) (French).

### Agent (on the box)

On a Debian 13 or Raspberry Pi OS 13 box, as root, with a pairing code created in the hub (Boxes, Add):

```sh
curl -fsSL https://raw.githubusercontent.com/Ops-Lorva/relais/agent-0.6.1/deploy/install.sh \
  | sudo sh -s -- --version 0.6.1 --hub https://relais.example.com --code XXXX-XXXX
```

The script adds Relais's signed APT repository (`https://ops-lorva.github.io/relais/apt/`, suite `stable`; the signing key is checked against a fingerprint fixed in the script) and installs the `relais-agent` package from it with its dependencies (NetworkManager, nftables, wireguard-tools, tshark, nmap, OpenSSH…). It asks for the host name, time zone, SSH password login and access to the web page from the client network, draws the management Wi‑Fi and the `tech` password, writes the certificate and the label (`/root/relais-etiquette.pdf`), pairs the box and starts the service. The Wi‑Fi and `tech` passwords are shown once, at the end: write them down. Run it again to update; an agent 0.2 installation is taken over without losing its pairing. To keep the code out of `ps`, pass it in `RELAIS_PAIRING_CODE` instead of `--code`. Non-interactive options, troubleshooting: [`docs/agent-installation.md`](docs/agent-installation.md) (French).

## Configuration

The hub reads its configuration from the environment (`.env` with Docker Compose).

| Variable | Default | Description |
|---|---|---|
| `RELAIS_MASTER_KEY` | — | Master key, 32 bytes in base64. Required, unless `RELAIS_MASTER_KEY_FILE` is set |
| `RELAIS_MASTER_KEY_FILE` | — | File holding the master key (Docker secret). Do not set both |
| `RELAIS_PUBLIC_URL` | scheme and host of `RELAIS_AGENT_URL` if `https` | Public URL of the hub. Required behind a proxy: invitation and notification links are built on it |
| `RELAIS_WEBAUTHN_RP_ID` | host of `RELAIS_PUBLIC_URL` | Passkey identifier (domain name). Empty: passkeys disabled |
| `RELAIS_WG_ENDPOINT` | empty | Public `host:port` UDP of the tunnel, as boxes reach it (direct DNS, no HTTP proxy or CDN). Empty: tunnel disabled, boxes use `RELAIS_AGENT_URL` |
| `RELAIS_WG_PORT` | `51820` | UDP port of the tunnel inside the container |
| `RELAIS_HOST_NETWORKS` | empty | Networks of the host (CIDR, comma-separated), so that the proposed tunnel network does not overlap them |
| `RELAIS_AGENT_URL` | `http://relais-hub:8444/agent/v1` | Fallback URL given to the boxes, used when the tunnel does not come up; behind a proxy, `https://<hub>/agent/v1` |
| `RELAIS_TRUSTED_PROXIES` | empty | CIDRs or addresses of trusted reverse proxies, comma-separated. `X-Forwarded-For` is only read from them, taking the rightmost address that is not a trusted proxy. Empty: the header is ignored |
| `RELAIS_COOKIE_SECURE` | `true` | Session cookies over HTTPS only. Set `false` only for a plain-HTTP trial |
| `RELAIS_LISTEN` | `:8470` | Listen address of the web interface and the pairing API |
| `RELAIS_AGENT_LISTEN` | `:8444` | Listen address of the agents, inside the tunnel; never published |
| `RELAIS_DATA_DIR` | `/data` | Data directory (database, encrypted files) |
| `RELAIS_BACKUP_DIR` | `/backup` | Backup archives (own volume); the master key is never in them. Restore with `relais-hub restore`, see [`INSTALL.md`](INSTALL.md) |
| `RELAIS_MAX_UPLOAD` | `4294967296` | Largest library upload, in bytes |
| `TZ` | `Europe/Paris` | Time zone used to display times |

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
- Two-factor authentication is mandatory; opening a terminal, downloading a backup and other sensitive actions ask for a recent second factor.
- Technician PINs are never stored in clear: boxes only receive a per-user salted argon2id hash, and limit attempts per identifier and per box.
- Sign-in, setup and pairing are rate-limited per client address (per /64 in IPv6). Behind a reverse proxy, set `RELAIS_TRUSTED_PROXIES`, otherwise every client shares the proxy's counter.
- On the box, the firewall accepts everything from the management Wi‑Fi, only SSH, TFTP, file HTTP and (if enabled) the web page from private addresses on the client network, nothing from public addresses, and never forwards between interfaces.
- SSH logins on a box use the shared `tech` account and are reported to the hub anonymously, as “tech (SSH)”; only technician mode (identifier and PIN) names the person.
- The box only makes outbound connections; agents authenticate with a per-box token issued at pairing, and through the tunnel the hub also checks that the source address is that box's. A revoked box loses its token and its WireGuard peer at once.

To report a vulnerability, see [`SECURITY.md`](SECURITY.md). Please do not open a public issue.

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
2. **Script execution** (shipped in 0.5.0): signed scripts run on the box from the hub, the web page or the menu, generated forms, credential vault, choice of where the report goes (library or site folder), agent updates driven by the hub. Design: [`docs/scripts.md`](docs/scripts.md) and [`docs/signature.md`](docs/signature.md) (French).
3. **Equipment and IOS** (shipped in 0.6.0): equipment tracked by serial number, configuration history and comparison, prepared operations, assisted IOS upgrade.
4. **v1**: public documentation, security audit, published official catalogue, release `1.0.0`.

## License

MIT, see [`LICENSE`](LICENSE).
