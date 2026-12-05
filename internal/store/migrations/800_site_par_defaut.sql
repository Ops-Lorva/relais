-- Site par défaut (« Bureau ») : les boîtiers au bureau, pas encore chez
-- un client. Un seul par hub ; il se renomme, ne se supprime pas et son
-- marqueur ne se déplace pas (déclencheurs plus bas). Tout boîtier appairé
-- sans site choisi y arrive ; tout technicien le voit et y agit (vue
-- sites_visibles), sans droit accordé un par un.
--
-- Hub déjà installé (au moins un compte) : le site est créé ici, au nom
-- tiré de la langue du premier admin ; un nom déjà pris par un site
-- existant n'est pas détourné, le site par défaut prend le premier nom
-- libre (« Bureau 2 »…). Un hub neuf le reçoit à l'installation
-- (store.CreerSiteParDefaut). Les boîtiers en service sans site y sont
-- rangés, historique boitier_sites tenu ; un boîtier révoqué garde son
-- site d'alors. Aucune ligne supprimée.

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

-- Boîtiers en service sans site : la ligne d'historique ouverte se ferme,
-- une ligne au site par défaut s'ouvre, à la date de sa création.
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

-- Sites que voit (et où agit) un compte limité : ses sites ouverts
-- (droits directs et groupes) et le site par défaut. Les lecteurs des
-- droits d'un compte lisent SELECT DISTINCT site_id … WHERE
-- utilisateur_id = ? ; sites_ouverts reste la liste des droits accordés.
CREATE VIEW sites_visibles (utilisateur_id, site_id) AS
	SELECT utilisateur_id, site_id FROM sites_ouverts
	UNION
	SELECT u.id, s.id FROM utilisateurs u JOIN sites s ON s.par_defaut = 1;
