**English** · [Français](../fr/hub-install.md)

# Install the hub

The hub is a Docker container. It encrypts everything it keeps with a master key you give it. It serves the web interface behind your TLS proxy. It runs the boxes' WireGuard tunnel itself, with no kernel module and no privilege on the host.

## Requirements

- A Linux server with Docker Engine and Docker Compose v2.
- A DNS name, here `relais.example.com`, pointing **directly** at the server's public address. No HTTP proxy or CDN in front: the tunnel and the SSH jump host do not go through them.
- A TLS reverse proxy on the server. Its certificate must be trusted by browsers **and by Debian**: the boxes check it.
- Three ports open to the server, on its firewall and on the router in front of it:

| Port | Use |
|---|---|
| `443/tcp` | web interface, pairing and fallback link of the boxes, through the proxy |
| `51820/udp` | WireGuard tunnel of the boxes, published by the container |
| `2222/tcp` | technicians' SSH jump host (`ssh -J`), published by the container |

The container's port `8470/tcp` (web interface) is only reached by the proxy. Port `8444/tcp` (agents, inside the tunnel) is never published.

## 1. Files

```sh
mkdir relais && cd relais
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.38.1/docker-compose.yml
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.38.1/.env.example
curl -fL --create-dirs -o deploy/hub/screen-seccomp.json https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.38.1/deploy/hub/screen-seccomp.json
cp .env.example .env
chmod 600 .env
echo "RELAIS_MASTER_KEY=$(openssl rand -base64 32)" >> .env
```

Without `openssl`: `docker run --rm ghcr.io/ops-lorva/relais-hub:1.38.1 genkey` prints a key.

**Copy the master key off the server right away**, into a password manager. Without it, nothing can be read any more: database, library, recordings, scripts, secrets. No backup can be restored either. It is never in a backup archive.

Recommended: keep the key out of `.env`, as a Docker secret read through `RELAIS_MASTER_KEY_FILE`. The variable stays in the container's environment, where `docker inspect` shows it; the secret is a file mounted read-only in `/run/secrets`.

```sh
openssl rand -base64 32 > relais_master_key.txt
sudo chown 10001 relais_master_key.txt && sudo chmod 600 relais_master_key.txt
```

Then, in `docker-compose.yml`, uncomment the `secrets:` lines of `relais-hub` and at the end of the file, and the `RELAIS_MASTER_KEY_FILE: /run/secrets/relais_master_key` line; leave `RELAIS_MASTER_KEY` out of `.env` (the two variables are exclusive). The uid 10001 is the hub's account in the container: Compose mounts the file with its owner and mode from the server.

## 2. Configuration

Edit `.env`. One value must be filled in for every hub:

```sh
RELAIS_PUBLIC_URL=https://relais.example.com
```

It is the address browsers see. Invitation links, notifications, passkeys and the pairing command of a new box depend on it. The hub also derives two settings from it, to fill in only for another value:

- `RELAIS_WG_ENDPOINT`: the UDP `host:port` the boxes reach for the tunnel. Default: the host of `RELAIS_PUBLIC_URL` and the port `RELAIS_WG_PORT`. Set it when that name goes through an HTTP proxy or a CDN, which do not carry UDP. `off`: no tunnel, everything goes through the fallback link.
- `RELAIS_AGENT_URL`: the boxes' fallback link (WebSocket over HTTPS), when UDP is blocked at the client. Default: `<RELAIS_PUBLIC_URL>/agent/v1` when it is `https`.

`RELAIS_TRUSTED_PROXIES` is set in step 3, once the proxy is in place.

For the hub to offer a tunnel network that does not overlap the server's:

```sh
echo "RELAIS_HOST_NETWORKS=$(ip -4 -o addr show scope global | awk '{print $4}' | python3 -c 'import sys,ipaddress;print(",".join(str(ipaddress.ip_interface(l.strip()).network) for l in sys.stdin if l.strip()))')" >> .env
```

All variables:

