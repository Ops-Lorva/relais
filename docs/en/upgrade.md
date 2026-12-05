**English** · [Français](../fr/upgrade.md)

# Upgrade to 1.0.0

From a 0.6.x or 0.7.0 hub; from an earlier version, see [Before 0.6](#from-a-version-before-06) too. The hub is upgraded first, the boxes afterwards: a 0.6.1 or 0.7.0 agent remains usable with a 1.0.0 hub.

## 1. Back up

```sh
docker compose exec relais-hub relais-hub backup
docker compose exec relais-hub relais-hub backups
```

Copy the archive off the server. To roll back, restore that archive with the old image: an older hub refuses an archive made by a 1.0.0 hub.

## 2. Hub

In `docker-compose.yml`, `image: ghcr.io/ops-lorva/relais-hub:1.0.0`, then:

```sh
docker compose pull && docker compose up -d
docker compose logs -f relais-hub
```

From a 0.6.x, also take the `docker-compose.yml` of the `hub-1.0.0` tag if yours does not publish `2222:2222` (SSH jump host), and open that port.

Migrations run at startup. **Nothing is deleted.**

From 0.7.0:

- every existing PIN is marked "to change" (8-digit rule, below);
- every box gets its own key for its PIN verifiers, drawn on first send;
- files gain the "Dropped over the network" mark.

From a 0.6.x, those of 0.7.0 come on top:

- the inventory of the client's hardware is removed from the interface, its tables kept as `archive_*`;
- every kept configuration becomes a site file, "Configurations" folder;
- every address of a device or site becomes a declared address of the boxes concerned;
- every global credential in use is copied into the sites that use it; the others wait in the "To file" card of Sites;
- the default site is created, and boxes without a site are put in it;
- the old backup interval becomes a schedule.

Old addresses (`/equipment…`, `/configs…`, `/credentials`, `/profile`, `/users`, `/settings/storage`…) redirect to their new place; a configuration is never served through a redirect.

## 3. Boxes

Settings › Devices, "Agent" card: fetch version 1.0.0 in "Published versions", sign it (hub key, or payloads to sign with `relais-sign`, see [Signing](signing.md)), then deploy it in stages or box by box. Each box checks the signature, installs, and rolls back by itself to its previous version if the new one does not start healthily.

Or, on the box:

```sh
curl -fsSLO https://raw.githubusercontent.com/Ops-Lorva/relais/agent-1.0.0/deploy/install.sh
sudo sh install.sh --version 1.0.0
```

A box not yet upgraded keeps the console, shell, scripts, tools, tunnel and jump; what needs a newer agent shows "Agent needs an update".

## From a version before 0.6

A 0.1 to 0.5 hub goes straight to 1.0.0: migrations run in order at startup, those listed above included. Back up first (from 0.1, copy the `relais_data` volume, `relais-hub backup` does not exist yet), then, on top of step 2:

1. Take the `docker-compose.yml` and `.env.example` of the `hub-1.0.0` tag: they publish `51820/udp` (tunnel) and `2222/tcp` (jump host) and add the `relais_backup` volume. Open both ports.
2. From 0.1, add to `.env` `RELAIS_PUBLIC_URL`, `RELAIS_WG_ENDPOINT` and `RELAIS_HOST_NETWORKS` ([Install a hub](hub-install.md#2-configuration)); `RELAIS_AGENT_URL` becomes the fallback link, in `https://`.
3. From 0.1, every account enrolls a second factor at its next sign-in, and the shared technician PIN gives way to one PIN per user (My account › Field access); an admin then picks the tunnel network in Settings › Tunnel and jump host.

Boxes: an agent older than 0.5.0 is not updated by the hub. Update it on the box with `install.sh` (step 3); an agent 0.2 installed by hand (`/usr/local/bin/relais-agent`) is taken over by the package, its files renamed `.avant-paquet`, its pairing kept. Below 0.4.0, the hub offers neither shell nor tools on that box until it is updated.

## Behaviour changes

| Change | Effect |
|---|---|
| **Manual TFTP upload refused outside an action** (agent 1.0.0) | the box only accepts a TFTP write during an action waiting for it (backup, script, operation), from the targeted device; a `copy running-config tftp://…` typed by hand is refused. A 0.7 agent still accepts everything: the hub marks its uploads "Dropped over the network". An upload citing a run unknown to the hub is refused |
| **8-digit PIN** | a new PIN has 8 to 12 digits. A shorter PIN still works, but the account is asked to change it and the admin sees it in the user list ("Short PIN"). A 1.0.0 agent receives a per-box verifier, no longer the fleet-wide hash |
| **SSH addresses declared by an admin** | a technician no longer declares or removes SSH addresses; they use those an admin declared (private IPv4 only) |
| **Hub on https at pairing** | a box refuses to pair with an `http://` hub and never tries an `http://` fallback link, unless `--insecure-http` (test bench). Check `RELAIS_PUBLIC_URL` and `RELAIS_AGENT_URL` |
| **Agent packages verified by signature** | the hub only imports a version from a Release, the root helper only keeps a package for rollback, and `install.sh --source release` only installs a `.deb`, if it is listed in the signed index of the APT repository. For your own packages: `RELAIS_AGENT_APT_URL` and `RELAIS_AGENT_APT_KEY_FILE` |

Also: a box without a site is open to admins only; the browser shell can no longer touch the firewall or interfaces; the `tech` account has no SSH forwarding any more; a 1.0.0 agent only relays a TCP stream to a private address; a sealed archive requires a passphrase of at least 12 characters.
