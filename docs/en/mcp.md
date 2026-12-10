**English** · [Français](../fr/mcp.md)

# API keys and MCP server

The hub serves the MCP protocol (Model Context Protocol) on `/mcp`. An AI connected to it reads the documentation of the sites its key's account sees: sites, networks, equipment, ports, topology, racks, file lists. With the matching rights, it also documents networks, equipment, ports, cables and files, as the site pages do. It deletes nothing.

A key carries the rights and sites of its account, nothing more. What never comes out:

- credential values: an equipment record gives the **name** of its credential, not the user name or password, even for an account with the "View passwords" right;
- file contents: their name, folder, size and date only;
- network surveys: a network returns its documented and reserved addresses.

A write tool can only attach an existing credential by its id; it never sets a value.

## The right

Creating and using a key require the **"API keys (AI, MCP)"** right (`api.cles`). The Administrator group has it; the shipped Technician group does not. Tick it in the group you want (Settings › Users › Rights groups). See [Rights groups](security.md#rights-groups).

Without this right, the section does not show in the profile, and an existing key is refused (`403`).

## Creating a key

1. My account › Field access, **API keys** card.
2. "Create a key", name it (the computer or tool that will use it). The second factor is asked again.
3. The key, `rls_…`, is shown **once**. The hub keeps only a hash: if lost, revoke it and create another.

An account can have several keys. The card shows, for each, when it was created and last used, and a "Revoke" button. Creation and revocation are written to the audit log; so is each tool call ("Reads the documentation with an API key", with the tool and its arguments; "Writes the documentation with an API key", with the tool and its target, never a file's content), next to the entry the page itself writes.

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

Keep the key out of code repositories: it gives access to your sites with the rights of its account.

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
| `list_credentials` | `site_id` | the site's vault credentials: id, name, scope, which fields are set; never a value |

A site the account does not see answers like a site that does not exist ("site not found").

### Writing

Each write tool requires the right of the matching page, checked after the site: "Document the site" (`site.documenter`), and for `upload_file` "Site files" (`fichiers.site`) on a site the account can act on. Without it: "forbidden". Validation is that of the forms; a refused input returns its message. Each tool returns the object written, as the matching read tool does.

| Tool | Arguments | Does |
|---|---|---|
| `create_network` | `site_id`, `name`, optional `vlan`, `subnet`, `gateway`, `dhcp_start`, `dhcp_end`, `note` | documents a network |
| `update_network` | `site_id`, `network_id`, the fields to change | omitted fields stay, an empty string clears |
| `create_equipment` | `site_id`, `name`, `type`, optional `brand`, `model`, `serial`, `address`, `mac`, `note`, `port_count`, `credential_id`, `interfaces` | documents equipment; a catalogue model sets brand, ports and connectors |
| `update_equipment` | `site_id`, `equipment_id`, the fields to change, `rack_id`, `position_u`, `height_u` | changing the model keeps the documented ports; `rack_id` 0 takes it out of its rack |
| `update_ports` | `site_id`, `equipment_id`, `ports` (`number`, `label`, `mode`, `native_network_id`, `tagged_network_ids`, `connector`, `medium`, `address`), optional `interfaces`, `primary_address` | a batch of ports of one equipment; other ports and cables stay |
| `link_ports` | `site_id`, `equipment_id`, `port`, optional `side`, then `to_equipment_id` and `to_port` (optional `to_side`), or `to_text` | a cable, recorded on both ends; patch panels have a `rear` side |
| `unlink_ports` | `site_id`, `equipment_id`, `port`, optional `side` | removes the cable on both ends |
| `upload_file` | `site_id`, `name`, `content` or `content_base64`, optional `folder` (`results`, `plans`) | stores a file, 512 KiB at most |

The `configs` folder requires a session elevation (second factor asked again), which a key cannot give: `upload_file` refuses it. Nothing is deleted through MCP: no equipment, network, rack, file or site.