| Variable | Default | Role |
|---|---|---|
| `RELAIS_MASTER_KEY` | — | master key, 32 bytes in base64; required |
| `RELAIS_MASTER_KEY_FILE` | — | file holding the key (Docker secret, recommended), instead of the previous one |
| `RELAIS_PUBLIC_URL` | see below | public address of the hub |
| `RELAIS_WEBAUTHN_RP_ID` | host of `RELAIS_PUBLIC_URL` | passkey identifier |
| `RELAIS_WG_ENDPOINT` | host of `RELAIS_PUBLIC_URL`, port `RELAIS_WG_PORT` | public UDP `host:port` of the tunnel; `off` disables it |
| `RELAIS_WG_PORT` | `51820` | UDP port of the tunnel in the container |
| `RELAIS_HOST_NETWORKS` | empty | server networks to avoid for the tunnel |
| `RELAIS_AGENT_URL` | `<RELAIS_PUBLIC_URL>/agent/v1` over `https`, otherwise `http://relais-hub:8444/agent/v1` | fallback link given to the boxes; `https://` in production |
| `RELAIS_TRUSTED_PROXIES` | empty | proxies whose `X-Forwarded-For` and `X-Forwarded-Proto` the hub trusts |
| `RELAIS_SSH_LISTEN` | `:2222` | jump host listener; `off` turns it off |
| `RELAIS_SSH_HOST` | public host, listening port | public name and port of the jump host, if they differ |
| `RELAIS_COOKIE_SECURE` | `true` | HTTPS-only cookies; `false` for an HTTP trial |
| `RELAIS_AUDIT_STDOUT` | `true` | each audit log line also written to the standard output as one JSON line, `"type":"relais.audit"` first (time in RFC 3339, action, actor, box, detail; never a secret), for a log collector; `false` turns it off |
| `RELAIS_LISTEN` | `:8470` | web interface listener |
| `RELAIS_AGENT_LISTEN` | `:8444` | agents listener, inside the tunnel |
| `RELAIS_DATA_DIR` | `/data` | data (`relais_data` volume) |
| `RELAIS_BACKUP_DIR` | `/backup` | backup archives (`relais_backup` volume) |
| `RELAIS_MAX_UPLOAD` | `4294967296` | largest upload to the library, in bytes |
| `RELAIS_SCREEN_MAX` | `4` | simultaneous device web screens, about 250 MB each; raise `mem_limit` of `relais-screen` with it |
| `RELAIS_OUI_URL` | IEEE registry | public list of MAC prefixes, downloaded once a month to name vendors; `off`: no download |
| `RELAIS_AGENT_APT_URL`, `RELAIS_AGENT_APT_KEY_FILE` | official repository | signed APT repository that authenticates agent packages |
| `TZ` | `Europe/Paris` | time zone of the container logs |

Details:

- `RELAIS_PUBLIC_URL` unset: the hub takes the scheme and host of `RELAIS_AGENT_URL` if it is `https`, otherwise the browser's address; the tunnel then stays disabled while `RELAIS_WG_ENDPOINT` is empty. An `https://` address never gets `--insecure-http` in the pairing command.
- Changing `RELAIS_WEBAUTHN_RP_ID` makes already enrolled passkeys unusable.
- `RELAIS_WG_PORT` is changed together with the `ports:` line of the compose file.
- `RELAIS_AGENT_APT_URL` and `RELAIS_AGENT_APT_KEY_FILE` are only for publishing your own agent packages.
- The interface and the dates written in notifications follow the time zone chosen in Settings › Devices, not `TZ`.
- The jump host port and its published address can also be changed in Settings › Tunnel and jump host. The saved value wins over the variable. Keep the same number on both sides of `ports:` (`"2522:2522"`).

## 3. Reverse proxy and TLS

The proxy terminates TLS and forwards everything to port `8470` of the container. For a proxy installed on the server, uncomment in `docker-compose.yml`:

```yaml
      - "127.0.0.1:8470:8470"
```

What the proxy must do, whichever it is:

- serve `https://relais.example.com` with a valid certificate; redirect `http://` to `https://`;
- forward **all** paths, keeping the `Host` header;
- set `X-Forwarded-For` (workstation address) and `X-Forwarded-Proto: https`;
- let WebSockets through (terminals, script tracking, fallback link `/agent/v1`), with no short idle timeout;
- accept uploads up to `RELAIS_MAX_UPLOAD` (4 GiB by default, for system images);
- put **no** authentication in front of `/api/v1/pairing` and `/agent/v1`: the boxes authenticate there themselves.

The tunnel (`51820/udp`) and the SSH jump host (`2222/tcp`) never go through the proxy: the compose file publishes them directly. The jump host limits attempts per source address. Do not put it behind a TCP relay that hides the workstation's address.

Then declare the proxy to the hub, in `.env`. With a proxy on the server reaching `127.0.0.1:8470`, the hub sees the gateway of the compose network:

```sh
docker network inspect relais_default --format '{{(index .IPAM.Config 0).Subnet}}'
# for example 172.18.0.0/16
echo "RELAIS_TRUSTED_PROXIES=172.18.0.0/16" >> .env
```

That network exists once the hub has started (step 4): set the value, then run `docker compose up -d` again. With a proxy in a container, use the Docker network it shares with the hub. Only list proxies you control.

Without this setting, every workstation seems to come from the proxy:

- attempt limits (sign-in, second factor, pairing) are shared: one workstation blocks everyone;
- the audit log records the proxy's address;
- the pairing command shown by the hub starts with `http://`.

## 4. Start

```sh
docker compose up -d
docker compose ps
docker compose logs relais-hub | grep "jeton d'installation" | tail -n 1
```

As long as no administrator exists, the setup token changes at every restart: take the last line.

