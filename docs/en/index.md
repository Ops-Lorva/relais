**English** · [Français](../fr/index.md)

# Relais 1.0 documentation

Relais gives a technician, from a browser, access to the network equipment of a client site (serial console, SSH, network) through a small box installed on site. Two pieces:

- the **hub** (`relais-hub`), a Docker container on a server you control: web interface, accounts, sites, file library, scripts, recordings;
- the **agent** (`relais-agent`), a Debian package installed on the box (Raspberry Pi): it calls the hub, never the other way round, and relays the USB consoles plugged into it.

## Where to start

| I want to… | Page |
|---|---|
| install my hub | [Install the hub](hub-install.md) |
| prepare a box and ship it to a client | [Install a box](box-install.md) |
| work on a site through a box | [Use a box](box-usage.md) |
| write and publish my own scripts | [Scripts](scripts.md), then [Signing](signing.md) |
| know what Relais protects, and what it does not | [Security](security.md) |
| go from 0.6 or 0.7 to 1.0 | [Upgrade](upgrade.md) |

Suggested order for a first deployment: hub, then one box at the workshop, then a script.

## References for contributors

- [Protocol between the agent and the hub](../protocole-agent.md) (French)
- [Debian package of the agent and APT repository](../paquet-deb.md) (French)

## Conventions

Examples use `relais.example.com` for the hub, `192.0.2.0/24` and `198.51.100.0/24` (documentation addresses) for public addresses, and `192.168.1.0/24` for a client network. Replace them with yours.
