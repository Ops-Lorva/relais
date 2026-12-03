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
| **The agent** (`relais-agent`) | A static Linux binary (arm64, armv7, amd64) on the box. It pairs with the hub once, then keeps an outbound WireGuard tunnel to the hub, relays the USB serial consoles plugged into it and serves prepared files to the equipment. |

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

What is shipped today (hub 0.2, agent 0.2):

| Area | Description |
|---|---|
| **Fleet** | List of boxes with online state, site, detected addresses, gateway and network profile; per-box page with the tunnel state; revocation of a box |
| **Pairing** | One-time code created in the hub (valid 24 h); the box receives its tunnel address and WireGuard configuration |
| **WireGuard tunnel** | Served inside the hub process (one published UDP port, no privilege, no kernel module on the host). Tunnel network proposed without overlapping the host's networks, changeable later with boxes renumbered one by one. If UDP is blocked, the box falls back to the public URL and retries the tunnel every 5 minutes |
| **Serial consoles in the browser** | Terminal (xterm.js) on any USB serial adapter of a box; stable port IDs (`console1`…) that follow the adapter, not the USB socket; 9600 baud 8N1. Opening a terminal asks for a recent second factor |
| **Session recording** | Every console session is recorded, encrypted, listed and replayable in the browser |
| **Two-factor authentication** | Mandatory for every account: TOTP apps and passkeys (several per account), backup codes, passkey-only sign-in. Re-check every 15 minutes, per browser tab, before a terminal and sensitive actions. Reset by an admin or with `relais-hub reset-2fa` |
| **Accounts and invitations** | `admin` and `technicien` roles; new users invited by a single-use link (72 h), sent by e-mail; SSH public keys and language on the profile |
| **Sites and access** | Boxes grouped by client site; technician accounts restricted to some sites, or all of them |
| **Technician mode on the box** | Each technician has a short identifier and a personal PIN (drawn at random, or chosen). Boxes receive the list of technicians allowed on their site; on the box, `relais-agent technicien` checks the PIN locally, with attempt limits, and the hub logs who entered |
| **Notifications** | SMTP e-mail and webhooks (Discord, Slack, HMAC-signed JSON), with a test button, a persistent queue and retries; each user picks their events |
| **File library** | Folders and files (firmware, configs…), encrypted at rest, streamed on upload |
| **Files to the equipment** | A library file is prepared on a box for a chosen window; the box downloads it through the tunnel, checks SHA-512 and MD5, and serves it to the equipment over TFTP (port 69, with an upload folder) and HTTP (port 8069, read-only) |
| **Script and configuration sources** | Public or private GitHub repositories (read-only token) and HTTPS `tar.gz` archives, synced on demand and periodically; shown read-only in the script catalogue and the library, with “copy to my library”. The official Relais source is declared by default |
| **Script catalogue** | Import of scripts with a manifest, versioned and stored encrypted (catalogue only: execution is not shipped yet) |
| **Box settings** | Time zone, NTP, fallback DNS and management Wi-Fi, versioned and pushed to connected boxes (stored on the box, not yet applied) |
| **Backup and restore** | Complete, self-contained ZIP archive of the hub (database, library, recordings, sources), scheduled with retention, downloadable (optionally AES-256 sealed), `relais-hub backup`, `backups` and `restore`; the master key is never in it |
| **Languages** | Interface in French, English and Spanish, chosen on the profile; before sign-in, the browser's language |
| **Audit log** | Sign-ins, pairings, technician mode, settings changes and administrative actions |

## Installation

### Hub (Docker)

Requirements: Docker with Compose v2, a domain name served over HTTPS by a reverse proxy (Traefik, Caddy, nginx…) that reaches port 8470 of the container, and one UDP port (51820) open towards the host for the tunnel.

```sh
mkdir relais && cd relais
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-0.2.0/docker-compose.yml
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-0.2.0/.env.example
cp .env.example .env && chmod 600 .env
echo "RELAIS_MASTER_KEY=$(openssl rand -base64 32)" >> .env
# edit .env: RELAIS_PUBLIC_URL, RELAIS_WG_ENDPOINT, RELAIS_AGENT_URL
docker compose up -d
docker compose logs relais-hub | grep "jeton d'installation" | tail -n 1
```

Then open `https://relais.example.com/setup`, paste the setup token and follow the wizard: first administrator, second factor, tunnel network, management Wi-Fi. The image `ghcr.io/ops-lorva/relais-hub` is public.

**Back up the master key outside the server.** Without it, the library, the recordings, the scripts and the settings secrets can no longer be read.

Full procedure, reverse proxy notes, update from 0.1, backups: [`INSTALL.md`](INSTALL.md) (French).

### Agent (on the box)

On the box, as root, with a pairing code created in the hub (Boxes, Add):

```sh
curl -fsSL https://raw.githubusercontent.com/Ops-Lorva/relais/agent-0.2.0/deploy/install.sh \
  | sudo sh -s -- --version 0.2.0 --hub https://relais.example.com --code XXXX-XXXX
```

The script downloads the agent from the `agent-0.2.0` Release, checks it against `SHA256SUMS`, installs `wireguard-tools` and loads the `wireguard` module, creates the `relais` user and the systemd unit, pairs the box and starts the service. Run it again to update. To keep the code out of `ps`, pass it in `RELAIS_PAIRING_CODE` instead of `--code`. Options and manual steps: [`docs/agent-installation.md`](docs/agent-installation.md) (French).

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

On the box, the agent reads `RELAIS_AGENT_STATE_DIR` (the systemd unit sets `/var/lib/relais`): where its identity, tunnel configuration, technician list, prepared files and received settings are kept.

## Versions

The hub and the agent are released separately, each with its own tag:

| Tag | Publishes |
|---|---|
| `hub-X.Y.Z` | Docker image `ghcr.io/ops-lorva/relais-hub:X.Y.Z` |
| `agent-X.Y.Z` | Agent binaries and `SHA256SUMS` in the GitHub Release |

The version printed by `relais-hub version` and `relais-agent version` comes from the tag, injected at build time (`-ldflags`). There is no `latest` image: pin the version in `docker-compose.yml`.

## Security

- All data stored by the hub (library, recordings, scripts, secrets of the settings) is encrypted with the master key.
- Passwords are hashed with argon2id; concurrent password checks are capped to keep memory bounded.
- Two-factor authentication is mandatory; opening a terminal, downloading a backup and other sensitive actions ask for a recent second factor.
- Technician PINs are never stored in clear: boxes only receive a per-user salted argon2id hash, and limit attempts per identifier and per box.
- Sign-in, setup and pairing are rate-limited per client address (per /64 in IPv6). Behind a reverse proxy, set `RELAIS_TRUSTED_PROXIES`, otherwise every client shares the proxy's counter.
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

Not available yet:

- Script execution from the hub (forms, helper library on the box); scripts are catalogued only
- Local web page and SSH menu on the box (technician mode goes through `relais-agent technicien` for now)
- SSH jump through the hub to the box, and SSH key distribution
- Box settings applied on the box (they are stored only)
- Publication of the official script and configuration catalogue
- Tunnel fallback over TCP/443 (today, the fallback is the WebSocket over the public URL)

## License

MIT, see [`LICENSE`](LICENSE).
