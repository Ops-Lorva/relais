<p align="center"><b>English</b> · <a href="README.fr.md">Français</a> · <a href="README.es.md">Español</a></p>

# Relais

**Self-hosted remote access to your clients' network equipment: serial console, SSH and device web pages, through a small box left on site, or a lite agent on a server already there.**

For IT service providers and network technicians who look after many client sites.

Relais is self-hosted and made of two parts: a **hub**, which you install on your server, and an **agent** on the client site. The agent comes in two forms: a **box** (Raspberry Pi) that anyone can plug in, or the **lite agent**, installed on a server the site already has, when no box can be sent. Either one calls your hub, and your technicians work from their browser. No VPN into the client network, nothing to open on their side.

<p align="center"><img src="docs/img/schema-en.svg" alt="Diagram: the technician reaches the hub over HTTPS; the box, on the client site, opens an outbound tunnel to the hub and reaches the consoles and the client network." width="900"></p>

The agent always calls the hub, never the other way round.

## Box or lite agent

| | Box | Lite agent |
|---|---|---|
| Runs on | a dedicated Raspberry Pi | a server that already has a job (amd64, arm64) |
| Link to the hub | WireGuard tunnel, HTTPS as fallback | outbound HTTPS only |
| SSH and telnet to the site's equipment, shell, network tools, neighbours | yes | yes |
| Device web interfaces | yes | yes, rendered by the hub |
| Network survey for the site documentation | yes | yes |
| Serial console | yes | no |
| Scripts, file server (TFTP/HTTP), network profiles, self-update | yes | no |
| Management Wi-Fi, local page, client and technician modes | yes | no |
| Changes on its host | it is its own system | none: no listening port, nothing asked of root |

Below, "box" also stands for a server running the lite agent, within these limits.

## Screenshots

<table>
<tr><td align="center" valign="top"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/img/screens/topology-dark.png"><img src="docs/img/screens/topology-light.png" alt="Topology of a site, racks in levels" width="440"></picture><br><sub>A site's topology, rack by rack</sub></td><td align="center" valign="top"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/img/screens/terminal-dark.png"><img src="docs/img/screens/terminal-light.png" alt="Terminal in the browser on a box" width="440"></picture><br><sub>Terminal in the browser, through the box</sub></td></tr>
<tr><td align="center" valign="top"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/img/screens/site-overview-dark.png"><img src="docs/img/screens/site-overview-light.png" alt="Overview of a site" width="440"></picture><br><sub>A site: networks, equipment, racks</sub></td><td align="center" valign="top"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/img/screens/networks-dark.png"><img src="docs/img/screens/networks-light.png" alt="Address plan of a network" width="440"></picture><br><sub>A network and its address plan</sub></td></tr>
<tr><td align="center" valign="top"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/img/screens/rack-dark.png"><img src="docs/img/screens/rack-light.png" alt="Front view of a rack" width="440"></picture><br><sub>A rack, front view</sub></td><td align="center" valign="top"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/img/screens/mcp-request-dark.png"><img src="docs/img/screens/mcp-request-light.png" alt="Command requested by an AI assistant, waiting for approval" width="440"></picture><br><sub>A command asked by an AI assistant, waiting for a person</sub></td></tr>
</table>

## What you do with it

**From the hub, remotely**

