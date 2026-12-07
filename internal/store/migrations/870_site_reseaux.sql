-- Documentation d'un site, saisie à la main : ses réseaux (VLAN,
-- sous-réseau, passerelle, plage DHCP) et ses Wi-Fi (SSID rattaché à un
-- réseau, identifiant du coffre pour la clé). Retrait par retire_le.
CREATE TABLE site_reseaux (
	id          INTEGER PRIMARY KEY,
	site_id     INTEGER NOT NULL REFERENCES sites (id),
	nom         TEXT NOT NULL,
	vlan        INTEGER CHECK (vlan IS NULL OR vlan BETWEEN 1 AND 4094),
	sous_reseau TEXT NOT NULL DEFAULT '',
	passerelle  TEXT NOT NULL DEFAULT '',
	dhcp_debut  TEXT NOT NULL DEFAULT '',
	dhcp_fin    TEXT NOT NULL DEFAULT '',
	note        TEXT NOT NULL DEFAULT '',
	cree_le     INTEGER NOT NULL,
	modifie_le  INTEGER NOT NULL,
	retire_le   INTEGER
);
CREATE INDEX site_reseaux_site ON site_reseaux (site_id);

CREATE TABLE site_wifi (
	id             INTEGER PRIMARY KEY,
	site_id        INTEGER NOT NULL REFERENCES sites (id),
	ssid           TEXT NOT NULL,
	reseau_id      INTEGER REFERENCES site_reseaux (id),
	securite       TEXT NOT NULL DEFAULT '' CHECK (securite IN ('', 'ouvert', 'wpa2', 'wpa3', 'entreprise')),
	identifiant_id INTEGER REFERENCES identifiants (id),
	note           TEXT NOT NULL DEFAULT '',
	cree_le        INTEGER NOT NULL,
	modifie_le     INTEGER NOT NULL,
	retire_le      INTEGER
);
CREATE INDEX site_wifi_site ON site_wifi (site_id);

-- Droit de terrain « Documenter le site », donné au groupe Technicien livré.
INSERT INTO groupe_droits (groupe_id, droit, accorde_le)
SELECT 2, 'site.documenter', CAST(strftime('%s', 'now') AS INTEGER)
WHERE EXISTS (SELECT 1 FROM groupes_droits WHERE id = 2 AND retire_le IS NULL);
