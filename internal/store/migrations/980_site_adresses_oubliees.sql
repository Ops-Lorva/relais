-- Adresses vues par un relevé et écartées à la main (un équipement qui a
-- changé d'adresse, un poste de passage) : elles ne comptent plus tant
-- qu'un relevé plus récent ne les revoit pas.
CREATE TABLE site_adresses_oubliees (
	reseau_id INTEGER NOT NULL REFERENCES site_reseaux (id),
	adresse   TEXT NOT NULL,
	oublie_le INTEGER NOT NULL,
	PRIMARY KEY (reseau_id, adresse)
);
