-- Adresses réservées d'un réseau d'un site, avec un libellé. Libérer une
-- adresse la retire (retire_le) ; une adresse n'a qu'une réservation en
-- cours par réseau.
CREATE TABLE site_reservations (
	id        INTEGER PRIMARY KEY,
	reseau_id INTEGER NOT NULL REFERENCES site_reseaux (id),
	adresse   TEXT NOT NULL,
	libelle   TEXT NOT NULL DEFAULT '',
	cree_le   INTEGER NOT NULL,
	retire_le INTEGER
);
CREATE UNIQUE INDEX site_reservations_adresse ON site_reservations (reseau_id, adresse) WHERE retire_le IS NULL;
