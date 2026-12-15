**English** · [Français](../fr/upgrade.md)

# Upgrade

The hub is upgraded first, the boxes afterwards. A hub accepts agents older than itself: a box not yet upgraded remains usable.

- [From 1.36 to 1.37](#from-136-to-137)
- [From 1.32 to 1.33](#from-132-to-133)
- [From 1.27 to 1.32](#from-127-to-132)
- [From 1.3 to 1.4.0](#from-13-to-140)
- [From 1.2.0 to 1.3.0](#from-120-to-130)
- [From 1.1.0 to 1.2.0](#from-110-to-120)
- [From a 1.0.x](#from-a-10x)
- [From a 0.6.x or a 0.7.0](#from-a-06x-or-a-070)
- [From a version before 0.6](#from-a-version-before-06)
- [Behaviour changes in 1.0](#behaviour-changes-in-10)

## From 1.36 to 1.37

Hub 1.37.0 goes with agent 1.7.0. Back up, change the image, restart, then update the boxes from the hub as usual (Settings › Devices). One migration, additive: nothing is deleted.

A right now opens a whole function, never a part of its destinations ([Rights groups](security.md#rights-groups)):

- **Merged rights.** "Web tab to a typed address" (`web.libre`) is merged into "Web tab" (`web.ouvrir`), "Declare an SSH address" (`ssh.libre`) into "SSH and telnet" (`ssh.declare`). A group that had an old right without the right of its function receives the latter: nobody loses an access. The old rows stay in the database, ignored. A group that had "Web tab" alone now opens any address: check your groups.
- **Any address.** The Web tab, SSH and telnet reach any IP address the box reaches by its routing, private or public, IPv4 or IPv6; never a name, the box itself, loopback, link-local or multicast. A box reaches a public address only from agent 1.7.0: until it is updated, it refuses one, and the Web tab says so.
- **Typing a credential** in the Web tab follows the tab, to any address, with "View passwords" and elevation; the audit log names the exact origin ([Security](security.md#typing-a-credential-in-the-web-tab)).
- **Tabs follow their right.** Without its right, a tab is hidden and its address answers 403: Terminal (console or SSH and telnet), Web, Scripts (and preparing an operation), Tools, Network (box network profile). Without the Web tab right, the site's web bookmarks leave the sheet export and the MCP server.
- A web screen that cannot open says why: the box's refusal, or "The web screen could not be opened" when it gives no reason.

## From 1.32 to 1.33

Back up, change the image, restart, as usual. No migration. Two things to carry over into your own `docker-compose.yml`, under `relais-hub:` (compare with the [new file](../../docker-compose.yml)):

```yaml
    cap_drop:
      - ALL
    security_opt:
      - no-new-privileges:true
    read_only: true
    tmpfs:
      - /tmp:size=256m,mode=1777
    pids_limit: 1024
```

The hub needs no capability: the tunnel runs in its process, every port is above 1024. With a read-only root, it only writes to `/data`, `/backup`, `/run/relais-screen` and `/tmp`. If you added your own volumes or a jump host port below 1024 with `network_mode: host`, check the hub starts (`docker compose logs relais-hub`).

Recommended, not required: move the master key from `.env` to a Docker secret ([Install the hub](hub-install.md#1-files)). The value does not change, only where it is read from.

A new command, hub stopped, changes the master key: `relais-hub rotate-key` ([Security](security.md#changing-the-master-key)).

## From 1.27 to 1.32

Back up, change the image, restart. Two things to do by hand:

- 1.28: add the `relais-screen` service from the new [`docker-compose.yml`](../../docker-compose.yml) and fetch `deploy/hub/screen-seccomp.json` next to it ([Install the hub](hub-install.md#1-files)).
- 1.31: `RELAIS_PUBLIC_URL` alone now sets the agent URL and turns the tunnel on, at the same host on UDP 51820. If `RELAIS_WG_ENDPOINT` was empty on purpose, set it to `off`.

## From 1.3 to 1.4.0

Back up (`relais-hub backup`), change the image to `ghcr.io/ops-lorva/relais-hub:1.4.0`, restart. One migration adds three columns; nothing is removed. No new variable, no new port. Boxes stay on agent 1.1.1. Agent 1.2.0, optional, adds the names and models read over mDNS during a survey; it needs hub 1.4.1 or later to show them. Agent 1.3.0 adds ONVIF, the UDP 37020 discovery and SNMP `public`; hub 1.5.0 derives type, brand and model from them, and adds a record's other addresses (one migration, one column). Hub 1.6.0 replaces them with the record's interfaces: on first start, other addresses already entered become interfaces, named after their network's VLAN.

## From 1.2.0 to 1.3.0

Only the hub changes. Boxes stay on agent 1.1.0. No new variable, no new port.

1. Back up the hub:

   ```sh
   docker compose exec relais-hub relais-hub backup
   ```

2. In `docker-compose.yml`, `image: ghcr.io/ops-lorva/relais-hub:1.3.0`, then:

   ```sh
   docker compose pull && docker compose up -d
   ```

What changes with 1.3.0:

- The site page gains three tabs: **Networks**, **Equipment**, **Racks**. See [Documenting a site](site-doc.md).
- A new right, "Document the site". A migration gives it to the shipped "Technician" group; add it to your own groups if needed. The "Administrator" group has every right.
- Rack photos are written, encrypted, to the `baies/` folder of the data volume. They are part of the hub backups.
- The address `/sites/<id>/equipment`, which redirected to the site page since 0.7, is the Equipment tab.

From 1.3.2 on, the hub downloads the public IEEE registry of MAC prefixes once a month to name vendors (`RELAIS_OUI_URL`, `off` to prevent it). No MAC address leaves the hub.

From 1.1.0, go straight to 1.3.0: read the next section too.

## From 1.1.0 to 1.2.0

Only the hub changes. Boxes stay on agent 1.1.0. No new variable, no new port.

1. Back up the hub:

   ```sh
   docker compose exec relais-hub relais-hub backup
   ```

2. In `docker-compose.yml`, `image: ghcr.io/ops-lorva/relais-hub:1.2.0`, then:

   ```sh
   docker compose pull && docker compose up -d
   ```

What changes with 1.2.0:

- What an account may do depends on its **rights group** (Settings › Users › Rights groups). See [Rights groups](security.md#rights-groups).
- A migration puts each account in the group matching its role: admins in "Administrator", technicians in "Technician". Nobody loses access.
- The built-in "Technician" group may declare an SSH address and open the Web tab to a typed address. Untick these rights if you do not want them.
- You create your own groups. Management and administration rights require an account open to all sites.
- A credential's page: "Show" puts the values in the fields. Replaced values stay in "Previous values", with the date and the author. See [Site credentials](box-usage.md#site-credentials).

## From a 1.0.x

Nothing special to do: no new variable, no new port. Also read [From 1.1.0 to 1.2.0](#from-110-to-120).

1. Back up the hub:

   ```sh
   docker compose exec relais-hub relais-hub backup
   ```

2. In `docker-compose.yml`, `image: ghcr.io/ops-lorva/relais-hub:1.2.0`, then:

   ```sh
   docker compose pull && docker compose up -d
   ```

3. Upgrade the boxes: Settings › Devices, "Agent" card, version 1.1.0 (see [Boxes](#3-boxes)). Or, on a box:

   ```sh
   curl -fsSLO https://raw.githubusercontent.com/Ops-Lorva/relais/agent-1.3.0/deploy/install.sh
   sudo sh install.sh --version 1.3.0
   ```

What changes with 1.1.0:

- New **Web** tab on a box's page: the web page of a device on the site, opened by a Chromium on the box whose screen the hub shows. It needs a 1.1.0 hub and agent. See [Web](box-usage.md#web).
- The agent package recommends `chromium` and `tigervnc-standalone-server`. `install.sh` installs them. An upgrade started from the hub does not: on a box already in place, run `install.sh` again, or:

  ```sh
  sudo apt update && sudo apt install --no-install-recommends chromium tigervnc-standalone-server
  ```

  Without them, everything else works and the Web tab answers "Chromium is not installed on this box".

What changes with hub 1.0.1:

- Files delivered by sources move to Scripts › Files. The Library only keeps your documents. Old addresses redirect; nothing is moved or deleted.
- Every script launch leads to its tracking page. Output and steps arrive there as they are written.
- A script stopped by its `duree_max` ends with the reason "Maximum duration exceeded (30 min)", whatever the agent.
- "Show" displays the values of a site credential, with elevation, for any account that sees the site. Every display is logged. See [Security](security.md#trust-model).
- SSH fingerprints are shown shortened in cards, in full on hover and when copied.
- Source errors are shown in the interface language.

What changes with agent 1.0.1:

- The box goes back to the tunnel by itself after an Internet outage at the site. A 1.0.0 agent could stay on the HTTPS fallback until it restarted.
- New SSH menu: entries grouped and reordered, status lines, colours, follows the terminal size. See [SSH menu](box-usage.md#ssh-menu).
- A script's `boitier: true` parameter becomes a list of the box's interfaces on the local page and in the SSH menu. See [Scripts](scripts.md#box-interface).

## From a 0.6.x or a 0.7.0

A 0.6.1 or 0.7.0 agent remains usable with a 1.2.0 hub.

### 1. Back up

```sh
docker compose exec relais-hub relais-hub backup
docker compose exec relais-hub relais-hub backups
```

Copy the archive off the server. To roll back, restore that archive with the old image: an older hub refuses an archive made by a 1.0 hub.

### 2. Hub

In `docker-compose.yml`, `image: ghcr.io/ops-lorva/relais-hub:1.2.0`, then:

```sh
docker compose pull && docker compose up -d
docker compose logs -f relais-hub
```

From a 0.6.x, also take the `docker-compose.yml` of the `hub-1.2.0` tag if yours does not publish `2222:2222` (SSH jump host), and open that port.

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

Old addresses (`/equipment…`, `/configs…`, `/credentials`, `/profile`, `/users`, `/settings/storage`…) redirect to their new place. A configuration is never served through a redirect.

### 3. Boxes

Settings › Devices, "Agent" card:

1. Fetch version 1.3.0 in "Published versions".
2. Sign it: hub key, or payloads to sign with `relais-sign` (see [Signing](signing.md)).
3. Deploy it in stages, or box by box.

Each box checks the signature and installs. It rolls back by itself to its previous version if the new one does not start healthily.

Or, on the box:

```sh
curl -fsSLO https://raw.githubusercontent.com/Ops-Lorva/relais/agent-1.3.0/deploy/install.sh
sudo sh install.sh --version 1.3.0
```

A box not yet upgraded keeps the console, shell, scripts, tools, tunnel and jump. What needs a newer agent shows "Agent needs an update".

## From a version before 0.6

A 0.1 to 0.5 hub goes straight to 1.2.0. Migrations run in order at startup, those listed above included.

Back up first. From 0.1, copy the `relais_data` volume: `relais-hub backup` does not exist yet. Then, on top of [step 2](#2-hub):

1. Take the `docker-compose.yml` and `.env.example` of the `hub-1.2.0` tag. They publish `51820/udp` (tunnel) and `2222/tcp` (jump host), and add the `relais_backup` volume. Open both ports.
2. From 0.1, add to `.env` `RELAIS_PUBLIC_URL`, `RELAIS_WG_ENDPOINT` and `RELAIS_HOST_NETWORKS` ([Install the hub](hub-install.md#2-configuration)). `RELAIS_AGENT_URL` becomes the fallback link, in `https://`.
3. From 0.1, every account enrolls a second factor at its next sign-in. The shared technician PIN gives way to one PIN per user (My account › Field access). An admin then picks the tunnel network in Settings › Tunnel and jump host.

Boxes:

- An agent older than 0.5.0 is not updated by the hub. Update it on the box with `install.sh` ([step 3](#3-boxes)).
- An agent 0.2 installed by hand (`/usr/local/bin/relais-agent`) is taken over by the package. Its files are renamed `.avant-paquet`, its pairing is kept.
- Below 0.4.0, the hub offers neither shell nor tools on that box until it is updated.

## Behaviour changes in 1.0

**Manual TFTP upload refused outside an action** (agent 1.0.0).

- The box only accepts a TFTP write during an action waiting for it (backup, script, operation), from the targeted device.
- A `copy running-config tftp://…` typed by hand is refused.
- A 0.7 agent still accepts everything: the hub marks its uploads "Dropped over the network".
- An upload citing a run unknown to the hub is refused.

**8-digit PIN.**

- A new PIN has 8 to 12 digits.
- A shorter PIN still works. The account is asked to change it, and the admin sees it in the user list ("Short PIN").
- A 1.0 agent receives a per-box verifier, no longer the fleet-wide hash.

**SSH addresses declared by an admin.** A technician no longer declares or removes SSH addresses. They use those an admin declared (private IPv4 only).

**Hub on https at pairing.** A box refuses to pair with an `http://` hub and never tries an `http://` fallback link, unless `--insecure-http` (test bench). Check `RELAIS_PUBLIC_URL` and `RELAIS_AGENT_URL`.

**Agent packages verified by signature.** A package must be listed in the signed index of the APT repository for:

- the hub to import a version from a Release;
- the root helper to keep it for rollback;
- `install.sh --source release` to install it.

For your own packages: `RELAIS_AGENT_APT_URL` and `RELAIS_AGENT_APT_KEY_FILE`.

**Also:**

- a box without a site is open to admins only;
- the browser shell can no longer touch the firewall or interfaces;
- the `tech` account has no SSH forwarding any more;
- a 1.0 agent only relays a TCP stream to a private address;
- a sealed archive requires a passphrase of at least 12 characters.
