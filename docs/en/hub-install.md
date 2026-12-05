**English** · [Français](../fr/hub-install.md)

# Install the hub

The hub is a Docker container. It encrypts everything it stores with a master key you give it, serves the web interface behind your TLS proxy, and runs the boxes' WireGuard tunnel itself (no kernel module, no privilege on the host).

## Prerequisites

- a Linux server with Docker Engine and Docker Compose v2;
- a DNS name, here `relais.example.com`, pointing **directly** at the server's public address (no HTTP proxy or CDN in front: the tunnel and the SSH jump host cannot go through one);
- a TLS reverse proxy on the server, with a certificate trusted by browsers **and by Debian** (boxes verify the hub's certificate);
- three ports open to the server, on its firewall and on the router in front of it:

| Port | Use |
|---|---|
| `443/tcp` | web interface, pairing and fallback link of the boxes, through the proxy |
| `51820/udp` | WireGuard tunnel of the boxes, published by the container |
| `2222/tcp` | technicians' SSH jump host (`ssh -J`), published by the container |

The container's `8470/tcp` port (web interface) is reached only by the proxy; `8444/tcp` (agents, inside the tunnel) is never published.

## 1. Files

```sh
mkdir relais && cd relais
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.0.0/docker-compose.yml
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.0.0/.env.example
cp .env.example .env
chmod 600 .env
echo "RELAIS_MASTER_KEY=$(openssl rand -base64 32)" >> .env
```

Without `openssl`: `docker run --rm ghcr.io/ops-lorva/relais-hub:1.0.0 genkey` prints a key.

**Copy the master key off the server right away** (password manager). Without it, the database, library, recordings, scripts and secrets can no longer be read, and no backup can be restored. It is never inside a backup archive.

## 2. Configuration

Edit `.env`. Three values are needed for every hub:

```sh
RELAIS_PUBLIC_URL=https://relais.example.com
RELAIS_WG_ENDPOINT=relais.example.com:51820
RELAIS_AGENT_URL=https://relais.example.com/agent/v1
```

- `RELAIS_PUBLIC_URL`: the address browsers see. Invitation links, notifications, passkeys and the pairing command shown for a new box depend on it (an `https://` address never gets `--insecure-http`).
- `RELAIS_WG_ENDPOINT`: UDP `host:port` the boxes reach for the tunnel. Empty: no tunnel, everything goes through the fallback link.
- `RELAIS_AGENT_URL`: the boxes' fallback link (WebSocket over HTTPS), for when UDP is blocked at the client.

Then, behind the proxy (step 3), `RELAIS_TRUSTED_PROXIES`.

So that the hub suggests a tunnel network that does not overlap the server's networks:

```sh
echo "RELAIS_HOST_NETWORKS=$(ip -4 -o addr show scope global | awk '{print $4}' | python3 -c 'import sys,ipaddress;print(",".join(str(ipaddress.ip_interface(l.strip()).network) for l in sys.stdin if l.strip()))')" >> .env
```

All variables:

| Variable | Default | Role |
|---|---|---|
| `RELAIS_MASTER_KEY` | — | master key, 32 bytes in base64; required, unless `RELAIS_MASTER_KEY_FILE` |
| `RELAIS_MASTER_KEY_FILE` | — | file holding the key (Docker secret); never both |
| `RELAIS_PUBLIC_URL` | scheme and host of `RELAIS_AGENT_URL` if `https` | public address of the hub, used in links and in the pairing command; unset, the command takes the address of the browser |
| `RELAIS_WEBAUTHN_RP_ID` | host of `RELAIS_PUBLIC_URL` | passkey identifier; changing it makes enrolled passkeys unusable |
| `RELAIS_WG_ENDPOINT` | empty | public UDP `host:port` of the tunnel |
| `RELAIS_WG_PORT` | `51820` | UDP port of the tunnel in the container; change it together with the compose `ports:` |
| `RELAIS_HOST_NETWORKS` | empty | server networks the tunnel must avoid |
| `RELAIS_AGENT_URL` | `http://relais-hub:8444/agent/v1` | fallback link given to the boxes; `https://` in production |
| `RELAIS_TRUSTED_PROXIES` | empty | networks or addresses of the proxies whose `X-Forwarded-For` and `X-Forwarded-Proto` the hub believes |
| `RELAIS_SSH_LISTEN` | `:2222` | listen address of the SSH jump host; `off` disables it |
| `RELAIS_SSH_HOST` | host of `RELAIS_PUBLIC_URL`, listen port | public name and port of the jump host, if different |
| `RELAIS_COOKIE_SECURE` | `true` | HTTPS-only cookies; `false` only for an HTTP-only trial |
| `RELAIS_LISTEN` | `:8470` | listen address of the web interface |
| `RELAIS_AGENT_LISTEN` | `:8444` | listen address for agents inside the tunnel |
| `RELAIS_DATA_DIR` | `/data` | data (volume `relais_data`) |
| `RELAIS_BACKUP_DIR` | `/backup` | backup archives (volume `relais_backup`) |
| `RELAIS_MAX_UPLOAD` | `4294967296` | largest upload to the library, in bytes |
| `RELAIS_AGENT_APT_URL`, `RELAIS_AGENT_APT_KEY_FILE` | official repository and its key | signed APT repository that authenticates agent packages; only to publish your own packages |
| `TZ` | `Europe/Paris` | time zone of the container logs; the interface follows the time zone chosen in Settings › Devices |

The jump host port and its published address can also be changed in Settings › Tunnel and jump host; the saved value takes precedence over the variable. Keep the same number on both sides of `ports:` (`"2522:2522"`).

## 3. Reverse proxy and TLS

The proxy terminates TLS and forwards everything to the container's port `8470`. For a proxy installed on the server, uncomment in `docker-compose.yml`:

```yaml
      - "127.0.0.1:8470:8470"
```

What the proxy must do, whichever it is:

- serve `https://relais.example.com` with a valid certificate; redirect `http://` to `https://`;
- forward **all** paths, keeping the `Host` header;
- set `X-Forwarded-For` (client address) and `X-Forwarded-Proto: https`;
- let WebSockets through (terminals, script follow-up, the boxes' fallback link `/agent/v1`), without a short idle timeout;
- accept uploads up to `RELAIS_MAX_UPLOAD` (4 GiB by default: system images in the library);
- put **no** authentication in front of `/api/v1/pairing` and `/agent/v1`: boxes authenticate themselves there.

The tunnel (`51820/udp`) and the SSH jump host (`2222/tcp`) never go through the proxy: the compose file publishes them directly. The jump host rate-limits attempts per source address: do not put it behind a TCP relay that hides the client address.

Then declare the proxy to the hub, in `.env`. With a proxy on the server reaching `127.0.0.1:8470`, the hub sees the gateway of the compose network:

```sh
docker network inspect relais_default --format '{{(index .IPAM.Config 0).Subnet}}'
# for example 172.18.0.0/16
echo "RELAIS_TRUSTED_PROXIES=172.18.0.0/16" >> .env
```

The network exists once the hub has started once (step 4): set this value, then `docker compose up -d` again. With a proxy in a container, use the Docker network it shares with the hub. Only list proxies you control. Without this setting, every client seems to come from the proxy: attempt limits (sign-in, second factor, pairing) are shared, one client locks everyone out, the audit log records the proxy's address, and the pairing command shown by the hub starts with `http://`.

## 4. Start

```sh
docker compose up -d
docker compose ps
docker compose logs relais-hub | grep "jeton d'installation" | tail -n 1
```

The setup token (`jeton d'installation` in the log) changes at every restart as long as no administrator exists: take the last line.

## 5. First setup

Open `https://relais.example.com/setup`, paste the token, then:

1. **Account**: administrator e-mail address, password of at least 12 characters;
2. **Two-factor authentication**: a TOTP app or a passkey; keep the recovery codes off the server;
3. **WireGuard network**: accept the suggested network (it avoids `RELAIS_HOST_NETWORKS`) or choose one;
4. **Device Wi‑Fi**: name and password of the management Wi‑Fi, the same for the whole fleet.

Setup also creates the **default site** ("Office"), where boxes land before they go to a client. It can be renamed, not deleted.

Then:

- My account › Field access: your short identifier, your PIN (8 to 12 digits) and your SSH public key; the "SSH jump" card gives the fingerprint of the hub's key, to check on the first `ssh -J`;
- Settings › Notifications: mail server, for invitations and alerts;
- Settings › Users: invite technicians (single-use link, 72 h), and restrict them to their sites.

Check the proxy: a deliberately failed sign-in must appear in Activity › Audit log with your workstation's address, not the proxy's.

## 6. Backups

The hub backs itself up into the `relais_backup` volume: a complete ZIP archive (database, library, recordings, scripts), `relais_backup_v<version>_<date>.zip`. By default every day at 03:00, 7 archives kept. The schedule is set in Settings › Data, "Backups" card (time, day, or cron expression).

```sh
docker compose exec relais-hub relais-hub backup    # an archive now
docker compose exec relais-hub relais-hub backups   # list archives
```

Copy the archives off the server. To write them to a host disk, replace `relais_backup:/backup` in `docker-compose.yml` with a directory owned by uid 10001:

```sh
sudo install -d -o 10001 -g 10001 -m 0700 /srv/relais-backup
# docker-compose.yml: - /srv/relais-backup:/backup
docker compose up -d
```

An archive can also be downloaded from Settings › Data, plain or sealed with a passphrase of at least 12 characters (AES-256 ZIP: the passphrase alone protects it, make it long).

## 7. Restore

Hub stopped, with **the same master key** in `.env`:

```sh
docker compose stop relais-hub
docker compose run --rm relais-hub restore /backup/relais_backup_v1.0.0_2026.12.05_03.00.00.zip --force
docker compose start relais-hub
```

Downloaded archive (readable by uid 10001: `chmod 644 archive.zip`), sealed or not:

```sh
docker compose stop relais-hub
docker compose run --rm -T -v "$PWD/archive.zip:/restore.zip:ro" relais-hub \
  restore /restore.zip --force --password-file /dev/stdin < passphrase.txt
docker compose start relais-hub
```

The archive is checked before anything moves; the current state is moved to `avant-restauration-<date>` in the volume, never deleted. `--force` is only needed if the volume already holds data. An archive from a newer hub is refused.

## 8. Update

Back up, change the version on the `image:` line of `docker-compose.yml` (never `latest`), then:

```sh
docker compose exec relais-hub relais-hub backup
docker compose pull && docker compose up -d
```

Migrations run at startup. What changes in 1.0: [Upgrade](upgrade.md).

## Lost second factor

An admin resets another account's in Settings › Users. For the only administrator:

```sh
docker compose exec relais-hub relais-hub reset-2fa admin@example.com
```

Next: [Install a box](box-install.md).
