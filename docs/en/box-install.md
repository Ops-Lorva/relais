**English** · [Français](../fr/box-install.md)

# Install a box

A box is prepared at the workshop: system, agent, pairing with the hub, checks. It then goes to the client, who only has to plug it in. The box calls the hub by itself, without opening anything on the client's network.

## Hardware

- **Raspberry Pi** 4 or 5, 64-bit system (`arm64`). A Pi 3 works (`armhf` or `arm64`), more slowly. Any Debian 13 `amd64` PC works too.
- A microSD card of at least 16 GB, the model's official power supply, a case.
- One **USB serial adapter** per console to reach, with the equipment's console cable (RJ45 or USB).
  - It must show up as `/dev/ttyUSB*` or `/dev/ttyACM*`.
  - It must carry a serial number: that is what keeps the port's name (`console1`…) when it moves to another USB socket.
  - Several adapters go through a powered USB hub.
- The Pi's **built-in Wi‑Fi** (`wlan0`): it becomes the access point of the management Wi‑Fi.
- An Ethernet cable to the client's network (`eth0`).

## 1. System

Install **Raspberry Pi OS Lite 64-bit** (based on Debian 13) or **Debian 13**, with SSH enabled and an administration account. Connect the box to a network with Internet access, then log in over SSH.

## 2. Pairing code

In the hub: **Devices › Add a device**. Give a name (`relais-07`), keep the default site ("Office") and generate the code. It looks like `XXXX-XXXX`, is valid 24 h and works once.

The hub must be on `https://`. A box refuses to pair with an `http://` hub, where the code and its token would travel in clear. The `--insecure-http` option is for a test bench only.

## 3. Agent installation

On the box:

```sh
curl -fsSLO https://raw.githubusercontent.com/Ops-Lorva/relais/agent-1.6.0/deploy/install.sh
RELAIS_PAIRING_CODE=XXXX-XXXX sudo --preserve-env=RELAIS_PAIRING_CODE \
  sh install.sh --version 1.6.0 --hub https://relais.example.com
```

A code passed in the variable does not show in `ps`. `--code XXXX-XXXX` works too.

The script:

1. checks the system (Debian 13 or derivative; `arm64`, `armhf` or `amd64`);
2. installs `ca-certificates`, `curl` and `gpg` if missing;
3. adds the **signed APT repository** of Relais (`https://ops-lorva.github.io/relais/apt`, suite `stable`), then installs `relais-agent` and its dependencies with `apt-get`;
4. asks four questions: host name, time zone, SSH with password, web page from the client network;
5. generates the local web page's certificate and the label `/root/relais-etiquette.pdf`;
6. pairs the box with the hub;
7. starts the service;
8. shows the state and, **only once**, the installation Wi‑Fi and the password of the `tech` account.

Write these two secrets down before closing the terminal.

Before adding the repository, the script checks that its key has the fingerprint pinned in the script: `C1E6 F249 803D 71AE 53EF 4898 4CD4 9054 80CA DF3A`. If it differs, it stops without installing anything.

Without questions, for a batch of boxes:

```sh
RELAIS_PAIRING_CODE=XXXX-XXXX sudo --preserve-env=RELAIS_PAIRING_CODE \
  sh install.sh --version 1.6.0 --non-interactif \
  --nom-hote relais-07 --fuseau Europe/Paris --ssh-mot-de-passe non --web-reseau-client technicien \
  --hub https://relais.example.com
```

`sh install.sh --help` lists every option (their names are French). The script can be run again safely: it updates the package, keeps secrets, settings and pairing, and never deletes `/var/lib/relais`.

Other package sources:

- `--source release`: the `.deb` of the GitHub Release `agent-<version>`. It is authenticated by the signed index of the same APT repository; the Release's `SHA256SUMS`, unsigned, is not read.
- `--deb file.deb`: a local package, not verified. Fetch it on a machine where the repository is declared, which verifies it: `apt-get download relais-agent=1.0.1`.

## 4. Workshop preparation

On the box:

```sh
systemctl status relais-agent
sudo wg show relais0          # a recent "latest handshake": the tunnel answers
sudo -u relais relais-agent ports
```

In the hub:

1. **Move the box to the client's site.** Create the site in Sites if needed. Then, on the device page, Administration card: choose the site, "Move". The default site is open to every technician; in the client's site, only its technicians get in.
2. **Site network**: a template in Site › Network profiles, or a profile in the device's Network tab. Then choose the **profile planned on arrival**. On first boot without a link to the hub, the box tries it; if it fails, it falls back to DHCP on `eth0`.
3. **Consoles**: plug in a test device and open it in the Terminal tab.
4. **Ready to ship** card: it says "yes" when everything is in place, otherwise what is missing. It needs:
   - an active tunnel;
   - a client site (not the default site);
   - a network profile and a profile planned on arrival;
   - the hub's settings applied.

Print the label: name, Wi‑Fi, QR code, certificate fingerprint. Once the box is attached, it must carry the hub's management Wi‑Fi. Make it again, over SSH:

```sh
sudo -u relais relais-agent etiquette --pdf - > label.pdf
```

## 5. Shipping to the client

1. The client plugs in power, Ethernet and the console cables. Nothing to open on their side: the box goes out over UDP to the tunnel port (`51820` by default). If UDP is blocked, it goes out over HTTPS (`443`) to `RELAIS_AGENT_URL`.
2. The box shows up online in the hub, in the client's site.

## Update, re-pair, remove

- **Update**: from the hub (Settings › Devices, "Agent" card), or by running `install.sh --version X.Y.Z` again without `--hub`. See [Upgrade](upgrade.md).
- **Re-pair** (revoked box, lost token): a new code in the hub, then:

  ```sh
  RELAIS_PAIRING_CODE=XXXX-XXXX sudo --preserve-env=RELAIS_PAIRING_CODE \
    sh install.sh --reappairer --hub https://relais.example.com
  ```

  A code given with `--code` is visible in `ps` while pairing. You can also re-pair from the local web page (Hub) or the SSH menu (Hub).
- **Remove**: `sudo sh install.sh --desinstaller` removes the package. It keeps `/var/lib/relais` (identity, pairing), `/etc/relais`, `/srv/relais` and the accounts.

## Troubleshooting

```sh
journalctl -u relais-agent -f                  # agent log
journalctl -u relais-systeme                   # system settings applied (firewall, SSH, time zone)
sudo nft list table inet relais                # box firewall
nmcli connection show                          # NetworkManager relais-… connections
```

Without the `wireguard` module, or if outgoing UDP is blocked, the agent uses the fallback link and retries the tunnel every 5 minutes. The cause (`udp_bloque`, `noyau`, `config`) shows on the device page.

Next: [Use a box](box-usage.md).
