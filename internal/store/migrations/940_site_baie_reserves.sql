-- Espaces réservés d'une baie : des unités prises par autre chose que nos
-- équipements (matériel d'un tiers, place gardée). position_u est l'unité
-- du bas, hauteur_u le nombre d'unités. Retrait par retire_le.
CREATE TABLE site_baie_reserves (
	id         INTEGER PRIMARY KEY,
	baie_id    INTEGER NOT NULL REFERENCES site_baies (id),
	libelle    TEXT NOT NULL,
	position_u INTEGER NOT NULL,
	hauteur_u  INTEGER NOT NULL DEFAULT 1,
	cree_le    INTEGER NOT NULL,
	retire_le  INTEGER
);
CREATE INDEX site_baie_reserves_baie ON site_baie_reserves (baie_id);
