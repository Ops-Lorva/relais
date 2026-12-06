-- Groupes de droits : ce qu'un compte peut faire ne tient plus au rôle
-- mais au groupe de droits du compte (internal/droits). Un compte a un
-- seul groupe. Deux groupes livrés :
--   1, Administrateur : tous les droits, tous les sites, non modifiable ;
--   2, Technicien : les droits de terrain, modifiable, groupe par défaut.
-- La colonne utilisateurs.role reste, tenue par les déclencheurs :
-- 'admin' pour le groupe 1, 'technicien' pour tout autre. Écrire l'une
-- des deux colonnes suffit.
--
-- Rien ne se supprime : un groupe archivé ou un droit retiré portent
-- retire_le. Un droit rendu est une ligne nouvelle.

CREATE TABLE groupes_droits (
	id        INTEGER PRIMARY KEY,
	nom       TEXT NOT NULL,
	systeme   INTEGER NOT NULL DEFAULT 0 CHECK (systeme IN (0, 1)),
	cree_le   INTEGER NOT NULL,
	retire_le INTEGER                  -- NULL = groupe en cours
);

CREATE TABLE groupe_droits (
	groupe_id  INTEGER NOT NULL REFERENCES groupes_droits (id),
	droit      TEXT NOT NULL,
	accorde_le INTEGER NOT NULL,
	retire_le  INTEGER                 -- NULL = droit accordé
);
CREATE UNIQUE INDEX groupe_droits_actif ON groupe_droits (groupe_id, droit) WHERE retire_le IS NULL;

CREATE VIEW groupe_droits_en_cours AS
	SELECT groupe_id, droit FROM groupe_droits WHERE retire_le IS NULL;

INSERT INTO groupes_droits (id, nom, systeme, cree_le)
SELECT 1, CASE l WHEN 'en' THEN 'Administrator' WHEN 'es' THEN 'Administrador' ELSE 'Administrateur' END, 1,
	CAST(strftime('%s', 'now') AS INTEGER)
FROM (SELECT IFNULL((SELECT langue FROM utilisateurs WHERE role = 'admin' ORDER BY id LIMIT 1), 'fr') AS l);

INSERT INTO groupes_droits (id, nom, systeme, cree_le)
SELECT 2, CASE l WHEN 'en' THEN 'Technician' WHEN 'es' THEN 'Técnico' ELSE 'Technicien' END, 0,
	CAST(strftime('%s', 'now') AS INTEGER)
FROM (SELECT IFNULL((SELECT langue FROM utilisateurs WHERE role = 'admin' ORDER BY id LIMIT 1), 'fr') AS l);

-- Droits de terrain du groupe Technicien : ce qu'un technicien faisait
-- jusqu'ici.
INSERT INTO groupe_droits (groupe_id, droit, accorde_le)
SELECT 2, d.column1, CAST(strftime('%s', 'now') AS INTEGER) FROM (VALUES
	('console.ouvrir'), ('ssh.declare'), ('ssh.libre'), ('web.ouvrir'), ('web.libre'),
	('scripts.lancer'), ('outils.lancer'), ('reseau.profil'), ('fichiers.site'),
	('identifiants.voir'), ('sessions.siennes')) AS d;

ALTER TABLE utilisateurs ADD COLUMN groupe_droits_id INTEGER REFERENCES groupes_droits (id);
UPDATE utilisateurs SET groupe_droits_id = CASE role WHEN 'admin' THEN 1 ELSE 2 END;

CREATE TRIGGER utilisateurs_groupe_droits_defaut AFTER INSERT ON utilisateurs
WHEN NEW.groupe_droits_id IS NULL
BEGIN
	UPDATE utilisateurs SET groupe_droits_id = CASE NEW.role WHEN 'admin' THEN 1 ELSE 2 END WHERE id = NEW.id;
END;

-- Un compte créé avec son groupe : le rôle suit.
CREATE TRIGGER utilisateurs_role_a_la_creation AFTER INSERT ON utilisateurs
WHEN NEW.groupe_droits_id IS NOT NULL AND NEW.role <> CASE NEW.groupe_droits_id WHEN 1 THEN 'admin' ELSE 'technicien' END
BEGIN
	UPDATE utilisateurs SET role = CASE NEW.groupe_droits_id WHEN 1 THEN 'admin' ELSE 'technicien' END WHERE id = NEW.id;
END;

CREATE TRIGGER utilisateurs_role_suit_groupe AFTER UPDATE OF groupe_droits_id ON utilisateurs
WHEN NEW.groupe_droits_id IS NOT NULL AND NEW.role <> CASE NEW.groupe_droits_id WHEN 1 THEN 'admin' ELSE 'technicien' END
BEGIN
	UPDATE utilisateurs SET role = CASE NEW.groupe_droits_id WHEN 1 THEN 'admin' ELSE 'technicien' END WHERE id = NEW.id;
END;

CREATE TRIGGER utilisateurs_groupe_suit_role AFTER UPDATE OF role ON utilisateurs
WHEN (NEW.role = 'admin') <> (IFNULL(NEW.groupe_droits_id, 0) = 1)
BEGIN
	UPDATE utilisateurs SET groupe_droits_id = CASE NEW.role WHEN 'admin' THEN 1 ELSE 2 END WHERE id = NEW.id;
END;

-- Droits d'un compte, en une colonne : « a,b,c » (vide pour aucun). Les
-- lecteurs la lisent dans app.Droits.
CREATE VIEW utilisateur_droits (utilisateur_id, droits) AS
	SELECT u.id, IFNULL((SELECT group_concat(g.droit, ',') FROM groupe_droits_en_cours g
		JOIN groupes_droits gd ON gd.id = g.groupe_id AND gd.retire_le IS NULL
		WHERE g.groupe_id = u.groupe_droits_id), '')
	FROM utilisateurs u;
