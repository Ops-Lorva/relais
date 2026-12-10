-- Racks of a site, entered by hand, and the place of the devices in a
-- rack: position_u is the bottom unit, hauteur_u the number of units
-- occupied. A rack's photos are encrypted on disk (chemin
-- relative to RELAIS_DATA_DIR). Removal through retire_le.
CREATE TABLE site_baies (
	id          INTEGER PRIMARY KEY,
	site_id     INTEGER NOT NULL REFERENCES sites (id),
	nom         TEXT NOT NULL,
	hauteur     INTEGER NOT NULL CHECK (hauteur BETWEEN 1 AND 60),
	emplacement TEXT NOT NULL DEFAULT '',
	note        TEXT NOT NULL DEFAULT '',
	cree_le     INTEGER NOT NULL,
	modifie_le  INTEGER NOT NULL,
	retire_le   INTEGER
);
CREATE INDEX site_baies_site ON site_baies (site_id);

ALTER TABLE site_equipements ADD COLUMN baie_id INTEGER REFERENCES site_baies (id);
ALTER TABLE site_equipements ADD COLUMN position_u INTEGER;
ALTER TABLE site_equipements ADD COLUMN hauteur_u INTEGER NOT NULL DEFAULT 1;
CREATE INDEX site_equipements_baie ON site_equipements (baie_id);

CREATE TABLE site_baie_photos (
	id        INTEGER PRIMARY KEY,
	baie_id   INTEGER NOT NULL REFERENCES site_baies (id),
	chemin    TEXT NOT NULL,
	type      TEXT NOT NULL CHECK (type IN ('image/jpeg', 'image/png', 'image/webp')),
	taille    INTEGER NOT NULL,
	cree_le   INTEGER NOT NULL,
	retire_le INTEGER
);
CREATE INDEX site_baie_photos_baie ON site_baie_photos (baie_id);
