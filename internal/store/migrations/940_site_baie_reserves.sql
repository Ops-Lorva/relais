-- Reserved spaces of a rack: units taken by something other than our
-- devices (third-party hardware, kept space). position_u is the bottom
-- unit, hauteur_u the number of units. Removal through retire_le.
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
