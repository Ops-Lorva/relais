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
| **The agent** (`relais-agent`) | A static Linux binary (arm64, armv7, amd64) on the box. It pairs with the hub once, then keeps an outbound connection open and relays the USB serial consoles plugged into it. |

**The box always calls the hub, never the other way round.** Nothing is opened inbound on the client's network.

```
   Technician (browser)
          │  HTTPS
          ▼
  ┌──────────────────┐      reverse proxy (TLS)
  │    relais-hub    │◄──── :8470  web interface, /api/v1/pairing, /agent/v1
  │  (Docker, SQLite,│
  │  encrypted data) │
  └──────────────────┘
          ▲
          │  WebSocket, opened by the box (outbound only)
          │
  ┌───────┴──────────┐   client site
  │   relais-agent   │──── USB serial ──► switch / router console ports
  │  (Raspberry Pi)  │──── Ethernet  ──► client network
  └──────────────────┘
```

The wire protocol between agent and hub is documented in [`docs/protocole-agent.md`](docs/protocole-agent.md).

## Features

What is shipped today:

| Area | Description |
|---|---|
| **Fleet** | List of boxes with online state, site, detected addresses, gateway and network profile; per-box page |
| **Pairing** | One-time code created in the hub (valid 24 h), `relais-agent appairer` on the box |
| **Serial consoles in the browser** | Terminal (xterm.js) on any USB serial adapter of a box; stable port IDs (`console1`…) that follow the adapter, not the USB socket; 9600 baud 8N1 |
| **Session recording** | Every console session is recorded, encrypted, listed and replayable in the browser |
| **Sites and access** | Boxes grouped by client site; technician accounts restricted to some sites, or all of them |
| **Accounts** | `admin` and `technicien` roles, e-mail and password (argon2id), SSH public keys on the user profile |
| **File library** | Folders and files (firmware, configs…), encrypted at rest, streamed on upload |
| **Script catalogue** | Import of scripts with a manifest, versioned and stored encrypted (catalogue only: execution is not shipped yet) |
| **Box settings** | Time zone, NTP, fallback DNS, management Wi-Fi and technician PIN, versioned and pushed to connected boxes (stored on the box, not yet applied) |
| **Audit log** | Sign-ins, pairings, settings changes and administrative actions |

## Installation

### Hub (Docker)

Requirements: Docker with Compose v2, and a domain name served over HTTPS by a reverse proxy (Traefik, Caddy, nginx…) that reaches port 8470 of the container.

```sh
mkdir relais && cd relais
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-0.1.1/docker-compose.yml
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-0.1.1/.env.example
cp .env.example .env && chmod 600 .env
echo "RELAIS_MASTER_KEY=$(openssl rand -base64 32)" >> .env
# edit .env: RELAIS_AGENT_URL=https://relais.example.com/agent/v1
docker compose up -d
docker compose logs relais-hub | grep "jeton d'installation" | tail -n 1
```

Then open `https://relais.example.com/setup`, paste the setup token and create the first administrator. The image `ghcr.io/ops-lorva/relais-hub` is public.

**Back up the master key outside the server.** Without it, the library, the recordings, the scripts and the settings secrets can no longer be read.

Full procedure, reverse proxy notes and updates: [`INSTALL.md`](INSTALL.md) (French).

### Agent (on the box)

On the box, as root, with a pairing code created in the hub (Boxes, Add):

```sh
curl -fsSL https://raw.githubusercontent.com/Ops-Lorva/relais/main/deploy/install.sh \
  | sudo sh -s -- --hub https://relais.example.com --code XXXX-XXXX
```

The script downloads the agent from the latest `agent-X.Y.Z` Release, checks it against `SHA256SUMS`, creates the `relais` user and the systemd unit, pairs the box and starts the service. Run it again to update. Options and manual steps: [`docs/agent-installation.md`](docs/agent-installation.md) (French).

## Configuration

The hub reads its configuration from the environment (`.env` with Docker Compose).

| Variable | Default | Description |
|---|---|---|
| `RELAIS_MASTER_KEY` | — | Master key, 32 bytes in base64. Required, unless `RELAIS_MASTER_KEY_FILE` is set |
| `RELAIS_MASTER_KEY_FILE` | — | File holding the master key (Docker secret). Do not set both |
| `RELAIS_AGENT_URL` | `http://relais-hub:8444/agent/v1` | URL given to the boxes at pairing; behind a proxy, `https://<hub>/agent/v1` |
| `RELAIS_TRUSTED_PROXIES` | empty | CIDRs or addresses of trusted reverse proxies, comma-separated. `X-Forwarded-For` is only read from them, taking the rightmost address that is not a trusted proxy. Empty: the header is ignored |
| `RELAIS_COOKIE_SECURE` | `true` | Session cookies over HTTPS only. Set `false` only for a plain-HTTP trial |
| `RELAIS_LISTEN` | `:8470` | Listen address of the web interface and the pairing API |
| `RELAIS_AGENT_LISTEN` | `:8444` | Listen address reserved for the agent tunnel; never published |
| `RELAIS_DATA_DIR` | `/data` | Data directory (database, encrypted files) |
| `RELAIS_BACKUP_DIR` | `/backup` | Backup archives (own volume); the master key is never in them. Restore with `relais-hub restore`, see [`INSTALL.md`](INSTALL.md) |
| `RELAIS_MAX_UPLOAD` | `4294967296` | Largest library upload, in bytes |
| `TZ` | `Europe/Paris` | Time zone used to display times |

On the box, the agent reads `RELAIS_AGENT_STATE_DIR` (the systemd unit sets `/var/lib/relais`): where its identity and received settings are kept.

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
- Sign-in, setup and pairing are rate-limited per client address (per /64 in IPv6). Behind a reverse proxy, set `RELAIS_TRUSTED_PROXIES`, otherwise every client shares the proxy's counter.
- The box only makes outbound connections; agents authenticate with a per-box token issued at pairing.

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

Coming in 0.2, not available yet:

- Personal technician PINs (one per user, replacing the single PIN of the box settings)
- WireGuard tunnel between box and hub, served by the hub itself
- Two-factor authentication (TOTP, passkeys, backup codes)
- Invitations by e-mail and notifications (e-mail, Discord, Slack, signed JSON)
- Interface in French, English and Spanish
- Library files pushed to a box and served to the equipment over TFTP and HTTP
- Script and configuration sources (Git repositories, including an official catalogue)
- Hub backup and restore

Later: script execution on the box, and a shell on the box.

## License

MIT, see [`LICENSE`](LICENSE).
