-- A single "Ports et interfaces" list per device: a port carries
-- an address like a logical interface (interfaces, JSON). The device's
-- address (adresse) stays the copy of its main address, that
-- of one of these rows; it is no longer entered separately.
ALTER TABLE site_ports ADD COLUMN adresse TEXT NOT NULL DEFAULT '';
-- Patch panel: a single type, the medium is chosen per port.
-- site_equipements.support is no longer read.
ALTER TABLE site_ports ADD COLUMN support TEXT NOT NULL DEFAULT '' CHECK (support IN ('', 'rj45', 'fibre-simplex', 'fibre-duplex'));

-- The address of a device that does not appear among its interfaces becomes
-- a row: its port if it has only one, otherwise an interface without a name.
-- The addresses from before 930 (autres_adresses, interfaces still empty)
-- are left to their takeover at the hub's startup, which also files
-- the address as an interface.
INSERT INTO site_ports (equipement_id, numero, face, adresse)
	SELECT e.id, 1, 'avant', e.adresse FROM site_equipements e
	WHERE e.ports = 1 AND e.adresse != ''
		AND NOT (e.autres_adresses != '' AND e.interfaces = '[]')
		AND NOT EXISTS (SELECT 1 FROM json_each(CASE WHEN json_valid(e.interfaces) THEN e.interfaces ELSE '[]' END) i
			WHERE json_extract(i.value, '$.adresse') = e.adresse)
	ON CONFLICT (equipement_id, numero, face) DO UPDATE SET adresse = excluded.adresse;
UPDATE site_equipements SET interfaces = json_insert(interfaces, '$[#]', json_object('nom', '', 'adresse', adresse))
	WHERE ports != 1 AND adresse != '' AND json_valid(interfaces)
		AND NOT (autres_adresses != '' AND interfaces = '[]')
		AND NOT EXISTS (SELECT 1 FROM json_each(interfaces) i WHERE json_extract(i.value, '$.adresse') = adresse);

-- Each port of a panel takes the panel's medium, RJ45 for
-- copper.
WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 128)
INSERT INTO site_ports (equipement_id, numero, face, support)
	SELECT e.id, n.i, 'avant', CASE e.support WHEN '' THEN 'rj45' ELSE e.support END
	FROM site_equipements e JOIN n ON n.i <= e.ports
	WHERE e.type = 'panneau'
	ON CONFLICT (equipement_id, numero, face) DO UPDATE SET support = excluded.support;
