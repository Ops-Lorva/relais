-- Groupes de sites et sites ouverts à un compte. Migration additive :
-- aucune ligne existante n'est changée, la vue utilisateur_sites et son
-- déclencheur restent tels quels (droits directs, fiche utilisateur).
--
-- Rien ne se supprime : un groupe archivé, un site sorti d'un groupe, un
-- accord retiré portent retire_le ; la ligne reste. Un site rendu à un
-- groupe (ou un accord rendu) est une ligne nouvelle.

CREATE TABLE groupes_sites (
	id        INTEGER PRIMARY KEY,
	nom       TEXT NOT NULL,
	cree_le   INTEGER NOT NULL,
	retire_le INTEGER                  -- NULL = groupe en cours
);

CREATE TABLE groupe_sites (
	groupe_id INTEGER NOT NULL REFERENCES groupes_sites (id),
	site_id   INTEGER NOT NULL REFERENCES sites (id),
	ajoute_le INTEGER NOT NULL,
	retire_le INTEGER                  -- NULL = site dans le groupe
);
CREATE UNIQUE INDEX groupe_sites_actif ON groupe_sites (groupe_id, site_id) WHERE retire_le IS NULL;
CREATE INDEX groupe_sites_site ON groupe_sites (site_id);

CREATE TABLE utilisateur_groupes (
	utilisateur_id INTEGER NOT NULL REFERENCES utilisateurs (id),
	groupe_id      INTEGER NOT NULL REFERENCES groupes_sites (id),
	accorde_le     INTEGER NOT NULL,
	retire_le      INTEGER             -- NULL = accord en cours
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

-- Sites ouverts à un compte limité (ni admin, ni « tous sites ») : droits
-- directs (groupe_id NULL) et sites des groupes en cours qui lui sont
-- accordés, une ligne par origine. Les lecteurs lisent
-- SELECT DISTINCT site_id … WHERE utilisateur_id = ?.
CREATE VIEW sites_ouverts (utilisateur_id, site_id, groupe_id) AS
	SELECT utilisateur_id, site_id, NULL FROM utilisateur_sites
	UNION ALL
	SELECT ug.utilisateur_id, gs.site_id, ug.groupe_id
	FROM utilisateur_groupes_en_cours ug JOIN groupe_sites_en_cours gs ON gs.groupe_id = ug.groupe_id;