- **Terminal in the browser**: serial console, box shell, SSH to an address of the site. Console sessions are recorded and can be replayed.
- **Device web interfaces**: the page of a switch or firewall on the site, opened in a browser that runs on the hub, through the box, and shown in your own. No VPN, and nothing kept on the box.
- **Maintenance from the terminal**: save the configuration, update IOS, run a script.
- **Signed scripts**: an official catalogue ([`relais-library`](https://github.com/Ops-Lorva/relais-library)) and your own, run on the box with a generated form and live progress.
- **Network tools**: ping, traceroute, DNS, scan, capture, started from the box page.
- **Sites**: files and saved configurations of the site, equipment credentials (encrypted, viewable after a second factor, every view logged), access per site or per group of sites.
- **Site documentation**: networks and Wi-Fi with their load, reserved addresses, equipment and their ports with native and tagged VLANs, links between ports through patch panels, a topology view, racks with a front view and photos. Entered by hand; a network survey from the box, on demand or scheduled nightly, lists what it sees, and you choose what becomes a record.
- **Client accounts**: invite a customer by e-mail from a site's Access tab. They read the documentation and the topology of the sites granted to them, and nothing else: no credential, box, file, session or setting.
- **MCP server for AI assistants**: an API key per user, carrying that user's rights. The assistant reads the site documentation and writes it (networks, equipment, ports and VLANs, links, files), and runs commands on the site's equipment through the box: read-only ones at once, the others after a person approves them in the hub, or directly in Go mode turned on by the key's owner; reload, erase and the like always wait for a person. It never gets a credential value. See [`docs/en/mcp.md`](docs/en/mcp.md).
- **Library**: your documents and images, sent to a box in one click.
- **Device models**: follow a brand in the settings and its models come with their ports, rack height and front and rear images, from the community [NetBox Device Type Library](https://github.com/netbox-community/devicetype-library).
- **Fleet**: network profiles, settings and updates of the boxes driven from the hub.
- **SSH jump**: `ssh -J` through the hub to the box, with your keys.
- **Notifications** by e-mail or webhook: box offline and back online, a command waiting for approval, rights changed, a failed backup, and more.
- **Backups**: a complete archive every day, 7 kept by default, each one read back after it is written.

**On site, on the box**

- **Management Wi-Fi and local web page**, designed for a phone.
- **Client mode**: the person on site follows steps and starts a prepared operation (an IOS update, for instance) without ever seeing a credential.
- **Technician mode**: personal username and PIN, checked on the box even without the hub; or, without a PIN, a security key (YubiKey) registered as a passkey in the hub, plugged into the box and touched.
- **SSH menu**: network, console, files, scripts, capture, scan.

**Security**

- Mandatory second factor (TOTP or passkeys), asked again before sensitive actions: revealing a credential, adding an SSH key, changing rights or backup settings.
- Wrong passwords are slowed down per account; the limits survive a restart.
- Your open sessions are listed in your profile and can be closed; an idle session ends after 2 hours, with its terminals and web screens.
- A password reset, a second-factor reset or disabling an account revokes its SSH keys, API keys and SSH config tokens. API keys can expire.
- Forgotten password: a single-use link sent by e-mail, valid one hour, when SMTP and the public URL are set.
- Rights groups: you decide what each account may do, right by right.
- Audit log of sign-ins, refusals, elevations and every credential view, also written to standard output as JSON for an outside log collector.
- Hub data encrypted with a master key that you keep; `relais-hub rotate-key` changes it.
- The hub container runs without capabilities, on a read-only root; the web-screen browser has no network.
- Scripts and agent updates verified by signature.
- The box keeps no equipment password.

The trust model, what each mechanism protects and what it does not: [`docs/en/security.md`](docs/en/security.md).

## Installation

### 1. The hub

You need Docker with Compose v2, a domain name served over HTTPS by a reverse proxy, UDP port 51820 (box tunnel) and TCP port 2222 (SSH jump host) open.

```sh
mkdir relais && cd relais
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.33.11/docker-compose.yml
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.33.11/.env.example
curl -fL --create-dirs -o deploy/hub/screen-seccomp.json https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.33.11/deploy/hub/screen-seccomp.json
cp .env.example .env && chmod 600 .env
echo "RELAIS_MASTER_KEY=$(openssl rand -base64 32)" >> .env
# edit .env: RELAIS_PUBLIC_URL and RELAIS_TRUSTED_PROXIES
# proxy on this machine: uncomment "127.0.0.1:8470:8470" in docker-compose.yml
docker compose up -d
docker compose logs relais-hub | grep "jeton d'installation" | tail -n 1
```

Open `https://relais.example.com/setup`, paste the setup token (the log line reads « jeton d'installation ») and follow the wizard.

**Keep the master key off the server.** Without it, nothing the hub stores can be read back.

Reverse proxy, variables, backups, restore: [`docs/en/hub-install.md`](docs/en/hub-install.md).

### 2. A box

On Debian 13 or Raspberry Pi OS 13, with a pairing code created in the hub (Devices › Add a device):

```sh
curl -fsSL https://raw.githubusercontent.com/Ops-Lorva/relais/agent-1.6.2/deploy/install.sh \
  | sudo sh -s -- --version 1.6.2 --hub https://relais.example.com --code XXXX-XXXX
```

The script adds the signed Relais APT repository and installs the `relais-agent` package.

Preparing a box and shipping it to a client: [`docs/en/box-install.md`](docs/en/box-install.md).

### 3. Or the lite agent, on a server you already have

For a server that already has a job: amd64 or arm64, Debian 12 or 13, Ubuntu 22.04 to 26.04. Outbound HTTPS only, no listening port, nothing changed on the host. What it does and does not do: the table above.

Installation: [`docs/en/lite-install.md`](docs/en/lite-install.md).

## Documentation

| I want to… | Page |
|---|---|
| install my hub | [Install the hub](docs/en/hub-install.md) |
| prepare a box | [Install a box](docs/en/box-install.md) |
| work on a site | [Use a box](docs/en/box-usage.md) |
| document a site | [Documenting a site](docs/en/site-doc.md) |
| connect an AI assistant | [API keys and MCP server](docs/en/mcp.md) |
| use a server I already have | [Lite agent](docs/en/lite-install.md) |
| write and publish my scripts | [Scripts](docs/en/scripts.md), [Signing](docs/en/signing.md) |
| understand what Relais protects | [Security](docs/en/security.md) |
| upgrade | [Upgrade](docs/en/upgrade.md) |

For contributors (in French): [agent–hub protocol](docs/protocole-agent.md), [Debian package and APT repository](docs/paquet-deb.md).

## Versions

The hub and the agent are released separately:

| Tag | Publishes |
|---|---|
| `hub-X.Y.Z` | the images `ghcr.io/ops-lorva/relais-hub:X.Y.Z` and `ghcr.io/ops-lorva/relais-screen:X.Y.Z` |
| `agent-X.Y.Z` | the `relais-agent` package (arm64, armhf, amd64), the `relais-agent-lite` package (amd64, arm64), the binaries and `relais-sign` |

There is no `latest` image: pin the version in `docker-compose.yml`. An older agent keeps working with a newer hub; upgrade the hub first.

## Development

```sh
make test    # go vet and go test
make build   # bin/relais-hub
make image   # hub Docker image
make agent   # agent binaries
```

Go 1.27 or later.

## Credits

Equipment models, their ports and their images come from the [NetBox Device Type Library](https://github.com/netbox-community/devicetype-library), maintained by the NetBox community and published under CC0 1.0. The hub downloads them from that repository for the brands you choose to follow. Thank you to its contributors.

## Security and licence

To report a vulnerability, see [`SECURITY.md`](SECURITY.md); please do not open a public issue.

MIT, see [`LICENSE`](LICENSE).
