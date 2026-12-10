**English** · [Français](../fr/mcp.md)

# API keys and MCP server

The hub serves the MCP protocol (Model Context Protocol) on `/mcp`. An AI connected to it reads the documentation of the sites its key's account sees: sites, networks, equipment, ports, topology, racks, file lists. It writes nothing.

A key carries the rights and sites of its account, nothing more. What never comes out:

- credential values: an equipment record gives the **name** of its credential, not the user name or password, even for an account with the "View passwords" right;
- file contents: their name, folder, size and date only;
- network surveys: a network returns its documented and reserved addresses.

## The right

Creating and using a key require the **"API keys (AI, MCP)"** right (`api.cles`). The Administrator group has it; the shipped Technician group does not. Tick it in the group you want (Settings › Users › Rights groups). See [Rights groups](security.md#rights-groups).

Without this right, the section does not show in the profile, and an existing key is refused (`403`).

## Creating a key

1. My account › Field access, **API keys** card.
2. "Create a key", name it (the computer or tool that will use it). The second factor is asked again.
3. The key, `rls_…`, is shown **once**. The hub keeps only a hash: if lost, revoke it and create another.

An account can have several keys. The card shows, for each, when it was created and last used, and a "Revoke" button. Creation and revocation are written to the audit log; so is each tool call ("Reads the documentation with an API key", with the tool and its arguments).

A revoked key, or one of a disabled account, is refused at once (`401`). Disabling an account revokes its keys; they do not come back when it is enabled again.

## Connecting an MCP client

- Address: `https://relais.example.com/mcp` (shown on the card).
- Transport: HTTP ("Streamable HTTP"), `POST` only, JSON responses. No session.
- Authentication: header `Authorization: Bearer rls_…`.
- Protocol versions: `2026-07-28`, and `2025-11-25`, `2025-06-18`, `2025-03-26`.

Common format of MCP client configuration files:

```json
{
  "mcpServers": {
    "relais": {
      "type": "http",
      "url": "https://relais.example.com/mcp",
      "headers": { "Authorization": "Bearer rls_your_key" }
    }
  }
}
```

Keep the key out of code repositories: it is read access to your sites.

The hub allows 120 calls per minute per address (`429` beyond).

## Tools

| Tool | Arguments | Returns |
|---|---|---|
| `list_sites` | — | the visible sites, with their id |
| `get_site_overview` | `site_id` | address, contact, notes, counts, boxes and their online state |
| `list_networks` | `site_id` | networks: VLAN, subnet, gateway, DHCP range |
| `get_network` | `site_id`, `network_id` | the network, its usage, its documented and reserved addresses |
| `list_equipment` | `site_id`, optional `type` and `query` | equipment, filtered by type or text (name, brand, model, serial number, IP or MAC address) |
| `get_equipment` | `site_id`, `equipment_id` | the record: addresses, interfaces, rack, credential name, documented ports (label, mode, native network, tagged networks, equipment and port on the other side) |
| `get_topology` | `site_id` | links between infrastructure equipment, patch panels crossed, named ends, client counts |
| `list_racks` | `site_id` | racks: height, used units, equipment count |
| `list_files` | `site_id` | the site's files: name, folder, size, date |

A site the account does not see answers like a site that does not exist ("site not found").
