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

- **Overview**: state, tunnel, site. **Connections** card (consoles and declared SSH addresses), Ready to ship card, Administration card (site, Wi‑Fi, revocation).
- **Terminal**: console, box shell, or SSH to a declared address.
- **Web**: the web page of a device on the site, opened by the box.
- **Scripts**: scripts published to this box, runs.
- **Tools**: ping, traceroute, DNS, scan, capture, run by the box.
- **Network**: the box's network profiles, activation.
- **History**: sessions, runs, box log.

A technician only sees the boxes of their sites. Opening a terminal and sensitive actions require a recent second factor (within the hub's "Identity confirmation" setting).

## Terminal

- **Console**: one port per serial adapter (`console1`…), with the host name read from the prompt. The speed is detected automatically. The terminal is shared: one person has the keyboard, the others watch and can "Take control".
- **Shell**: a shell on the box, under a separate account (`relais-shell`). No `sudo`, no access to the agent's state, read-only system. `ping`, `traceroute`, `nmap`, `ssh`, `telnet` towards the client's network.
- **SSH to a device**: to a **declared address** of the box. The SSH client runs in the hub; its bytes go through the box. Credential: one of the site's credentials (its secrets never leave the hub), or typed by hand.
- **Host key**: remembered on first connection. A changed key is refused before any authentication. Both fingerprints are shown, and accepting the new one takes the "Declared addresses" right. Old algorithms of old IOS versions are accepted as a last resort, and logged.

Declaring an SSH address takes the "SSH and telnet" right (the shipped Technician group has it): Overview, Connections, "Add an SSH address", with elevation. It is an IP address, IPv4 or IPv6, private or public, that the box reaches by its routing (agent 1.7.0 or later; an older agent only reaches private addresses); never a name, loopback, link-local or multicast.

## Web

The Web tab opens the web interface of a device on the site (switch, firewall, access point) without a VPN or port forwarding. Type its address (`192.168.1.1`, `https://10.0.0.2:8443/`), then "Open".

The page is not loaded in your browser. A Chromium runs on the box, and the hub shows its screen: you click and type as if you were on site. "Back" and "Reload" act on that browser.

- **Addresses**: any IP address the box reaches, private or public, over `http` or `https`; the box's routing decides (a public address needs agent 1.7.0 or later). No name, no credentials in the address. The browser does not reach the box itself, its tunnels, loopback nor link-local. Names are not resolved: what a page loads by name (fonts, scripts from a CDN) stays out.
- **Certificates**: self-signed device certificates are accepted without a warning.
- **Nothing is kept**: the browser starts on an empty profile, discarded on close along with typed passwords, cookies and downloads.
- **No files** when the screen is rendered next to the hub: nothing to upload to a device (firmware) and nothing to download from it.
- **One screen at a time** per box. It closes after 30 minutes without keyboard or mouse, and after 8 hours at the latest.
- **Moved box**: when the box goes to another site (or back to the office), its screen closes at once, with its cookies, storage and history.

When the screen is rendered next to the hub (`relais-screen`), the bar is the screen's own:

- the address field shows the full address of the page, `http://` or `https://` included, and follows every page change (redirection, link, page that changes its address by itself); "Certificate not verified" marks an https page whose certificate the browser could not check;
- ←, →, ↻ (✕ while a page loads) act on that browser; an address typed there opens in the same screen;
- **Bookmarks** lists the site's bookmarks, the same for every box and every account of the site, and the addresses of its device sheets. "Add this page" and × need the "Document the site" right;
- **Credentials** (with the "View passwords" right, under elevation like Show) lists the site's credentials holding a password, those attached to the device of the page first. After a confirmation that names the target address, the hub types the user name and password into the page's login form. The hub never sends the password to your browser (a page that shows it, through a "show password" button, shows it on the screen); the journal records who, which credential and which address, never the value.
- **Log**: each opening is written to the box log, with the target address. The screen is not recorded.

Opening a screen requires a recent second factor, like a terminal. The box needs Chromium and `tigervnc-standalone-server`: the install script sets them up. On a small box (1 GB of memory), heavy interfaces are slow; the browser is capped at 512 MB so it never disturbs the agent.

Every session is recorded and can be replayed in Activity › Sessions.

## Site credentials

Site › Credentials lists the site's credentials. Their values show as ●●●●.

- **Show** displays the values (user, password, enable, SNMP, private SSH key if stored), each with a Copy button. Open to any account that sees the site, with elevation.
- **Hide**, or 30 seconds, puts the ●●●● back and removes the values from the page.
- Every display is written to the audit log: who, the credential, the site. Never the value.
- Creating, editing and removing a credential require the "Credentials" right. See [Rights groups](security.md#rights-groups).

**Export** downloads the site's logins as a file a browser's password manager imports, so that it fills the right login on each equipment's web page. Same right as **Show** ("View passwords"), with elevation. Pick the format:

- Chrome, Edge, Brave, Opera;
- Firefox;
- Safari, Apple Passwords.

What goes in the file:

- only credentials that hold both a user and a password; SNMP communities, SSH keys and enable passwords stay in the hub;
- one row per address of each equipment record attached to the credential (its address, its interfaces, its ports), named "site – equipment";
- per address, one row per web port the last port scan of its network found open (80, 443, 8080, 8443…); none known, `https://` and `http://`;
- a credential attached to no equipment with an address is left out.

The file is built for the download only and never kept on the hub. Every export is written to the audit log ("Exported passwords for a browser"): who, the site, the format, the number of credentials, rows and left out. Never a value. Values are written as they are: the file is for a browser, do not open it in a spreadsheet, and delete it once imported.

On a credential's page:

- **Show** puts the values in the fields, in clear, with elevation. **Hide** turns them back into dots. Once the values are in the fields, an emptied field is cleared on save.
- Without "Show", a field left empty keeps its value; the "Clear" box removes it.
- **Previous values**: every replaced or cleared value stays there, with the date and the author of the change. "Show" displays them, with elevation; it is written to the audit log.

Why it is open: see [Security](security.md#trust-model).

## Run a script

From the terminal (Run a script), the device's Scripts tab, the Scripts section or a script's page. After "Run", the hub opens the run's **tracking page** (`/executions/{id}`):

- steps turn green one by one;
- output arrives as it is written. Each finished step is written into it in turn: `✓ label · message`, or `✗` on failure;
- a script stopped by its maximum duration fails with the reason "Maximum duration exceeded (30 min)".

Writing a script: [Scripts](scripts.md).

## Save a configuration

From the open console or SSH, **Save the configuration** runs the script published to this box with the `sauvegarde-config` role (the official catalogue's). It drops the running-config and the startup-config into **Site › Files › Configurations**:

```
sw-acces-01_2026-12-05_1430.cfg           running-config
sw-acces-01_2026-12-05_1430-startup.cfg   startup-config
```

This folder is **sensitive**. Downloading, sending to a box, dropping or moving a file requires an identity confirmation. Every access is logged.

A script can have the device write its configuration to the box over TFTP (`copy running-config tftp://…`). **TFTP is open for writing only during the action** waiting for it:

- only for the targeted device: the connection's address, or the one the script gives;
- with no known address (console), the window lasts 5 minutes and admits one upload of 8 MiB at most. The box holds it until the action ends. It hands it to the hub only if the action succeeds and the upload came from an address the script then announces. Otherwise it discards it and the action fails: any address on the network could have taken that place;
- a `copy … tftp://` typed by hand, outside an action, is refused;
- an upload handed to the hub is removed from the box one hour later.

## Update IOS

Relais ships **no IOS image**. Everyone brings their own, with the rights that come with them.

1. Upload the image to the Library, or to the site's Files.
2. From the open console or SSH, **Update IOS**. The hub offers the scripts published to the box that take an image (the catalogue's `ios-upgrade`).
3. The box downloads the image, checks its hashes and serves it to the device over HTTP (`8069`) or TFTP.

The script checks at launch, on the device: platform, model, ROMMON, flash space.

To let the client start it themselves: a [prepared operation](#prepared-operations).

## Local page and PIN

**On the management Wi‑Fi**, `http://10.42.0.1` opens **client mode**:

- status lights: power, network, hub, console cable;
- prepared network profiles;
- prepared operation, with its "Start" button;
- read-only settings.

**Technician mode**: Sign in, your name, your **PIN**. It opens Network, Console, Files, Tools, Hub and Settings.

- Each technician sets their PIN in My account › Field access: 8 to 12 digits. A shorter PIN from before 1.0 still works but is flagged for change.
- The box checks it locally, even without the hub.
- After five failures, the identifier is blocked for a few minutes from that client.
- Every sign-in is reported to the hub, in the technician's name.

**Security key**: a passkey registered on the hub (My account › Security), such as a YubiKey, opens technician mode without typing the PIN. Plug it into the box, choose "Enter with the security key" and touch it within 30 seconds; the box checks it against the public key the hub sent. The session closes once the key has been removed for longer than the hub setting "Security key removed from the device".

**On the client's network**, the page only exists if the "Web page on the customer network" setting opens it. It is HTTPS only, technician mode only. The certificate is self-signed: compare its fingerprint with the one on the label before typing your PIN.

## Prepared operations

A prepared operation lets the client start, with one button, a fully set-up script, typically an IOS update.

1. Scripts › Operations, "Prepare an operation" (or "Prepare for the client" from the terminal).
2. Choose: box, connection, `public: client` script, image, site credential, validity (1, 3 or 7 days), title shown to the client.
3. The box receives the operation without any secret and prepares the image.
4. The client presses "Start" on the local page. Credentials leave the hub only at that moment: **the hub must be reachable**.

The client only sees the steps, never the output. A technician can cancel an operation until it has started.

## Management Wi‑Fi

The box runs a WPA2 access point on `wlan0` (`10.42.0.1`, DHCP for clients).

- Before it is attached, it is the Wi‑Fi generated at installation.
- Afterwards, it is the hub's, **the same for the whole fleet** (Settings › Devices).
- The Wi‑Fi gives internet access when the box has it, through its uplink. Nothing is forwarded to the client's network (private addresses): a phone only sees the box there.

An admin generates a new password in one click. They turn the Wi‑Fi off for the whole fleet, or for one box (Administration card). A revoked box turns its installation Wi‑Fi back on: it is the only local access to attach it again.

## Fallback link

The box reaches the hub through the WireGuard tunnel (UDP). If UDP is blocked at the client, it uses the fallback link: a WebSocket over HTTPS to `RELAIS_AGENT_URL`.

- On the fallback, it retries the tunnel every 5 minutes.
- After an Internet outage at the site, it goes back to the tunnel by itself as soon as the network returns.
- Everything works over both paths (consoles, shell, jump, scripts, files), more slowly on the fallback.
- The device page and the box's Hub page say which way it goes, and why.

## SSH and jump host

All technicians log in as `tech`, with the SSH public key set in My account › Field access.

- The hub pushes that key to the boxes of their sites. It removes it within a minute when access is lost.
- `tech` is an administrator through `sudo`.
- `ssh tech@… command`, `scp` and `sftp` skip the menu.
- No SSH forwarding (`-L`, `-R`, `-D`) is allowed.

Key fingerprints are shown shortened, for example `SHA256:RMIffPnaTdv…Zc4MQ`. The full fingerprint appears on hover and is copied in full.

### SSH menu

An interactive connection lands in a menu. Choose with the arrows then Enter, or with the number. `q` goes back or quits.

```
 relais-07                                                        v1.0.1

 ● Hub      online · tunnel
 ● Network  workshop 192.0.2.20
 ● Console  console1 SW-J5

 Equipment
 ▌1 Console       1 port
  2 Scripts            2
  3 Files

 Network
  4 Profiles    workshop
  5 Scan
  6 Capture

 Box
  7 Hub
  8 Shell

 ↑↓ Enter · 1-8 · q quit
```

At the top, three status lines: hub, network, console. The dot is green when all is well, orange for a profile on trial, red for an offline hub, a network without an address or a silent device.

The entries:

- **Console**: serial ports and their speed. Shared console: `~m` takes the keyboard, `~b` sends a Break, `~.` quits.
- **Scripts**: scripts of the box, run on the spot, hub unreachable included. Also: recent runs, upload of a local script, pending keys.
- **Files**: Exchange, Uploads (TFTP) and Captures folders. The `scp` command to drop or fetch a file.
- **Profiles**: addresses, gateway, CDP/LLDP neighbour. New profile; activate: from the local page, the profile applies at once, with no trial and no rollback (agent 1.4.0). Activated from the hub, it stays on trial: the previous one returns after 90 s if the box does not reach the hub.
- **Scan**: scan profile and target (a /22 at most).
- **Capture**: interface, duration and filter.
- **Hub**: attachment and link state, with its cause. Attach to a hub (address and pairing code).
- **Shell**: a `bash` shell. `exit` returns to the menu.

The menu follows the terminal size and redraws when it changes. It stays readable without colour (`NO_COLOR`, `TERM=dumb`) and in ASCII outside a UTF-8 locale. A terminal too small for the menu, or an unreachable agent, gets the shell directly.

### Jump through the hub

Remotely:

```sh
ssh -J lea@relais.example.com:2222 tech@relais-07
```

My account › Field access gives the jump host's fingerprint. "SSH config" there downloads a `relais.conf`, with one block per visible box:

1. Add `Include ~/.ssh/relais.conf` at the top of `~/.ssh/config`.
2. Then `ssh relais-07`.

Adding an SSH key there, and drawing the token that fetches `relais.conf` with `curl`, ask for the second factor again. Each key added mails its owner.

**Jump host key.** The hub draws its Ed25519 host key at first start. It keeps it in its database, sealed by the master key: it survives an update and a restore.

On the first `ssh -J`, compare the `SHA256:…` fingerprint ssh shows with the one of the "SSH jump" card (My account › Field access). Or, beforehand:

```sh
ssh-keyscan -p 2222 -t ed25519 relais.example.com 2>/dev/null | ssh-keygen -lf -
```

`relais.conf` carries the key itself (`StrictHostKeyChecking yes`): no question, and a different key is refused.

A key that changes without a reinstall of the hub is an alarm, not a formality. Do not accept it before checking the card. After a hub reinstalled without restore:

- download `relais.conf` again;
- for a plain `ssh -J`: `ssh-keygen -R '[relais.example.com]:2222'`.

## Files to devices

A Library file is **staged** on a box, for a chosen duration. The box checks it (SHA-512, MD5), then serves it read-only, under its name:

```
copy http://192.168.1.3:8069/c9200.bin flash:
copy tftp://192.168.1.3/startup.cfg flash:
verify /md5 flash:c9200.bin
```

Prefer HTTP for an image: TFTP stops at 32 MiB with 512-byte blocks.

On the box, the exchange folder `/srv/relais/echange` (`~tech/echange`) is for technicians (`scp`, local page).

## Revoked box

Revoked from the hub (Administration card), the box:

- loses its tunnel and token;
- sets aside its identity and what it had received, deleting nothing;
- goes back to its installation settings;
- waits for a new pairing ([Install a box](box-install.md#update-re-pair-remove)).
