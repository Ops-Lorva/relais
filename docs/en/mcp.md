**English** · [Français](../fr/mcp.md)

# API keys and MCP server

The hub serves the MCP protocol (Model Context Protocol) on `/mcp`. An AI connected to it reads the documentation of the sites its key's account sees: sites, networks, equipment, ports, topology, racks, file lists. With the matching rights, it also documents networks, equipment, ports, cables and files, as the site pages do, and runs commands on a site's equipment through its box (see [Commands on equipment](#commands-on-equipment)). It deletes nothing.

A key carries the rights and sites of its account, nothing more. What never comes out:

- credential values: an equipment record gives the **name** of its credential, not the user name or password, even for an account with the "View passwords" right;
- Wi‑Fi passwords: no tool returns them;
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

At creation, a key can be given an expiry of 30, 90 or 365 days; by default it never expires. The card shows the expiry date. A revoked or expired key, or one of a disabled account, is refused at once (`401`), and an expired key's Go mode stops. Disabling an account revokes its keys; they do not come back when it is enabled again.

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
| `list_networks` | `site_id` | networks: VLAN, subnet, gateway, DHCP range, `automatic_survey` (time, box) when set |
| `get_network` | `site_id`, `network_id` | the network, its `automatic_survey`, its usage, its documented and reserved addresses |
| `list_equipment` | `site_id`, optional `type` and `query` | equipment, filtered by type or text (name, brand, model, serial number, IP or MAC address) |
| `get_equipment` | `site_id`, `equipment_id` | the record: addresses, interfaces, rack, credential name, documented ports (label, mode, native network, tagged networks, equipment and port on the other side), slots of a modular patch panel, port names such as `D-07` |
| `get_topology` | `site_id` | links between infrastructure equipment, patch panels crossed, named ends, client counts |
| `list_racks` | `site_id` | racks: height, used units, equipment count |
| `list_web_bookmarks` | `site_id` | web bookmarks of the Web tab: name, address; listed and served only with the Web tab right |
| `list_files` | `site_id` | the site's files: name, folder, size, date |
| `list_credentials` | `site_id` | the site's vault credentials: id, name, scope, which fields are set; never a value |

A site the account does not see answers like a site that does not exist ("site not found").

### Writing

Each write tool requires the right of the matching page, checked after the site: "Document the site" (`site.documenter`), and for `upload_file` "Site files" (`fichiers.site`) on a site the account can act on. Without it: "forbidden". Validation is that of the forms; a refused input returns its message. Each tool returns the object written, as the matching read tool does.

| Tool | Arguments | Does |
|---|---|---|
| `create_network` | `site_id`, `name`, optional `vlan`, `subnet`, `gateway`, `dhcp_start`, `dhcp_end`, `note` | documents a network |
| `update_network` | `site_id`, `network_id`, the fields to change, optional `automatic_survey` (`time` HH:MM or empty for never, `box_id`) | omitted fields stay, an empty string clears; `automatic_survey` requires the "Network tools and captures" right |
| `create_equipment` | `site_id`, `name`, `type`, optional `brand`, `model`, `serial`, `address`, `mac`, `note`, `port_count`, `credential_id`, `interfaces`, `slots` | documents equipment; a catalogue model sets brand, ports and connectors |
| `update_equipment` | `site_id`, `equipment_id`, the fields to change, `slots`, `rack_id`, `position_u`, `height_u` | changing the model keeps the documented ports; `rack_id` 0 takes it out of its rack; `slots` (`name`, `previous_name`, `port_count`, `medium`, `destination`) replaces a patch panel's slots, and a slot keeps its cables under its name or `previous_name` |
| `update_ports` | `site_id`, `equipment_id`, `ports` (`number` or `name`, `label`, `mode`, `native_network_id`, `tagged_network_ids`, `connector`, `medium`, `address`), optional `interfaces`, `primary_address` | a batch of ports of one equipment; other ports and cables stay |
| `link_ports` | `site_id`, `equipment_id`, `port` or `port_name`, optional `side`, then `to_equipment_id` and `to_port` or `to_port_name` (optional `to_side`), or `to_text` | a cable, recorded on both ends; patch panels have a `rear` side; a modular panel's port is named like `D-07` |
| `unlink_ports` | `site_id`, `equipment_id`, `port` or `port_name`, optional `side` | removes the cable on both ends |
| `upload_file` | `site_id`, `name`, `content` or `content_base64`, optional `folder` (`results`, `plans`) | stores a file, 512 KiB at most |

The `configs` folder requires a session elevation (second factor asked again), which a key cannot give: `upload_file` refuses it. Nothing is deleted through MCP: no equipment, network, rack, file or site.

## Commands on equipment

The AI runs command lines on a piece of equipment of a site, in one SSH or telnet session opened by the hub through the site's box. Running commands requires, besides `api.cles`, the "SSH and telnet" right (`ssh.declare`) on a site the account can act on.

| Tool | Arguments | Returns |
|---|---|---|
| `list_command_targets` | `site_id` | the equipment a box can reach: address, connection (`ssh:` or `telnet:` address declared on the box), box and its online state, the connection's platform and credential id, and a note when none is set |
| `run_commands` | `site_id`, `equipment_id`, `commands` (1 to 20 lines, printable ASCII, 512 characters each), optional `box_id`, `protocol` (`ssh`, `telnet`), `include` (RE2 filter applied by the hub to the output), `timeout_seconds` (1 to 120, default 30), `wait_seconds` (0 to 50, default 20), `purpose` (shown to the approver), `accept_prompts` | the request: `outcome` `ran` (scrubbed output of each command), `waiting_for_approval` (reason of each line, `approve_at` link, `expires_at`), `refused`, `expired`, `cancelled` or `failed` (error code and its meaning) |
| `get_command_result` | `request_id`, optional `wait_seconds` | the same, waiting for the end |
| `list_command_requests` | optional `site_id`, `status` | the key's requests, most recent first |
| `cancel_command_request` | `request_id` | cancels a request still waiting |
| `get_command_mode` | — | `approval` or `go`, with `go_until` |

A key only sees its own requests. The equipment's address must be declared on the box by a person (box page, SSH or telnet address). On the box page, under second factor, that person also sets the connection's **platform** (IOS and IOS-XE, NX-OS, ArubaOS-Switch, AOS-CX, Comware, Linux, or none) and its **credential**, within the box's scope; the platform deduced from the equipment record is only pre-selected. Each change is written to the audit log. The equipment record, which a key can edit, only designates the connection by its address: its brand, model, type and credential decide nothing. A connection without a credential is refused; the credential's values never reach the AI.

### Three classes

Each line is classified for the platform set on the connection. Without one, every line is always human. The batch takes the class of its most dangerous line.

- **Read-only**: runs at once. A known reading verb (`show`, `display`, `dir`, `ping`, `traceroute`; on Linux a short list of exact forms such as `uptime`, `ip addr`, `systemctl status <unit> --no-pager`) with its arguments in the allowed form. `show running-config` and `display current-configuration` in full are read-only: their output is scrubbed. Not read-only: reading a file, a pipe on the device, any unknown command. There is no alias reading.
- **Approval**: anything else on a network platform (configuration mode, saving the running configuration, a local copy, `clear`, `debug`, privilege, hop to another host…). It waits for a person, unless the key is in Go mode. On Linux this class is an allowlist: only inspection commands (`cat`, `head`, `tail`, `grep`, `ls`, `stat`, `wc`, `du`, `df`, `lsblk`, `uptime`, `uname`, `id`, `who`, `whoami`, `free`, `ps`, `top -b -n`, `nproc`, `hostname`, `date`, `dmesg`, `ip` show forms, `ss`, `ping -c`, `traceroute`, `dig`, `nslookup`, `journalctl`, `systemctl status`/`is-active`/`list-units`…, `docker ps`/`logs`), each with an explicit list of options (long options written in full, the verb first), and paths only absolute and clean: `/var/log` and its regular names (the logs are scrubbed like any output), a few kernel files (`/proc/meminfo`, `/proc/loadavg`, `/proc/net/dev`…, `/sys/class/net/<interface>/operstate`, `speed`, `carrier`, `address`, `mtu`) and a few files of `/etc` that hold no secret (`os-release`, `hostname`, `hosts`, `resolv.conf`, `timezone`, `issue`); never a relative path, a dot-file, `/tmp`, a process's files under `/proc` or a private key's name.
- **Always human**: a person approves it in the hub, Go mode or not.
  - Reload, reboot and the boot image: `reload`, `boot`, `boot-loader`, `bootrom`, `config-register`, `install`, an image copied to a primary or secondary bank.
  - Erasing: `write erase`, `erase`, `format`, `delete`, `reset saved-configuration`.
  - Replacing the configuration: `configure replace`, `rollback`, `checkpoint rollback`/`auto`, `configuration replace`; overwriting the saved configuration from another source (`copy <file> startup-config`, `startup saved-configuration`, `startup-default`). Saving the running configuration (`write memory`, `copy running-config startup-config`, `save`) is an approval line.
  - Transfers: a copy naming a network place anywhere (scheme, URL, share, address, `user@host`), the transfer verbs by their name alone (`backup`, `restore`, `export`, `import`, `upload`, `download`, `transfer`, `archive`, `tftp-server`), an output sent to a file or a server (`| redirect`, `| append`, `| tee`, `>`).
  - Outputs that print secrets (`secret_show`): `show tech-support`, `show snmp community`, RADIUS, TACACS, key chains, FHRP, and `show running-config` restricted to an AAA, SNMP, TACACS, RADIUS, HSRP, VRRP, key, crypto, wireless, username or line section. An AI never reads a secret: the request page marks such a request "Output may contain secrets".
  - The switch port the box is plugged into (see below), and every line of a connection without a platform.
  - A **scripted command**: one that programs or triggers other commands (EEM `event manager`, `kron`, `scheduler`, `alias`, NX-OS `cli alias` and `cli var`, `macro`, `tclsh`, `guestshell`, `run`, `bash`, `archive` with rollback, `revert`, a time-range, a CLI variable `$(…)`…), with any unknown line after it in the batch. A line whose command word the guard does not know, followed later by another unknown word, is held too (it may have defined it).
  - On Linux: shell syntax (quotes, expansions, redirections, chaining), a shell or interpreter, `alias`, `source`, `export` and the other definitions with every line after them, and every command or option outside the inspection allowlist.

Hard words are also looked for inside quotes and after a `do`. The box's port comes from its CDP/LLDP neighbours: when one of them is at the declared connection's address, the line touching that port is always human, including the ArubaOS-Switch and Comware forms that name ports without entering an interface (`vlan 10 untagged 5`, `spanning-tree 5 …`, `port GE1/0/1 to GE1/0/8`…). On a switch that is not recognised as the box's neighbour, every line naming a port or a port range needs a person, and so does removing a VLAN or shutting one down, as the hub does not know the box's VLAN. With a known neighbour, removing or shutting down the box's VLAN is not seen.

### Approval mode and Go mode

**Approval mode** is the default. A request that needs a person appears in Activity › Requests, and the "Command request to approve" notification can announce it. Someone who sees the site, can act on it and has `ssh.declare` approves or refuses it, approval under second factor; the key's owner may approve their own. A request not decided within 15 minutes expires. An account has 5 waiting requests at most; a key makes 30 requests per 10 minutes at most, and the notification is sent once a minute at most per key and site.

The request page shows the command lines scrubbed, and says when a line holds a masked value. "Show the exact commands", under second factor, shows them as the AI typed them, and is written to the audit log. Approve what you have read: a masked value may hide a change. The purpose is always shown scrubbed.

**Go mode** is turned on by the key's owner, from the hub only: My account › Field access, API keys card, "Turn Go mode on", for 1, 4, 8 (default) or 24 hours. The second factor is asked again, unless the session was opened with a passkey recently. Until its end, shown on the card, approval batches run without a person; always-human lines still wait. It can be turned off at any time; it ends by itself. A request made in Go mode that runs after its end goes back to approval. The AI is told to ask its own user before any change that can cut access or lose configuration.

The always-human list guards against the mistakes of a well-behaved assistant. It is built from known commands on known platforms and cannot be proven complete: turn Go mode on only for an assistant and a session you trust, for a limited time. Approval mode is the mode in which nothing but read-only runs without a person.

Go mode runs without the hub, among others: accounts and AAA (`username`, `local-user`, `aaa`), vty lines (`line vty`, `user-interface`), SNMP write communities, the device's HTTP and SCP servers (`ip http server`, `ip scp server`, `feature scp-server`), routing and spanning-tree changes, the management address, and the removal of a VLAN when the box's neighbour is known.

Everything is checked again when a request runs: key, account, rights, box, address, declared connection, its platform and its credential, class. A change fails the request.

### Prompts

No line of a batch is ever sent as the answer to a question of the device. With `accept_prompts` (default false), once a person approved the batch or in Go mode, the hub answers confirmations (`[confirm]`: Enter, `[y/n]`: y, `[yes/no]`: yes) and accepts a default in brackets (`Destination filename [startup-config]?`) with Enter; each answered prompt is reported with the command and written to the audit log. Without it, any prompt fails the request (`confirm_prompt`). A prompt that mentions a password, passphrase, secret, key, login or user name, and a prompt the hub does not recognise, are never answered: the request fails and the session is closed. `accept_prompts` never spares a batch its approval.

### Connection

- **Host key**: never trusted on first use by an AI. A person must have connected to the address once from the Terminal tab, or accepted its new key; otherwise the request fails (`host_key`).
- **Telnet**: an address is declared for telnet on the box page, like an SSH address (port 23 by default). Telnet to Linux or Comware is refused.
- Two runs at a time per box, one per connection; 5 minutes per request at most, 64 KiB of output per command, 256 KiB per request.

### What is kept

- **Outputs** are scrubbed before they are stored or returned: the values of every credential in the box's scope (site, box, box's ports) and their usual escaped forms, then the patterns of configurations that carry a secret (passwords, secrets, keys, SNMP communities, hashes, private keys). A credential in a URL, an `Authorization` header, `mysql -p…` are masked; after a command listing SNMP communities, the first column of every row is masked. Limits: a syntax the patterns do not know, an encoded secret (base64, hex dump) or one cut by a line break goes through.
- **Command lines** are scrubbed the same way for the pages and the audit log; the lines as typed are sealed in the database.
- **Session recording**: raw, as for a person's SSH session, in Activity › Sessions.
- **Audit log**: the request (number of lines, class, how it runs, `accept_prompts`), each approval or refusal, each command run and each prompt answered, scrubbed.

On a Linux target, the always-human list guards against an honest mistake; it is not a security boundary. A path is read as typed: a symbolic link under `/var/log` may lead elsewhere. Give the AI a Linux account with the rights it needs, no more.
