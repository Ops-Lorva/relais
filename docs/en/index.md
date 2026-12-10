**English** · [Français](../fr/index.md)

# Relais 1.0 documentation

Relais gives a technician, from a browser, access to the network equipment of a client site (serial console, SSH, network). It goes through a small box installed on site. Two pieces:

- the **hub** (`relais-hub`): a Docker container on a server you control. Web interface, accounts, sites, file library, scripts, recordings.
- the **agent** (`relais-agent`): a Debian package installed on the box (Raspberry Pi). It calls the hub, never the other way round, and relays the USB consoles plugged into it.

<p align="center"><img src="../img/schema-en.svg" alt="Diagram: the technician reaches the hub over HTTPS; the box, on the client site, opens an outbound tunnel to the hub and reaches the client's consoles and network." width="900"></p>

## Where to start

| I want to… | Page |
|---|---|
| install my hub | [Install the hub](hub-install.md) |
| prepare a box and ship it to a client | [Install a box](box-install.md) |
| use an existing server (UniFi controller…) as a box, without changing it | [Install the lite agent](lite-install.md) |
| work on a site through a box | [Use a box](box-usage.md) |
| document a site: networks, equipment, racks | [Documenting a site](site-doc.md) |
| give an AI read access to the sites' documentation | [API keys and MCP server](mcp.md) |
| write and publish my own scripts | [Scripts](scripts.md), then [Signing](signing.md) |
| know what Relais protects, and what it does not | [Security](security.md) |
| go to 1.0.1, or from a 0.x to 1.0 | [Upgrade](upgrade.md) |
| know what was checked before 1.0.0 | [1.0.0 acceptance tests](../fr/recette-v1.md) (French) |

For a first deployment: the hub, then one box at the workshop, then a script.

## References for contributors

- [Protocol between the agent and the hub](../protocole-agent.md) (French)
- [Debian package of the agent and APT repository](../paquet-deb.md) (French)

## Conventions

In the examples:

- `relais.example.com` is the hub;
- `192.0.2.0/24` and `198.51.100.0/24` (documentation addresses) are public addresses;
- `192.168.1.0/24` is a client network.

Replace them with yours.
