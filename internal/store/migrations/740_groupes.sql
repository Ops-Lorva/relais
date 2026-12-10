-- Site groups and sites open to an account. Additive migration:
-- no existing row is changed, the utilisateur_sites view and its
-- trigger stay as they are (direct rights, user sheet).
--
-- Nothing is deleted: an archived group, a site taken out of a group, a
-- removed grant carry retire_le; the row stays. A site given back to a
-- group (or a grant given back) is a new row.

CREATE TABLE groupes_sites (
	id        INTEGER PRIMARY KEY,
	nom       TEXT NOT NULL,
	cree_le   INTEGER NOT NULL,
	retire_le INTEGER                  -- NULL = current group
);

CREATE TABLE groupe_sites (
	groupe_id INTEGER NOT NULL REFERENCES groupes_sites (id),
	site_id   INTEGER NOT NULL REFERENCES sites (id),
	ajoute_le INTEGER NOT NULL,
	retire_le INTEGER                  -- NULL = site in the group
);
CREATE UNIQUE INDEX groupe_sites_actif ON groupe_sites (groupe_id, site_id) WHERE retire_le IS NULL;
CREATE INDEX groupe_sites_site ON groupe_sites (site_id);

CREATE TABLE utilisateur_groupes (
	utilisateur_id INTEGER NOT NULL REFERENCES utilisateurs (id),
	groupe_id      INTEGER NOT NULL REFERENCES groupes_sites (id),
	accorde_le     INTEGER NOT NULL,
	retire_le      INTEGER             -- NULL = current grant
);
CREATE UNIQUE INDEX utilisateur_groupes_actif ON utilisateur_groupes (utilisateur_id, groupe_id) WHERE retire_le IS NULL;
CREATE INDEX utilisateur_groupes_groupe ON utilisateur_groupes (groupe_id);

CREATE VIEW groupes_en_cours AS
	SELECT id, nom, cree_le FROM groupes_sites WHERE retire_le IS NULL;

CREATE VIEW groupe_sites_en_cours AS
	SELECT gs.groupe_id, gs.site_id FROM groupe_sites gs JOIN groupes_en_cours g ON g.id = gs.groupe_id
	WHERE gs.retire_le IS NULL;

CREATE VIEW utilisateur_groupes_en_cours AS
	SELECT ug.utilisateur_id, ug.groupe_id FROM utilisateur_groupes ug JOIN groupes_en_cours g ON g.id = ug.groupe_id
	WHERE ug.retire_le IS NULL;

-- Sites open to a limited account (neither admin nor "tous sites"): direct
-- rights (groupe_id NULL) and sites of the current groups granted
-- to it, one row per origin. Readers read
-- SELECT DISTINCT site_id … WHERE utilisateur_id = ?.
CREATE VIEW sites_ouverts (utilisateur_id, site_id, groupe_id) AS
	SELECT utilisateur_id, site_id, NULL FROM utilisateur_sites
	UNION ALL
	SELECT ug.utilisateur_id, gs.site_id, ug.groupe_id
	FROM utilisateur_groupes_en_cours ug JOIN groupe_sites_en_cours gs ON gs.groupe_id = ug.groupe_id;
