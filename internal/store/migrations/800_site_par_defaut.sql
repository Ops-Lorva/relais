-- Default site ("Bureau"): the boxes at the office, not yet at
-- a customer's. Only one per hub; it can be renamed, cannot be deleted and its
-- marker does not move (triggers further down). Any box paired
-- without a chosen site arrives there; every technician sees it and acts there (view
-- sites_visibles), without a right granted one by one.
--
-- Hub already installed (at least one account): the site is created here, with the name
-- drawn from the first admin's language; a name already taken by an
-- existing site is not hijacked, the default site takes the first free
-- name ("Bureau 2"…). A fresh hub receives it at installation
-- (store.CreerSiteParDefaut). The boxes in service without a site are
-- filed there, boitier_sites history kept; a revoked box keeps its
-- site of the time. No row deleted.

ALTER TABLE sites ADD COLUMN par_defaut INTEGER NOT NULL DEFAULT 0 CHECK (par_defaut IN (0, 1));
CREATE UNIQUE INDEX sites_un_par_defaut ON sites (par_defaut) WHERE par_defaut = 1;

WITH RECURSIVE
	langue (l) AS (SELECT IFNULL((SELECT langue FROM utilisateurs WHERE role = 'admin' ORDER BY id LIMIT 1), 'fr')),
	base (nom) AS (SELECT CASE l WHEN 'en' THEN 'Office' WHEN 'es' THEN 'Oficina' ELSE 'Bureau' END FROM langue),
	n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 1000),
	candidats (nom, i) AS (SELECT CASE i WHEN 1 THEN b.nom ELSE b.nom || ' ' || i END, i FROM base b, n)
INSERT INTO sites (nom, adresse, contact, notes, cree_le, par_defaut)
SELECT c.nom, '', '', '', CAST(strftime('%s', 'now') AS INTEGER), 1 FROM candidats c
WHERE EXISTS (SELECT 1 FROM utilisateurs)
	AND NOT EXISTS (SELECT 1 FROM sites WHERE par_defaut = 1)
	AND NOT EXISTS (SELECT 1 FROM sites s WHERE s.nom = c.nom COLLATE NOCASE)
ORDER BY c.i LIMIT 1;

-- Boxes in service without a site: the open history row closes,
-- a row at the default site opens, at the date of its creation.
UPDATE boitier_sites SET au = (SELECT cree_le FROM sites WHERE par_defaut = 1)
WHERE au IS NULL AND EXISTS (SELECT 1 FROM sites WHERE par_defaut = 1)
	AND boitier_id IN (SELECT id FROM boitiers WHERE site_id IS NULL AND revoque_le IS NULL);
INSERT INTO boitier_sites (boitier_id, site_id, du)
SELECT b.id, s.id, s.cree_le FROM boitiers b JOIN sites s ON s.par_defaut = 1
WHERE b.site_id IS NULL AND b.revoque_le IS NULL;
UPDATE boitiers SET site_id = (SELECT id FROM sites WHERE par_defaut = 1)
WHERE site_id IS NULL AND revoque_le IS NULL AND EXISTS (SELECT 1 FROM sites WHERE par_defaut = 1);

CREATE TRIGGER sites_par_defaut_garde BEFORE DELETE ON sites WHEN OLD.par_defaut = 1
BEGIN
	SELECT RAISE(ABORT, 'site par défaut : suppression refusée');
END;

CREATE TRIGGER sites_par_defaut_fixe BEFORE UPDATE OF par_defaut ON sites WHEN NEW.par_defaut IS NOT OLD.par_defaut
BEGIN
	SELECT RAISE(ABORT, 'site par défaut : marqueur fixe');
END;

-- Sites a limited account sees (and acts on): its open sites
-- (direct rights and groups) and the default site. The readers of an
-- account's rights read SELECT DISTINCT site_id … WHERE
-- utilisateur_id = ?; sites_ouverts stays the list of granted rights.
CREATE VIEW sites_visibles (utilisateur_id, site_id) AS
	SELECT utilisateur_id, site_id FROM sites_ouverts
	UNION
	SELECT u.id, s.id FROM utilisateurs u JOIN sites s ON s.par_defaut = 1;
