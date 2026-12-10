-- Reserved addresses of a site's network, with a label. Releasing an
-- address removes it (retire_le); an address has only one current
-- reservation per network.
CREATE TABLE site_reservations (
	id        INTEGER PRIMARY KEY,
	reseau_id INTEGER NOT NULL REFERENCES site_reseaux (id),
	adresse   TEXT NOT NULL,
	libelle   TEXT NOT NULL DEFAULT '',
	cree_le   INTEGER NOT NULL,
	retire_le INTEGER
);
CREATE UNIQUE INDEX site_reservations_adresse ON site_reservations (reseau_id, adresse) WHERE retire_le IS NULL;
