**English** · [Français](../fr/security.md)

# Security

## Trust model

**A technician who has an account is a trusted person.** They read the credentials of their sites ("Show" button), and they are root on the boxes of those sites: their SSH key is pushed there. Every credential read is written to the audit log, never the value.

**The person you do not trust has no account.** They plug the box in, or use the client mode of the local page. No credential shows there: a prepared operation receives its own from the hub when it starts, and the client only sees the steps.

**Whoever holds an admin account on the hub holds the boxes as root.** This is the model, not a flaw:

- the hub pushes its users' SSH keys to the boxes;
- it opens the jump to them;
- a box's `tech` account is root through `sudo`.

Taking the hub, or an admin account, means taking the fleet.

The **default site** is open to every technician: a box left there is within reach of each of them. Move every box to its client's site before shipping.

So protect the hub like the whole fleet:

- second factor for every account (enforced);
- few admin accounts;
- hub behind a TLS proxy, with `RELAIS_TRUSTED_PROXIES`;
- host system kept up to date;
- backups and master key off the server.

## Rights groups

What an account may do depends on its **rights group** (Settings › Users › Rights groups). An account has one group. The sites it sees are set separately, on its page.

Two groups are shipped:

- **Administrator**: every right, every site. It cannot be changed. One active account always stays in this group.
- **Technician**: the field rights, except API keys. It can be changed.

Create your own by ticking the rights you want.

| Field | What the right opens |
|---|---|
| Serial console and box shell | Terminal tab (console, shell), SSH jump |
| SSH and telnet | SSH and telnet from the Terminal tab, add an SSH or telnet address to a box (under second factor) |
| Web tab | Web tab, to any IP address the box reaches; the site's web bookmarks (sheet export, MCP) |
| Run a script, prepare an operation | Scripts tab, operations |
| Network tools and captures | Tools tab |
| Box network profile | Network tab: create, activate, retire a profile of the box |
| Site files | upload and send the files of the site |
| View passwords | "View" button of a credential or of a site's Wi‑Fi password, the credentials' browser export, typing a credential in the Web tab (with the Web tab right) |
| Replay own sessions | Activity › Sessions, their own |
| Document the site | a site's networks, Wi-Fi, equipment and racks: create, edit, remove; reserve an address; rack photos |
| API keys (AI, MCP) | profile API keys and the MCP server; with "Declare an SSH address", commands on equipment: see [API keys and MCP server](mcp.md). The shipped Technician group does not have it |

| Management | What the right opens |
|---|---|
| Replay everyone's sessions | Activity › Sessions, on the account's sites |
| Sites and site groups | create and edit sites and site groups |
| Credentials | create, edit, file, retire credentials |
| Declared addresses and profile templates | retire an address, accept a changed host key, profile templates of a site |
| Boxes | add, move, revoke a box, its management Wi‑Fi |
| Scripts | import, publish, retire; sources and publication key |
| Library | folders and documents |
| Audit log | Activity › Audit log |

| Administration | What the right opens |
|---|---|
| Users and rights groups | accounts, invitations, rights groups |
| Hub settings | settings, tunnel, notifications, box updates, backups |

Good to know:

- Management and administration rights apply to the whole hub. They require an account open to **all sites**; the account page refuses the other case. "Replay everyone's sessions" is the exception: it follows the account's sites.
- The "Users and rights groups" right covers the accounts: its holder puts another account in any group but Administrator, so can still reach every other right through an account they create. A holder who is not admin changes no administrator account (sheet, disabling, invitation, second factor), creates or extends no rights group with a right they do not hold, and does not move themselves to a group that holds one. Keep it for few people.
- Only an administrator gives the "Administrator" group, to another account or to themselves. Setting or changing an account's role or rights group asks for the second factor again, and the administrators get a "Rights changed" notification (on by default).
- A removed right applies from the next request. A terminal already open stays open until it is closed.
- Rights govern what the hub accepts. An account stays known to the boxes of its sites by its PIN of the local page, whatever its group; its SSH keys only reach them with the "Serial console and box shell" right, which the SSH jump also requires.
- The second factor asked again before a sensitive action does not depend on rights. It holds for the "Identity confirmation" window (Settings › Devices, Hub card: 15 min by default, 30 min, 1 h, 4 h or Off); a session opened with a passkey counts as revalidated for that window only, then the passkey is asked again like any second factor.
- "Off" drops the second factor before revealing a password, opening a terminal and the other sensitive actions, which are still logged; the account's security (second factors, SSH and API keys, PIN, accounts and rights groups, this setting) still asks for it, valid 15 min at least.
- Every creation or change of a group is written to the audit log, with its rights.

