-- Addresses seen by a report and set aside by hand (a device that has
-- changed address, a passing workstation): they no longer count as long
-- as a more recent report does not see them again.
CREATE TABLE site_adresses_oubliees (
	reseau_id INTEGER NOT NULL REFERENCES site_reseaux (id),
	adresse   TEXT NOT NULL,
	oublie_le INTEGER NOT NULL,
	PRIMARY KEY (reseau_id, adresse)
);