## 5. First setup

Open `https://relais.example.com/setup`, paste the token, then:

1. **Account**: administrator e-mail address, password of at least 12 characters.
2. **Two-factor authentication**: a TOTP app or a passkey. Write down the recovery codes off the server.
3. **WireGuard network**: accept the proposed network (it avoids `RELAIS_HOST_NETWORKS`) or choose one.
4. **Box Wi‑Fi**: name and password of the management Wi‑Fi, the same for the whole fleet.

Setup also creates the **default site** ("Office"). Boxes not yet at a client land there. It can be renamed, but not deleted.

Then:

- My account › Field access: your short identifier, your PIN (8 to 12 digits) and your SSH public key. The "SSH jump" card gives the fingerprint of the hub's key, to check on the first `ssh -J`.
- Settings › Notifications: mail server, for invitations and alerts.
- Settings › Users: invite technicians (single-use link, 72 h) and restrict them to their sites.

Check the proxy: a deliberate failed sign-in must show up in Activity › Audit log with your workstation's address, not the proxy's.

## 6. Backups

The hub backs itself up into the `relais_backup` volume. Each archive is a complete ZIP (database, library, recordings, scripts, rack photos, device images, agent packages, captures, files dropped by executions) named `relais_backup_v<version>_<date>.zip`. By default: every day at 03:00, 7 archives kept. The schedule is set in Settings › Data, "Backups" card (time, day, or cron expression); changing it asks for the second factor again. Each new archive is read back with the checks of a restore; a damaged one is renamed `.zip.incomplet` and reported as a failed backup. Lowering the number of archives kept, and archives removed by it, send the "Backups removed or retention lowered" notification to the admins (on by default).

```sh
docker compose exec relais-hub relais-hub backup    # one archive now
docker compose exec relais-hub relais-hub backups   # list of archives
```

Copy the archives off the server. To write them to a host disk, replace `relais_backup:/backup` in `docker-compose.yml` with a directory owned by uid 10001:

```sh
sudo install -d -o 10001 -g 10001 -m 0700 /srv/relais-backup
# docker-compose.yml: - /srv/relais-backup:/backup
docker compose up -d
```

An archive can also be downloaded from Settings › Data:

- in clear;
- or sealed with a passphrase of at least 12 characters (ZIP AES-256). The passphrase alone protects it: choose a long one.

## 7. Restore

Hub stopped, with **the same master key** in `.env`:

```sh
docker compose stop relais-hub
docker compose run --rm relais-hub restore /backup/relais_backup_v1.0.1_2026.12.05_03.00.00.zip --force
docker compose start relais-hub
```

Downloaded archive, sealed or not. It must be readable by uid 10001 (`chmod 644 archive.zip`):

```sh
docker compose stop relais-hub
docker compose run --rm -T -v "$PWD/archive.zip:/restore.zip:ro" relais-hub \
  restore /restore.zip --force --password-file /dev/stdin < passphrase.txt
docker compose start relais-hub
```

- The archive is checked before anything moves.
- The current state is moved to `avant-restauration-<date>` in the volume, never deleted.
- `--force` is only needed if the volume already holds data.
- An archive from a newer hub is refused.
- Web sessions are closed: everyone signs in again. API keys stay valid.

The archive is not enough on its own. Keep with it, off the server: the master key, `.env` and `docker-compose.yml`, the reverse proxy and TLS configuration, the offline signing key if you use one, and the passphrase of a sealed archive. Restore behind the same `RELAIS_PUBLIC_URL` and `RELAIS_WEBAUTHN_RP_ID`: on another one, the passkeys no longer work.

Restore interrupted (process killed, server rebooted): the hub refuses to start and says so:

```text
restore interrupted: the data folder /data is incomplete, the hub will not start on it; run again: relais-hub restore <archive> --force (previous data kept in /data/avant-restauration-<date>; …)
```

Run the same `restore … --force` again. Nothing is lost: the data from before the first attempt stay in the folder named.

## 8. Upgrade

Back up, change the version on the `image:` line of `docker-compose.yml` (never `latest`), then:

```sh
docker compose exec relais-hub relais-hub backup
docker compose pull && docker compose up -d
```

Migrations run at startup. What changes from one version to the next: [Upgrade](upgrade.md).

The compose file runs the hub without any capability (`cap_drop: [ALL]`), without privilege gain (`no-new-privileges`), on a read-only root (`read_only: true`) with `/tmp` in memory, and at most 1024 tasks (`pids_limit`). Keep these lines when you adapt the file. There is no memory limit by default, as uploads to the library run up to `RELAIS_MAX_UPLOAD`; `mem_limit: 2g` bounds it if you need to.

## Lost second factor

An admin resets another account's in Settings › Users. For the only administrator:

```sh
docker compose exec relais-hub relais-hub reset-2fa admin@example.com
```

Next: [Install a box](box-install.md).
