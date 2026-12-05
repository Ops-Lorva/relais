**English** · [Français](../fr/box-usage.md)

# Use a box

A box can be reached three ways:

| Through | How | For whom |
|---|---|---|
| the hub | device page in the browser; `ssh -J` jump | the site's technicians, from anywhere |
| the management Wi‑Fi | page `http://10.42.0.1`, SSH `tech@10.42.0.1` | the client (client mode) and technicians on site |
| the client's network (`eth0`) | page `https://<box address>`, SSH | technicians, from a private address |

## Device page

Devices › a device. Tabs:

| Tab | Content |
|---|---|
| Overview | state, tunnel, site, **Connections** card (consoles and declared SSH addresses), Ready to ship, Administration (site, Wi‑Fi, revocation) |
| Terminal | console, box shell, or SSH to a declared address |
| Scripts | scripts published to this box, runs |
| Tools | ping, traceroute, DNS, scan, capture, run by the box |
| Network | the box's network profiles, activation |
| History | sessions, runs, box log |

A technician only sees the boxes of their sites. Opening a terminal and sensitive actions require a recent second factor (less than 15 minutes).

## Terminal

- **Console**: one port per serial adapter (`console1`…), with the host name read from the prompt. The terminal is shared: one person has the keyboard, the others watch and can "Take control". The speed is detected automatically.
- **Shell**: a shell on the box, under a separate account (`relais-shell`): no `sudo`, no access to the agent's state, read-only system; `ping`, `traceroute`, `nmap`, `ssh`, `telnet` towards the client's network.
- **SSH to a device**: to a **declared address** of the box. Only an admin declares it (Overview, Connections, "Add an SSH address", with elevation): a private IPv4 (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`), never a name or a public address. The SSH client runs in the hub, its bytes go through the box. Credential: one of the site's credentials (its secrets never leave the hub), or typed by hand.
- **Host key**: remembered on first connection. A changed key is refused before any authentication, both fingerprints are shown, and only an admin accepts the new one. Old algorithms of old IOS versions are accepted as a last resort, and logged.

Every session is recorded and can be replayed in Activity › Sessions.

## Save a configuration

From the open console or SSH, **Save the configuration** runs the script published to this box with the `sauvegarde-config` role (the official catalogue's, see [Scripts](scripts.md)). It drops the running-config and the startup-config, stored in **Site › Files › Configurations**:

```
sw-acces-01_2026-12-05_1430.cfg           running-config
sw-acces-01_2026-12-05_1430-startup.cfg   startup-config
```

This folder is **sensitive**: downloading, sending to a box, dropping or moving a file requires an identity confirmation, and every access is logged.

A script can have the device write its configuration to the box over TFTP (`copy running-config tftp://…`). **TFTP is open for writing only during the action** waiting for it, and only to the targeted device (the connection's address, or the one the script gives). With no known address (console), the window lasts 5 minutes and admits one upload, of 8 MiB at most, held on the box until the action ends: it is handed to the hub only if the action succeeds, and if it came from one of the addresses the script then announces; otherwise it is discarded and the action fails (any address on the network could have taken that place). A `copy … tftp://` typed by hand, outside an action, is refused. An upload handed to the hub is removed from the box one hour later.

## Update IOS

Relais ships **no IOS image**: everyone brings their own, with the rights that come with them. Upload the image to the Library (or the site's Files), then, from the open console or SSH, **Update IOS**: the hub offers the scripts published to the box that take an image (the catalogue's `ios-upgrade`). The box downloads the image, checks its hashes and serves it to the device over HTTP (`8069`) or TFTP. Platform, model, ROMMON and flash space are checked by the script, on the device, at launch.

To let the client start it themselves: a prepared operation (below).

## Local page and PIN

**On the management Wi‑Fi**, `http://10.42.0.1` opens **client mode**: status lights (power, network, hub, console cable), prepared network profiles, prepared operation with its "Start" button, read-only settings.

**Technician mode**: Sign in, your name, your **PIN**. Each technician sets their PIN in My account › Field access: 8 to 12 digits (a shorter PIN from before 1.0 still works but is flagged for change). The box checks it locally, even without the hub; after five failures, the identifier is blocked for a few minutes from that client. Technician mode opens Network, Console, Files, Tools, Hub and Settings; every sign-in is reported to the hub, in the technician's name.

**On the client's network**, the page is HTTPS only, technician mode only, and only if the "Web page on the customer network" setting opens it. The certificate is self-signed: compare its fingerprint with the one on the label before typing your PIN.

## Prepared operations

A prepared operation lets the client start, with one button, a fully set-up script, typically an IOS update. Scripts › Operations, "Prepare an operation" (or "Prepare for the client" from the terminal): box, connection, `public: client` script, image, site credential, validity (1, 3 or 7 days), title shown to the client.

The box receives the operation without any secret and prepares the image. The client presses "Start" on the local page; credentials leave the hub only at that moment, so **the hub must be reachable**. The client only sees the steps, never the output. A technician can cancel an operation until it has started.

## Management Wi‑Fi

The box runs a WPA2 access point on `wlan0` (`10.42.0.1`, DHCP for clients). Before it is attached, it is the Wi‑Fi generated at installation; afterwards, the hub's, **the same for the whole fleet** (Settings › Devices). Nothing is forwarded from the Wi‑Fi to the client's network: a phone only sees the box.

An admin generates a new password in one click, and turns the Wi‑Fi off for the whole fleet or for one box (Administration card). A revoked box turns its installation Wi‑Fi back on, the only local access to attach it again.

## Fallback link

The box reaches the hub through the WireGuard tunnel (UDP). If UDP is blocked at the client, it uses the fallback link, a WebSocket over HTTPS to `RELAIS_AGENT_URL`, and retries the tunnel every 5 minutes. Everything works over both (consoles, shell, jump, scripts, files), more slowly on the fallback. The device page and the box's Hub page say which way it goes, and why.

## SSH and jump host

All technicians log in as `tech`, with the SSH public key set in My account › Field access; the hub pushes it to the boxes of their sites and removes it within a minute when access is lost. `tech` is an administrator through `sudo`. The connection lands in a menu (arrows then Enter, or the number); `ssh tech@… command`, `scp` and `sftp` skip the menu. No SSH forwarding (`-L`, `-R`, `-D`) is allowed.

| Entry | Content |
|---|---|
| Network | addresses, gateway, CDP/LLDP neighbour; profiles: new, activate on trial (the previous one returns after 90 s without confirmation), confirm |
| Console | serial ports and their speed; shared console: `~m` takes the keyboard, `~b` sends a Break, `~.` quits |
| Files | Exchange, Uploads (TFTP) and Captures folders; the `scp` command to drop or fetch a file |
| Capture, Scan | interface, duration and filter; scan profile and target (a /22 at most) |
| Hub | attachment and link state with its cause; attach to a hub (address and pairing code) |
| Shell | a `bash` shell; `exit` returns to the menu |
| Scripts | scripts of the box, run on the spot (hub unreachable included) |

A terminal too small for the menu (or the agent unreachable) gets the shell directly.

Remotely, through the hub's jump host:

```sh
ssh -J lea@relais.example.com:2222 tech@relais-07
```

My account › Field access gives the jump host's fingerprint, and "SSH config" downloads a `relais.conf` with one block per visible box (`Include ~/.ssh/relais.conf` at the top of `~/.ssh/config`, then `ssh relais-07`).

**Jump host key.** The hub draws its Ed25519 host key at first start and keeps it, sealed by the master key, in its database: it survives an update and a restore. On the first `ssh -J`, compare the `SHA256:…` fingerprint ssh shows with the one of the "SSH jump" card (My account › Field access), or beforehand:

```sh
ssh-keyscan -p 2222 -t ed25519 relais.example.com 2>/dev/null | ssh-keygen -lf -
```

`relais.conf` carries the key itself (`StrictHostKeyChecking yes`): no question, and a different key is refused. A key that changes without a reinstall of the hub is an alarm, not a formality: do not accept it before checking the card. After a hub reinstalled without restore, download `relais.conf` again (and `ssh-keygen -R '[relais.example.com]:2222'` for a plain `ssh -J`).

## Files to devices

A Library file is **staged** on a box for a chosen duration; the box checks it (SHA-512, MD5) then serves it, read-only, under its name:

```
copy http://192.168.1.3:8069/c9200.bin flash:
copy tftp://192.168.1.3/startup.cfg flash:
verify /md5 flash:c9200.bin
```

Prefer HTTP for an image: TFTP stops at 32 MiB with 512-byte blocks. On the box, the exchange folder `/srv/relais/echange` (`~tech/echange`) is for technicians (`scp`, local page).

## Revoked box

Revoked from the hub (Administration card), the box loses its tunnel and token, sets aside its identity and what it had received (deleting nothing), goes back to its installation settings and waits for a new pairing ([Install a box](box-install.md)).
