**English** · [Français](../fr/lite-install.md)

# Install the lite agent on an existing server

The lite agent (`relais-agent-lite`) turns a server that already has a job, a UniFi controller VM for instance, into a Relais box without a box. The hub reaches the site's devices through it over SSH and telnet, opens a shell on it and runs the network tools from it.

It **changes nothing on its host**: the server keeps its network, firewall, name, time, SSH server and updates exactly as they were. If you need serial consoles, a management Wi‑Fi or scripts, install a real box instead ([Install a box](box-install.md)).

## What it does, and what it does not

| Lite agent | Full box |
|---|---|
| one outbound HTTPS link to the hub, no WireGuard interface | WireGuard tunnel `relais0`, HTTPS as a fallback |
| SSH and telnet to the site's devices (private addresses) | same, plus the SSH jump to the box itself |
| browser shell, as an account without any right (`relais-shell`) | browser shell |
| ping, traceroute, DNS, scans and captures, if the tools are installed | same, tools installed by the package |
| CDP/LLDP neighbours on the interface of the default route | neighbours on `eth0` |
| no serial console, no management Wi‑Fi, no network profile, no settings pushed by the hub, no technician PIN or SSH keys, no file server (TFTP/HTTP), no scripts, no automatic update | all of these |
| listens on no TCP or UDP port | local page (80/443), TFTP (69), HTTP (8069) |
| never asks root anything | root helpers for the firewall, SSH, time and updates |

Orders the lite agent does not serve are answered with an error, never applied. The web screen of devices needs Chromium and Xvnc already on the host and the `relais-web` socket, which the lite package does not ship: in this version, a lite agent has no web screen.

The host's own addresses stay out of reach of the hub, as on a box: the controller's own web interface (`https://<host>:8443`) cannot be opened through Relais.

## Requirements

- **Debian 12 or 13**, **Ubuntu 22.04, 24.04 or 26.04**, `amd64` or `arm64`, with systemd.
- Outbound HTTPS from the server to the hub. Nothing incoming.
- DNS through the systemd resolver (`127.0.0.53`, the default on Ubuntu) or a DNS server that is not on the server itself: the agent may not reach anything else listening on loopback.
- About 256 MB of memory for the agent, 256 MB more per open shell; the agent is capped at half a CPU.

## 1. Pairing code

In the hub: **Devices › Add a device**, as for a box. The code looks like `XXXX-XXXX`, is valid 24 h and works once. The hub must be on `https://`.

## 2. Installation

On the server, as root:

```sh
curl -fsSLO https://raw.githubusercontent.com/Ops-Lorva/relais/agent-X.Y.Z/deploy/install-lite.sh
RELAIS_PAIRING_CODE=XXXX-XXXX sudo --preserve-env=RELAIS_PAIRING_CODE \
  sh install-lite.sh --version X.Y.Z --hub https://relais.example.com
```

The script:

- checks the system and refuses a host where the full `relais-agent` is installed;
- downloads `relais-agent-lite_X.Y.Z_<arch>.deb` from the GitHub Release, checks it against the signed index of the Relais APT repository, and installs it with `dpkg`, **without declaring any APT source**;
- writes `/etc/relais/installation.json` (`"mode": "lite"`);
- lists the missing tools, without installing them;
- pairs the agent with the hub: the code reaches the agent on its standard input, never on its command line.

Run again, it changes nothing that is already in place.

| Option | Effect |
|---|---|
| `--version X.Y.Z` | agent version (default: the latest) |
| `--deb <file>` | install a local package (offline) |
| `--apt-source` | declare the Relais APT repository and install through `apt`, for later upgrades with `apt-get install relais-agent-lite` |
| `--hostname <name>` | name announced to the hub (the server's name is never changed) |
| `--no-pair`, `--repair` | skip pairing, or pair again |
| `--uninstall` | purge the package |

### What lands on the server

- the package: `/usr/bin/relais-agent` and three units, `relais-agent-lite.service`, `relais-shell.socket` and `relais-shell@.service`;
- two system accounts without a shell or a password, in no other group: `relais` (the agent) and `relais-shell` (the browser shell);
- `/var/lib/relais` (state, token, captures) and `/etc/relais/installation.json`;
- two enabled units: `relais-agent-lite.service` and `relais-shell.socket`.

Nothing else: no file under `/etc/ssh`, `/etc/sudoers.d`, `/etc/apt` (without `--apt-source`), polkit, udev or `modules-load.d`, no other service reloaded.

### Tools

Install the ones you want with the server's own package manager; the agent finds them at its next start and tells the hub:

```sh
sudo apt-get install nmap tshark traceroute iputils-ping
sudo systemctl restart relais-agent-lite
```

## 3. Checks

In the hub, the device shows up online. Open a shell on it, an SSH session to a device of the site, a ping. On the server:

```sh
systemctl status relais-agent-lite
journalctl -u relais-agent-lite -f
```

## Upgrade and removal

- Upgrade: run `install-lite.sh --version X.Y.Z` again, or `apt-get install relais-agent-lite` if the APT source was declared. The hub never updates a lite agent.
- Removal: `sh install-lite.sh --uninstall`. It purges the package, the state, `/etc/relais` and the two accounts, only if the package created them. Then revoke the device in the hub.

## Checking that the server is untouched

`deploy/tests/host-snapshot.sh` takes a read-only snapshot of what the agent must not change: addresses, routes and rules, nftables and iptables, listening ports, host name and time, `sshd -T`, enabled units and running services, packages, sysctl, accounts and groups, the SSH, sudo, APT, polkit, udev and modules folders, loaded modules, and the files of `/etc` changed since the first snapshot.

```sh
sudo sh host-snapshot.sh before /root/snap   # before install-lite.sh
sudo sh host-snapshot.sh after /root/snap    # after install, pairing, a reboot
sh host-snapshot.sh diff /root/snap
```

Expected differences after installation: the package, the `relais` and `relais-shell` accounts and groups, the two enabled units, `/etc/relais` and `/var/lib/relais`. After `--uninstall`: none, apart from the dpkg journal.

## Limits

- With `CAP_NET_RAW` (default), the agent can capture the server's own traffic when a user with the tools right asks for a capture. To give it up (no LLDP/CDP neighbours, no SYN scans or captures any more):

  ```sh
  sudo systemctl edit relais-agent-lite
  # [Service]
  # AmbientCapabilities=
  # CapabilityBoundingSet=
  ```

- The memory, CPU and loopback limits rely on systemd's cgroup controls; on an old systemd, unknown hardening directives are ignored with a warning in the journal.

See also: [Security](security.md#lite-agent-on-a-shared-host).