## What the box keeps

The box keeps **no device password** on its card. Vault credentials reach it when a script starts, stay in memory and in the script's environment for the duration of the run, and are never written. A credential typed by hand in the SSH menu or on the local page takes the same path. The local run history keeps the parameters without secrets and the last output lines, masked.

What it actually keeps, in `/var/lib/relais` (0700 folder of the `relais` account):

- its **token** for the hub and its **WireGuard private key** (`agent.json`);
- the technicians' **PIN verifiers**, specific to the box, and the key that makes them specific (`techniciens.json`, `pin_cle.bin`);
- the **management Wi‑Fi password**, common to the fleet (`reglages.json`), and the installation Wi‑Fi password (`wifi_local.json`);
- the **certificate private key** of the local page (`web/cle.pem`);
- the trusted publishing keys and the technicians' SSH public keys;
- files staged by the hub, and TFTP uploads for one hour after they are handed over;
- what `inventaire` scripts read (interfaces, VLANs);
- the **local history** of the last 50 runs: parameters without secrets and the last 200 output lines (`scripts-historique.json`). Masking there only replaces the secrets known to the hub, those passed to the script (vault, or typed by hand): an SNMP community or a password hash that the script prints while reading the device stays in clear.

The `tech` account's password is only kept as a hash, in `/etc/shadow`.

The **run folders** (`/var/lib/relais-script/executions`) are deleted as soon as the script ends, along with what it wrote there, for example a configuration it read (SNMP communities, password hashes, pre-shared keys). Nothing in them waits for the hub: the agent copies an uploaded file before the script carries on. A folder left behind by a power cut during a run is deleted after 24 hours.

**Files uploaded** by scripts (`relais_deposer`, in `/var/lib/relais/depots-executions`) are deleted as soon as the hub has accepted them. Hub unreachable, they stay until they get through, with no age limit: a backup not yet sent is never lost. Refused by the hub, they stay 24 hours for on-site diagnosis. The agent purges them at startup, then every hour. TFTP uploads from devices stay one hour at most after they are handed over to the hub, 24 hours if it refused them.

## What each mechanism protects

### Master key (`RELAIS_MASTER_KEY`)

