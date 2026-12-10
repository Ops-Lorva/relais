-- Rights groups: what an account can do no longer depends on the role
-- but on the account's rights group (internal/droits). An account has a
-- single group. Two shipped groups:
--   1, Administrateur: all the rights, all the sites, not modifiable;
--   2, Technicien: the field rights, modifiable, default group.
-- The utilisateurs.role column stays, kept by the triggers:
-- 'admin' for group 1, 'technicien' for any other. Writing either
-- of the two columns is enough.
--
-- Nothing is deleted: an archived group or a removed right carry
-- retire_le. A right given back is a new row.

CREATE TABLE groupes_droits (
	id        INTEGER PRIMARY KEY,
	nom       TEXT NOT NULL,
	systeme   INTEGER NOT NULL DEFAULT 0 CHECK (systeme IN (0, 1)),
	cree_le   INTEGER NOT NULL,
	retire_le INTEGER                  -- NULL = current group
);

CREATE TABLE groupe_droits (
	groupe_id  INTEGER NOT NULL REFERENCES groupes_droits (id),
	droit      TEXT NOT NULL,
	accorde_le INTEGER NOT NULL,
	retire_le  INTEGER                 -- NULL = granted right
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

-- Field rights of the Technicien group: what a technician did
-- until now.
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

-- An account created with its group: the role follows.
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

-- An account's rights, in one column: "a,b,c" (empty for none). The
-- readers read it in app.Droits.
CREATE VIEW utilisateur_droits (utilisateur_id, droits) AS
	SELECT u.id, IFNULL((SELECT group_concat(g.droit, ',') FROM groupe_droits_en_cours g
		JOIN groupes_droits gd ON gd.id = g.groupe_id AND gd.retire_le IS NULL
		WHERE g.groupe_id = u.groupe_droits_id), '')
	FROM utilisateurs u;
