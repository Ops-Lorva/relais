**English** · [Français](../fr/site-doc.md)

# Documenting a site

Each site keeps its documentation, entered by hand: networks, Wi‑Fi, equipment, racks. Four tabs of the site page: **Networks**, **Equipment**, **Topology**, **Racks**.

Any account that sees the site can read it. Creating, editing and removing require the "Document the site" right, which the Technician group has. See [Rights groups](security.md#rights-groups).

Nothing fills in by itself. A network survey runs on demand, or every night if you schedule it; a scheduled survey only refreshes what is seen, and you choose what becomes a record.

## Networks

A network: name, VLAN, subnet, gateway, DHCP range, note. A Wi‑Fi: SSID, network, security, password, note. The password is typed in the Wi‑Fi window and stored encrypted; it is never shown back in the window: left empty, the current one stays, **Clear** removes it. An open Wi‑Fi has none. In the list, **Show** reveals it with a **Copy** button, like a credential's values: "View passwords" right, second factor asked again, written to the audit log ("Revealed Wi-Fi password", with the SSID and the site). The Export with credentials adds it to the Credentials sheet.

The list gives the **load** of each network: addresses taken over usable addresses.

Clicking a network opens its page:

- every address of the subnet as a cell, one /24 at a time with arrows to the next ones, up to a /22: gateway, equipment, reserved, seen by a survey, DHCP range, free;
- **Reserve** an address with a label; clicking a free cell fills in the address. **Release** gives it back;
- two lists: **Survey** (addresses seen, not documented yet) and **Documented**.

### Survey

"Survey from <box>" runs a discovery scan of the subnet from an online box of the site. It is the scan tool of the box page: same live output, same right ("Network tools and captures"), a /22 at most.

When it returns:

- addresses seen and not documented are listed with the MAC address, vendor and name that were read;
- check the ones to keep, then **Create checked records**. The button of a row creates its own. The type is derived from the vendor when it makes a single kind of equipment (cameras, for instance); otherwise the record is created as "Other";
- what you leave unchecked stays in the list;
- documented addresses say whether the survey saw them.

When the box scanner does not know a vendor, the hub reads it from the public registry of MAC prefixes, which it downloads (`RELAIS_OUI_URL`). No MAC address leaves the hub.

The box reads MAC addresses only on the network it is plugged into. On a network reached through a router, it only sees the addresses that answer. From agent 1.1.1 on, the box also surveys a private network reached through its default gateway; before, it needed an interface or a route to that network.

An address seen with the MAC address of an existing record is attached to that record: a router present in several networks is documented once. The address of the box that ran the survey is recognized and is not offered.

"Scan ports with <box>" runs a scan of the hundred most common TCP ports on the same subnet, about two minutes per /24. Open ports show in the survey list and on the equipment record. When a record is created, an RTSP stream (554) gives the Camera type, a file share or a remote desktop (445, 3389) the Server type.

### Automatic survey

The **Automatic survey** line of a network's page sets it: **Never** (the default) or **Every night**, at a time of the hub's time zone (Settings), by a box of the site. Same right as the button, same limits (IPv4, a /22 at most). Only the discovery scan runs: it updates the addresses seen and not seen and the **Survey** list, creates no record, and never scans ports.

The boxes offered are the site's boxes that can scan. A lite box can only when its host has nmap installed (see [Lite install](lite-install.md)); it is offered while it is online and announces it.

Each run is logged in the activity, by the system. When the box is offline or busy, or a survey of the network is already running, the night is skipped and logged as skipped; it is not caught up later, nor after a hub restart.

From agent 1.2.0 on, the box also asks each host of the network it is plugged into for its name, over mDNS: one question per host on its port 5353, nothing multicast. The host name fills the record name, and the name the device advertises (often its model) the Model field.

Agent 1.3.0 asks three more questions, still one per host and unicast: ONVIF discovery (UDP 3702) for cameras and encoders, the discovery of cameras listening on UDP 37020, and SNMP v2c with the `public` community (sysName and sysDescr) for switches and routers that left it open. With hub 1.5.0, a record created from the survey gets the recognized type (camera, switch), the brand under its common name and the model.

A device present in several networks has a single record. Under the form, the interfaces table takes one row per interface (`Vlan100`, `Gi1/0/1`, `LAN`…) with its address; the network is derived from the address, and each interface takes its address in that network's plan. The "Address" field remains the management address; left empty, it takes the first interface's.

## Equipment

A record: name, type, brand, model, serial number, IP address, MAC address, number of ports, vault credential, note. The network is derived from the address.

Each port has a label, a network and what is connected to it:

- the port of another equipment of the site. The link is set on both sides;
- or free text.

A **patch panel** has two faces per port: the front (to the switch) and the rear (to the wall outlet or the equipment at the far end).

The medium is chosen per port: RJ45, simplex fiber (one strand) or duplex fiber (one pair).

Outside panels, each port also carries its type (RJ45 or SFP) and its profile: access, or trunk with the chosen network as native. The **Tagged** networks are ticked on the record; the native network and networks of another site are not kept there.

A **modular** panel is made of slots, as in a fiber enclosure: under **Slots** on its record, each slot has a short name (`A`, `B`…) and is empty or holds a cassette, with its number of ports, their medium and the destination of its cable (the room it goes to). **+ Slot(s)** adds a series: 3 slots from `A` with 6 duplex fiber ports each give `A`, `B`, `C`; a cassette of 0 ports is an empty slot. The panel's ports are those of its cassettes, named as on site: `A-1` to `A-6`, `D-01` to `D-12` (the number padded to the cassette's size). They are listed under their cassette, take its medium, and are chosen by that name when patching another equipment; the export names them the same way. A flat panel that gets its first slots keeps its ports by number.

Reducing the number of ports, shrinking or removing a cassette, or removing an equipment undoes the links of the ports that disappear. Renaming or moving a slot keeps them.

## Topology

The Topology tab draws the site's infrastructure (firewalls, routers, switches, access points) from the links documented on the ports: one tree per group of linked devices, with the ports of each link, its medium and the patch panels crossed. Other equipment is counted as clients on the device it is plugged into. An end named by free text shows above its device; a link outside the tree (loop, double link) is noted on the device. Infrastructure without any link is listed apart. Nothing is detected: the view only shows what the records say.

## Racks

A rack: name, height in U, location, note.

- **Create several**: a number of racks, a height, a prefix and a first number. 32 racks of 24U with the prefix `IDF-` give `IDF-01` to `IDF-32`.
- A rack page shows its **front view**, its load in U and its photos.
- Clicking a free U fills in the placement: the equipment, the bottom unit, the height in U. The cross takes the equipment out of the rack.
- **Photos**: JPEG, PNG or WebP, 20 MB at most. They are encrypted on the hub disk and included in its backups.

Removing a rack keeps its equipment, outside any rack.
