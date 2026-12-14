-- NAT rules documented by hand on a router or firewall of a site: port
-- forward, 1:1 NAT or outbound (source) NAT. Only the fields of the
-- rule's kind are filled in, validated by the code: outside, an interface
-- name or a public address; ports, a port or a range "first-last";
-- allowed_source, addresses or subnets separated by ", " (empty: any);
-- translated_address empty: the interface's address. The device holding
-- internal_address is resolved on read. Removal through retired_at; the
-- rules of a removed device stay with it, as its ports do.
CREATE TABLE site_nat_rules (
	id                 INTEGER PRIMARY KEY,
	equipment_id       INTEGER NOT NULL REFERENCES site_equipements (id),
	name               TEXT NOT NULL,
	kind               TEXT NOT NULL CHECK (kind IN ('port-forward', 'one-to-one', 'outbound')),
	protocol           TEXT NOT NULL DEFAULT 'any' CHECK (protocol IN ('tcp', 'udp', 'tcp-udp', 'any')),
	outside            TEXT NOT NULL DEFAULT '',
	external_port      TEXT NOT NULL DEFAULT '',
	internal_address   TEXT NOT NULL DEFAULT '',
	internal_port      TEXT NOT NULL DEFAULT '',
	allowed_source     TEXT NOT NULL DEFAULT '',
	source_network     TEXT NOT NULL DEFAULT '',
	translated_address TEXT NOT NULL DEFAULT '',
	enabled            INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
	note               TEXT NOT NULL DEFAULT '',
	created_at         INTEGER NOT NULL,
	updated_at         INTEGER NOT NULL,
	retired_at         INTEGER
);
CREATE INDEX site_nat_rules_equipment ON site_nat_rules (equipment_id);
