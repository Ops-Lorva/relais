**English** · [Français](../fr/security.md)

# Security

## Trust model

**Whoever holds an admin account on the hub holds the boxes as root.** This is the model, not a flaw: the hub pushes its users' SSH keys to the boxes, opens the jump to them, and a box's `tech` account is root through `sudo`. Taking the hub, or an admin account, means taking the fleet.

A **technician** is root on the boxes of the sites open to them: their SSH key is pushed there. The **default site** is open to every technician: a box left there is within reach of each of them. Move every box to its client's site before shipping.

So protect the hub like the whole fleet: second factor for every account (enforced), few admin accounts, hub behind a TLS proxy with `RELAIS_TRUSTED_PROXIES`, host system kept up to date, backups and master key off the server.

## What each mechanism protects

| Mechanism | Protects | Does not protect |
|---|---|---|
| **Master key** (`RELAIS_MASTER_KEY`) | data at rest: database (secrets, credentials, the hub's signing key), library, recordings, scripts, backup archives. A stolen volume or archive cannot be read without the key | a running hub or a compromised host: the key is in the container's environment |
| **Offline signing** (`relais-sign`) | a compromised hub cannot make boxes run a script of its own, nor install an agent version it made | what the hub does by design: push an SSH key and jump to the box as `tech`, run an already signed script with its parameters, offer a newer already signed version. With the key on the hub (default), whoever holds the hub signs what they want |
| **Box trust** | a new publishing key only gets in signed by the previous one, or accepted on site; the root update helper keeps its own copy of the keys, which a compromised `relais` account cannot change; no lower version is installed | the first key is trusted on first use |
| **Per-box PIN verifier** | the hub only sends the box an HMAC verifier specific to it; a copied `techniciens.json` alone allows no search, and one box's verifiers are worthless on another | a **box stolen with its SD card** also yields its key: the PIN can be searched offline at the cost of argon2id (19 MiB, 2 passes, about a second per try on a Raspberry Pi; 8 digits: 10⁸ tries), and a PIN found opens technician mode on every box of that technician's sites. A 0.7 agent still receives the fleet-wide hash until it is updated |
| **PIN attempt limits** (box) | online guessing: per identifier and address, blocked after 5 failures (delay doubled up to 15 min); per address, after 10; per identifier from all addresses, slowed (1 min at most between counted tries, about 65 tries an hour); box-wide, slowed beyond 20 failures an hour. An address that already entered with this identifier in the last 30 days keeps its own budget: under a targeted attack from many addresses, the technician enters from there without waiting | a technician on a new address waits up to about a minute after the attack stops, and cannot enter while it lasts. Whoever shares that known address (same NAT) gets its budget (5 failures, then blocks up to 15 min), and these failures still count against the identifier. An attacker who rotates addresses still makes about 65 tries an hour against one identifier: a 6-digit PIN holds months, not years |
| **Management Wi‑Fi** | WPA2; no forwarding to the client's network: only the box is reachable, in client mode; technician mode requires a PIN, SSH a key | it is **common to the fleet**: whoever reads the passphrase on a stolen box joins the management Wi‑Fi of every box |
| **Secret masking** | catches the mistake of an honest script | a signed script that wants to leak a secret |

## Exposed ports

**Hub**:

| Port | Open to | Use |
|---|---|---|
| `443/tcp` (proxy) | Internet | web interface, `/api/v1/pairing`, fallback link `/agent/v1` |
| `51820/udp` | Internet | WireGuard tunnel, served by the hub process |
| `2222/tcp` | Internet | SSH jump host: it only relays to the SSH of a visible box, nothing else |
| `8470/tcp` | the proxy only | web interface of the container |
| `8444/tcp` | never published | agents, inside the tunnel; the hub checks that the source address is the box's |

**Box** (firewall `inet relais`, `drop` policy, **no forwarding** between interfaces):

| Incoming | Open |
|---|---|
| management Wi‑Fi (`wlan0`) | everything (local page, SSH) |
| client network, from a private address | ping, SSH (22), TFTP (69/udp), file HTTP (8069), local page (80→443) if the setting opens it |
| client network, from a public address | nothing |
| tunnel (`relais0`) | SSH (22) only |

The box **goes out** to the hub (tunnel UDP, fallback HTTPS), the APT repositories (Debian security updates, applied automatically; `relais-agent` package), DNS and NTP.

## What the agent relays at the client

- the **serial consoles** plugged into it;
- TCP streams requested by the hub, to a **private address** only (RFC 1918, `fc00::/7`), never the Internet: its own SSH for the jump, and the SSH addresses declared by an admin for the SSH terminal;
- signed **scripts**, which reach the client's network from the box;
- the **tools** (ping, traceroute, DNS, scan of a /22 at most, capture), bounded in time and size, on the box's networks;
- **files** staged by the hub, served read-only over TFTP and HTTP; TFTP only accepts a write during an action waiting for it, from the targeted device.

It never opens the client's network to the outside: no routing, no SSH forwarding (`-L`, `-R`, `-D`) for `tech`, nothing from the Wi‑Fi to `eth0`.

## Secrets to keep off the server

- the **master key** (password manager): without it, nothing can be read or restored;
- the **backup archives**, copied elsewhere;
- the admins' second-factor **recovery codes**;
- the **offline key** `key.relais` and its passphrase, if you use one;
- the `tech` password and the installation Wi‑Fi, shown once by `install.sh`.

## A stolen box

1. Revoke it: device page, Administration card, "Revoke". Its token and WireGuard peer are dropped at once.
2. Have the technicians of the sites it served change their PIN (My account › Field access).
3. Generate a new management Wi‑Fi password (Settings › Devices) and reprint the labels.
4. Consider what its card held as read: staged files and configurations received over TFTP less than an hour ago. Vault credentials are never written there (they stay in memory for the duration of a script).

## A compromised account

1. Disable it (Settings › Users, "Disable"): its sessions, terminals and jumps close, its SSH key leaves the boxes within a minute.
2. Reset its second factor and password before enabling it again.
3. Review Activity › Audit log and Sessions. Any account that sees a site can, under elevation, display the values of its credentials ("Show" button); each display is written to the audit log ("Revealed credential", with the credential and the site, never the value): change the values of those this account revealed.
4. A compromised **admin** account is a compromised hub: check SSH keys, declared SSH addresses, published scripts and the publishing key; change the exposed vault credentials; if the host itself may have been read, the master key and therefore all data are too.

## Reporting a vulnerability

No public issue: use the **Security** tab of the GitHub repository, "Report a vulnerability", with the component (hub or agent), the version (`relais-hub version`, `relais-agent version`), the steps and the observed effect. See [`SECURITY.md`](../../SECURITY.md). Only the latest `hub-X.Y.Z` and `agent-X.Y.Z` versions receive fixes.