- Protects data at rest: database (secrets, credentials, the hub's signing key), library, recordings, scripts, backup archives. A stolen volume or archive cannot be read without the key.
- Does not protect a running hub, nor a compromised host: the key is in the container's environment, or in its secret file.
- Can be changed, hub stopped: [Changing the master key](#changing-the-master-key).

### Offline signing (`relais-sign`)

- Protects: a compromised hub can neither make boxes run a script of its own, nor install an agent version it made.
- Does not protect what the hub does by design: push an SSH key and jump to the box as `tech`, run an already signed script with its parameters, offer a newer already signed version.
- With the key on the hub (default), whoever holds the hub signs what they want. See [Signing](signing.md).

### Box trust

- Protects: a new publishing key only gets in signed by the previous one, or accepted on site. The root update helper keeps its own copy of the keys, which a compromised `relais` account cannot change. No lower version is installed.
- Does not protect the first key: it is trusted on first use.

### Per-box PIN verifier

- Protects: the hub only sends the box an HMAC verifier specific to it. A copied `techniciens.json` alone allows no search. One box's verifiers are worthless on another.
- Does not protect a **box stolen with its SD card**: the card also yields the key. The PIN can then be searched offline, at the cost of argon2id: 19 MiB, 2 passes, about a second per try on a Raspberry Pi. 8 digits make 10⁸ tries. A PIN found opens technician mode on every box of that technician's sites.
- A 0.7 agent still receives the fleet-wide hash until it is updated.

### Sign-in limits (hub)

- per address: 5 password attempts a minute; 20 second-factor or revalidation attempts a minute;
- per account, whatever the address: after 5 wrong passwords in a row, each new failure holds the account back for 1 min, then 2, 4, 8, up to 15 min at most. Meanwhile even the right password gets the answer of a wrong one. A success clears the count; a day without failure forgets it;
- an address that signed in to the account in the last 30 days is not held back: under an attack from elsewhere, its owner still enters from there. A passkey sign-in is not held back either;
- per account, second factor: 5 failures within 15 min lock it for 15 min;
- the per-account counts are kept in the database: restarting the hub does not reset them. The per-address counts are in memory;
- a password reset by mailed link clears the account's password count: whoever proved the mailbox signs in at once.

### PIN attempt limits (box)

They slow down online guessing:

- per identifier and address: blocked after 5 failures, delay doubled up to 15 min;
- per address, all identifiers: blocked after 10 failures;
- per identifier, all addresses: slowed, 1 min at most between counted tries, about 65 tries an hour;
- box-wide: slowed beyond 20 failures an hour;
- an address that already entered with this identifier in the last 30 days keeps its own budget. Under a targeted attack from many addresses, the technician enters from there without waiting.

What they do not do:

- a technician on a new address cannot enter while the attack lasts, and waits up to about a minute after it stops;
- whoever shares the known address (same NAT) shares its budget: 5 failures, then blocks up to 15 min. These failures still count against the identifier;
- an attacker who rotates addresses still makes about 65 tries an hour against one identifier. A 6-digit PIN holds months, not years.

### Management Wi‑Fi

- Protects: WPA2, and no forwarding to the client's network. Only the box is reachable, in client mode. Technician mode requires a PIN, SSH a key.
- Does not protect against a stolen box: the Wi‑Fi is **common to the fleet**. Whoever reads its passphrase on the card joins the management Wi‑Fi of every box.

### Secret masking

- Catches the mistake of an honest script.
- Does not stop a signed script that wants to leak a secret.

### Browser password export

The only way a site's passwords leave the hub in bulk, as a file ([Site credentials](box-usage.md#site-credentials)).

- Under which conditions: the "View passwords" right, a site the account sees, elevation, a POST from the hub's own page. Only the credentials that the account may reveal one by one, and only user/password pairs.
- Protects: the file is built in memory for the download only (`Content-Disposition: attachment`, `Cache-Control: no-store`), never written to disk or to the hub's logs. One audit log line per export, without any value. No MCP tool and no API key reach it: an AI never reads a password.
- Does not protect: once downloaded, the file holds the passwords in clear on the technician's computer, until they delete it. A spreadsheet that opens it may run a value that starts like a formula: values are written byte for byte, for a browser's importer.

### Typing a credential in the Web tab

The Web tab's "Credentials" menu types a vault credential of the box's site into the page shown on the screen, without the technician seeing it.

- Under which conditions: the "View passwords" right (`identifiants.voir`) and the Web tab right, a site the account sees, elevation, a screen this account opened from this tab on this box, still on that site. Without "View passwords", nothing is sent to the screen, whatever the page.
- Any address: the target is the address the Web tab reached, private or public, declared on the box or not. This is a decision: the Web tab reaches any address, and typing follows it. Opening an SSH connection or running a script with a credential keeps its own rule (declared address).
- The exact target is named twice: the confirmation box shows the page's origin in full (scheme, host, port; an `http://` page's scheme stands out), and the audit log line, written before anything is typed, holds the account, the credential, the site, that origin and the box, never the value. The hub types only while the page is still of that origin.
- Does not protect: a technician with "View passwords" can type a credential into a page of their choosing, public included, as they could read it with the "View" button and type it by hand. The page may show or send what it receives.

### Commands through MCP

- Protects: a read-only line runs alone; anything else waits for a person in the hub, unless the key's owner turned Go mode on, under second factor and for 24 hours at most. Reload and boot changes, erase, configuration replacement or overwriting the saved configuration, transfers to or from the network, outputs that print secrets (an AI never reads a secret), the box's own switch port, a scripted command (EEM, kron, alias, tclsh…), a connection without a platform, Linux shell syntax and any Linux command outside the inspection allowlist always wait for a person. The platform and the credential are those a person set on the declared connection, under second factor; an AI editing the equipment record changes neither. The approver sees the lines scrubbed, and the exact text under second factor. A host key is never trusted on first use by an AI. No line is sent as the answer to a prompt; a prompt for a password, secret, key, login or user name is never answered. See [Commands on equipment](mcp.md#commands-on-equipment).
- Does not protect: the always-human list is built from known commands on known platforms and cannot be proven complete; Go mode runs accounts and AAA, vty lines, SNMP write communities, device HTTP/SCP servers, routing and spanning-tree changes, the management address and VLAN removal without a person. Turn it on only for an assistant and a session you trust, for a limited time. The classification reads the line as typed, not what the device makes of it; a Linux path is not resolved (a symbolic link may lead elsewhere). On Linux it guards against an honest mistake and is not a security boundary: give the AI an account with only the rights it needs. Output scrubbing misses an unknown syntax or an encoded secret; it knows the current values of the credentials in the box's scope, not their old values. Session recordings are raw, as for a person.

## Exposed ports

**Hub**:

| Port | Open to | Use |
|---|---|---|
| `443/tcp` (proxy) | Internet | web interface, `/api/v1/pairing`, fallback link `/agent/v1` |
| `51820/udp` | Internet | WireGuard tunnel, served by the hub process |
| `2222/tcp` | Internet | SSH jump host: it only relays to the SSH of a visible box |
| `8470/tcp` | the proxy only | web interface of the container |
| `8444/tcp` | never published | agents, inside the tunnel; the hub checks that the source address is the box's |

**Box**: firewall `inet relais`, `drop` policy, **no forwarding** between interfaces.

| Incoming | Open |
|---|---|
| management Wi‑Fi (`wlan0`) | everything (local page, SSH) |
| client network, from a private address | ping, SSH (22), TFTP (69/udp), file HTTP (8069), local page (80→443) if the setting opens it |
| client network, from a public address | nothing |
| tunnel (`relais0`) | SSH (22) only |

The box **goes out** to:

- the hub: tunnel UDP, fallback HTTPS;
- the APT repositories: Debian security updates, applied automatically, and the `relais-agent` package;
- DNS and NTP.

## What the agent relays at the client

- the **serial consoles** plugged into it;
- TCP streams requested by the hub, to a literal IP address, private or public, its routing deciding where it goes (from agent 1.7.0; before, private addresses only): its own SSH for the jump, the declared SSH addresses, the pages of the web screen rendered by the hub. Never its own addresses, its tunnels, loopback, link-local (`169.254.0.0/16`, `fe80::/10`), multicast or broadcast;
- the **web screen**: a Chromium on the box opened on a page at an IP address typed by an account with the Web tab right. It runs under a separate account (`relais-web`), without access to the agent's state or the tunnel, and reaches literal IP addresses only: a local filter refuses names, the box itself, its tunnels, loopback and link-local. Its profile is discarded on close: no typed password stays on the card. Only its screen goes up to the hub; your browser loads nothing from the device;
- signed **scripts**, which reach the client's network from the box;
- the **tools** (ping, traceroute, DNS, scan of a /22 at most, capture), bounded in time and size, on the box's networks;
- **files** staged by the hub, served read-only over TFTP and HTTP. TFTP only accepts a write during an action waiting for it, from the targeted device.

It never opens the client's network to the outside: no routing, no SSH forwarding (`-L`, `-R`, `-D`) for `tech`, and the management Wi‑Fi only goes out to the internet (public addresses, translated behind the box), never to the client's private addresses or the tunnels.

With `relais-screen` next to the hub ([Web screen on the hub side](../web-screen-hub.md)), the web screen is rendered there instead of on the box: one Chromium per session, under its own account, in a container without any network, its sandbox on. Its only way out is the hub, which carries each of its requests to the box of the session, and to no other box, by a TCP stream to a literal IP address; names are not resolved. Its developer tools, its own pages, page sources and local files are blocked, as are file choosers, downloads, printing and incognito windows; any developer tools window or browser page a shortcut opens is closed. Its profile is new for each session and thrown away at the end, its password manager and autofill off: no typed password stays. relais-screen drives each browser through its DevTools pipe, which it alone holds, for the address bar and the credentials the hub types: a credential goes from the vault to relais-screen and into the page, only while the page is still of the origin the technician confirmed, never to the technician's browser; a page that shows it shows it on the screen. The box then only relays TCP.

## Lite agent on a shared host

The lite agent ([Install the lite agent](lite-install.md)) runs on a server that has another job. The host's safety does not depend on the hub: the agent and its package guarantee it, even against a compromised hub.

- **Three locks.** The unit runs `relais-agent lite`, which only builds the hub link, the shell and tcp streams, the tools and the neighbours; `/etc/relais/installation.json` says `"mode": "lite"`, and the full service refuses to start on such a host; `install.sh` stops before any step on a host that has `relais-agent-lite` or that file.
- **Nothing to change the host with.** The package ships no root helper, sudo rule, polkit rule, SSH or APT configuration, udev rule or kernel module, and no automatic update. The agent runs as `relais` with `CAP_NET_RAW` at most: no route, interface, firewall, host name or clock change is possible, the kernel refuses it.
- **Orders refused.** Settings, network profiles, technicians, SSH keys, files to serve, scripts, operations and agent updates are answered with an error; a tunnel configuration is acknowledged and ignored. Console streams and the SSH jump to the host's own sshd are refused.
- **Packages added.** The install script installs the missing network tools (`nmap`, `tshark`, `traceroute`, `iputils-ping`) through apt, without recommended packages and without a setuid `dumpcap`; `--no-tools` only lists them. Uninstalling leaves them.
- **No listening port.** Neither TFTP, file HTTP nor the local page: only Unix sockets.
- **The host's services and data out of reach.** The hub can reach the host's services through its LAN addresses, any port, never through loopback nor the tunnels. The agent and the shell may not reach loopback (a UniFi controller's MongoDB, often without a password), apart from the systemd resolver, and do not see the controller's, MongoDB's or containers' data folders. The shell runs as `relais-shell`, without any capability, without sudo, with `/var/lib`, `/var/log`, `/srv` and `/opt` replaced by empty folders.
- **Never at the host's expense.** Memory, CPU and task caps, lowest I/O priority, first victim if memory runs out; a crash loop stops after five restarts in ten minutes.

What a compromised hub still gets on a lite host: an unprivileged shell, TCP connections to the addresses the host routes to (from agent 1.7.0, public ones too) and to the host's services by its LAN addresses, and the network tools, captures of the host's traffic included while `CAP_NET_RAW` is granted.

## Secrets to keep off the server

- the **master key**, in a password manager: without it, nothing can be read or restored;
- the **backup archives**, copied elsewhere, and the passphrase of the sealed ones;
- `.env`, `docker-compose.yml` and the reverse proxy and TLS configuration: a restore needs the same public address, or the passkeys no longer work;
- the admins' second-factor **recovery codes**;
- the **offline key** `key.relais` and its passphrase, if you use one;
- the `tech` password and the installation Wi‑Fi, shown once by `install.sh`.

## Changing the master key

`relais-hub rotate-key`, hub stopped, re-seals everything under a new master key.

What the master key seals. Every secret value and every stored file is sealed with its own AES-256-GCM key, itself wrapped by the master key in a 79-byte header. A change of key rewrites that header only:

- in the database: the key check value; the sealed settings (SMTP password, the tunnel's WireGuard private key, the jump host's SSH host key and the other secret settings); site credentials and their history; TOTP secrets; technicians' PIN verifiers and each box's PIN key; webhook addresses and secrets; secrets of library sources; queued notifications; command requests from MCP and their outputs; tool results;
- in the data folder: library, console recordings, box uploads, script outputs, captures, rack photos, agent packages, imported scripts and sources.

The hub's own publishing key is sealed by a key derived from the master key: it is re-sealed too. Kept in clear: extracted sources and the vendor list. Backup archives carry the data as they were, under the key of the day.

Procedure:

```sh
docker compose run --rm relais-hub genkey > relais_master_key.new
sudo chown 10001 relais_master_key.new && sudo chmod 600 relais_master_key.new
docker compose exec relais-hub relais-hub backup
docker compose stop relais-hub
docker compose run --rm -v "$PWD/relais_master_key.new:/run/relais_master_key.new:ro" \
  -e RELAIS_NEW_MASTER_KEY_FILE=/run/relais_master_key.new relais-hub rotate-key
```

The current key is read as usual (`RELAIS_MASTER_KEY` or `RELAIS_MASTER_KEY_FILE`), the new one from `RELAIS_NEW_MASTER_KEY_FILE` or `RELAIS_NEW_MASTER_KEY`, never from the command line. Then put the new key in place of the old one (secret file or `.env`), `docker compose up -d`, and take a backup.

- The command refuses while the hub runs, and when the current key does not open the database.
- It works on a copy of the data folder, then reads it back with the new key: free space as large as the data is needed. Only then the current data move into `avant-rotation-<date>`, in the data folder, never deleted.
- Killed halfway, it leaves a marker: the hub, the command-line tools and restores refuse to start. Run the same command again, with the same keys: it finishes.
- It prints what it re-sealed, and the objects it carried over as they were: already unreadable before, or sealed by another key. Never a key, never a value.
- The values themselves do not change. If the old key leaked with a copy of the data, change the secrets at their source: [A compromised hub](#a-compromised-hub).
- Archives made before the change still need the old key: a restore under the new one refuses them. Keep the old key as long as you keep them. To restore one: old key back in place, restore, then `rotate-key` again.
- Once the hub runs with the new key, `avant-rotation-<date>` is readable with the old key only. Remove it when you no longer need it.

## A stolen box

1. Revoke it: device page, Administration card, "Revoke". Its token and WireGuard peer are dropped at once.
2. Have the technicians of the sites it served change their PIN (My account › Field access).
3. Generate a new management Wi‑Fi password (Settings › Devices) and reprint the labels.
4. Consider what its card kept as read ([What the box keeps](#what-the-box-keeps)). In particular the configurations read by scripts: change the SNMP communities and the secrets they hold.

## A compromised account

My account › Security lists the open sessions of the account (opening, address, browser) and closes one, or all the others. A session ends after 2 hours without activity (an open terminal or screen counts as activity), 12 hours at most. Its terminals and web screens end with it: at once when it is closed there or by signing out, within a minute when it ends otherwise.

Each audit log line is also written to the hub's standard output as one JSON line (`RELAIS_AUDIT_STDOUT`, on by default). Send it to a log collector outside the hub: what was already sent stays, even if the hub is taken over later.

1. Disable it (Settings › Users, "Disable"). Its sessions, terminals and jumps close; its SSH keys, API keys and SSH config token are revoked. Its SSH keys leave the boxes within a minute.
2. Reset its second factor and password before enabling it again. Enabling it does not bring its keys back: they stay listed as "Revoked" in its profile, and its owner adds them again.

A password reset by mailed link and a second factor reset also revoke the account's SSH keys, API keys and SSH config token.
3. Review Activity › Audit log and Sessions. Every display of a credential is written there ("Revealed credential", with the credential and the site), and every browser export ("Exported passwords for a browser", with the site). Change the values of those this account revealed or exported.
   Sign-ins with the password, refused sign-ins and second factor revalidations are written there with the client's address; so are refused box tokens and pairing codes, refused API calls, and keys refused by the SSH jump host. Refused attempts are written at most once per address and per minute, 60 per minute in all: a flood of requests does not fill the database.
4. A compromised **admin** account is a compromised hub:
   - check SSH keys, declared SSH addresses, published scripts and the publishing key;
   - change the exposed vault credentials;
   - if the host itself may have been read, so has the master key, and therefore all data: see [A compromised hub](#a-compromised-hub).

## A compromised hub

Whoever held the host, or an admin account, may have read the master key and every secret, and acted with the hub's rights. In this order:

1. **Keep the evidence** before changing anything: `docker compose logs relais-hub`, what your log collector received from the audit output, a backup (`relais-hub backup`) kept offline.
2. **The host.** If the server itself was reached, install a new one and restore a backup onto it ([Restore](hub-install.md#7-restore)), choosing an archive from before the intrusion if you can date it.
3. **The master key**: `relais-hub rotate-key` ([Changing the master key](#changing-the-master-key)). It makes a stolen copy of the volume or of future archives useless; it does not change the secrets the hub holds, which follow.
4. **Accounts.** There is no button to close every session at once. For each account: disable then enable it (Settings › Users), which closes its sessions, terminals and jumps and revokes its SSH keys, API keys and SSH config token; reset its second factor (Settings › Users, or `relais-hub reset-2fa <email>`); have its owner set a new password, enrol a factor again and draw new recovery codes. Check that no account was added.
5. **API keys** and **SSH keys**: their owners create new ones (My account); check the declared SSH addresses.
6. **Boxes.** Revoke each box (device page, "Revoke"), then pair it again with a new code ([Re-pair](box-install.md#update-re-pair-remove)): its token and tunnel peer are dropped, it gets a new token. Generate a new management Wi‑Fi password (Settings › Devices) and reprint the labels.
7. **Publishing key.** With the key on the hub, the intruder could sign scripts and agent packages. Move to an offline key ([Signing](signing.md)); review the published scripts. Boxes take a new key signed by the previous one, or accepted on site.
8. **Webhook secrets** (Settings › Notifications, each webhook), the **SMTP password** and the **secrets of library sources**: change them at the service first, then in the hub.
9. **Stored credentials**: change on the equipment every password, key and community the hub held, then in the hub. An intruder on the host read them all, not only those the audit log shows as revealed.

The hub's WireGuard key and the jump host's SSH host key keep their value: no command regenerates them in this version. Step 3 re-seals them; whoever read them can still impersonate the hub to a box whose traffic they intercept, or the jump host to a technician.

To check: the audit log shows "Changes the master key", the disabled and enabled accounts, the reset factors; each box comes back online after its re-pairing; each webhook answers its test ("Send a test"); `docker compose logs relais-hub` shows the start without error.

What cannot be undone: what was read (credentials, recordings, library, configurations) stays known until changed at its source; commands, scripts and transfers run on the boxes during the intrusion happened; what the publishing key signed stays valid on the boxes until it is replaced; archives and `avant-rotation-` folders stay readable with the old key.

## Reporting a vulnerability

No public issue. Use the **Security** tab of the GitHub repository, "Report a vulnerability", with:

- the component: hub or agent;
- the version: `relais-hub version`, `relais-agent version`;
- the steps and the observed effect.

See [`SECURITY.md`](../../SECURITY.md). Only the latest `hub-X.Y.Z` and `agent-X.Y.Z` versions receive fixes.
