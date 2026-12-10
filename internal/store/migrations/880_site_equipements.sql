-- Devices of a site, entered by hand: generic sheet (type,
-- brand, model, serial number, IP and MAC addresses, number of ports, vault
-- credential) and, per port, its label, its network and what is
-- connected to it: another site device's port (link kept on both
-- sides) or free text. Removal through retire_le.
CREATE TABLE site_equipements (
	id             INTEGER PRIMARY KEY,
	site_id        INTEGER NOT NULL REFERENCES sites (id),
	nom            TEXT NOT NULL,
	type           TEXT NOT NULL CHECK (type IN ('switch', 'routeur', 'pare-feu', 'borne', 'serveur', 'enregistreur', 'camera', 'panneau', 'onduleur', 'autre')),
	marque         TEXT NOT NULL DEFAULT '',
	modele         TEXT NOT NULL DEFAULT '',
	numero_serie   TEXT NOT NULL DEFAULT '',
	adresse        TEXT NOT NULL DEFAULT '',
	mac            TEXT NOT NULL DEFAULT '',
	ports          INTEGER NOT NULL DEFAULT 0 CHECK (ports BETWEEN 0 AND 128),
	identifiant_id INTEGER REFERENCES identifiants (id),
	note           TEXT NOT NULL DEFAULT '',
	cree_le        INTEGER NOT NULL,
	modifie_le     INTEGER NOT NULL,
	retire_le      INTEGER
);
CREATE INDEX site_equipements_site ON site_equipements (site_id);

-- A port has one side, "avant"; a patch panel has two,
-- "avant" (towards the switch) and "arriere" (towards the socket or the device
-- at the end). The port's label and network are carried by the front side.
CREATE TABLE site_ports (
	equipement_id      INTEGER NOT NULL REFERENCES site_equipements (id),
	numero             INTEGER NOT NULL CHECK (numero BETWEEN 1 AND 128),
	face               TEXT NOT NULL DEFAULT 'avant' CHECK (face IN ('avant', 'arriere')),
	libelle            TEXT NOT NULL DEFAULT '',
	reseau_id          INTEGER REFERENCES site_reseaux (id),
	vers_equipement_id INTEGER REFERENCES site_equipements (id),
	vers_port          INTEGER,
	vers_face          TEXT CHECK (vers_face IN ('avant', 'arriere')),
	vers_texte         TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (equipement_id, numero, face)
);
CREATE INDEX site_ports_vers ON site_ports (vers_equipement_id, vers_port, vers_face);
