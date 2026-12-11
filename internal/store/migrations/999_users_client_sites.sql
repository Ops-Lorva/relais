-- Client accounts: a customer reads the documentation (networks,
-- devices, racks, topology) of the sites granted to it, nothing else.
-- A client is never a technician: no rights group (utilisateur_droits
-- gives it no right), not admin, not "all sites", never in a site group
-- nor in a direct site right, and it does not see the default site
-- through sites_visibles. Its sites are in client_sites only; the web
-- middleware (internal/auth) lets it reach an explicit list of pages.
-- An account is created client or not, and stays so.
--
-- Nothing is deleted: a revoked site carries revoked_at; a site granted
-- again is a new row.

ALTER TABLE utilisateurs ADD COLUMN client INTEGER NOT NULL DEFAULT 0 CHECK (client IN (0, 1));

CREATE TABLE client_sites (
	user_id    INTEGER NOT NULL REFERENCES utilisateurs (id),
	site_id    INTEGER NOT NULL REFERENCES sites (id),
	granted_by INTEGER REFERENCES utilisateurs (id),
	granted_at INTEGER NOT NULL,
	revoked_at INTEGER                 -- NULL = current grant
);
CREATE UNIQUE INDEX client_sites_current_grant ON client_sites (user_id, site_id) WHERE revoked_at IS NULL;
CREATE INDEX client_sites_site ON client_sites (site_id);

CREATE VIEW client_sites_current (user_id, site_id) AS
	SELECT user_id, site_id FROM client_sites WHERE revoked_at IS NULL;

-- A client gets no rights group: the default group of migration 850
-- now only applies to the other accounts.
DROP TRIGGER utilisateurs_groupe_droits_defaut;
CREATE TRIGGER utilisateurs_groupe_droits_defaut AFTER INSERT ON utilisateurs
WHEN NEW.groupe_droits_id IS NULL AND NEW.client = 0
BEGIN
	UPDATE utilisateurs SET groupe_droits_id = CASE NEW.role WHEN 'admin' THEN 1 ELSE 2 END WHERE id = NEW.id;
END;

CREATE TRIGGER utilisateurs_client_creation BEFORE INSERT ON utilisateurs
WHEN NEW.client = 1 AND (NEW.role <> 'technicien' OR NEW.tous_sites <> 0 OR NEW.groupe_droits_id IS NOT NULL)
BEGIN
	SELECT RAISE(ABORT, 'client account: no role, group or all sites');
END;

CREATE TRIGGER utilisateurs_client_fixe BEFORE UPDATE ON utilisateurs
WHEN NEW.client IS NOT OLD.client
	OR (NEW.client = 1 AND (NEW.role <> 'technicien' OR NEW.tous_sites <> 0 OR NEW.groupe_droits_id IS NOT NULL
		OR NEW.pin_empreinte IS NOT NULL))
BEGIN
	SELECT RAISE(ABORT, 'client account: no role, group, all sites or PIN');
END;

-- Nothing that opens a box or the hub's API: no SSH key, no SSH config
-- token, no API key.
CREATE TRIGGER cles_ssh_pas_client BEFORE INSERT ON cles_ssh
WHEN (SELECT client FROM utilisateurs WHERE id = NEW.utilisateur_id) = 1
BEGIN
	SELECT RAISE(ABORT, 'client account: no SSH key');
END;

CREATE TRIGGER jetons_config_ssh_pas_client BEFORE INSERT ON jetons_config_ssh
WHEN (SELECT client FROM utilisateurs WHERE id = NEW.utilisateur_id) = 1
BEGIN
	SELECT RAISE(ABORT, 'client account: no SSH config token');
END;

CREATE TRIGGER cles_api_pas_client BEFORE INSERT ON cles_api
WHEN (SELECT client FROM utilisateurs WHERE id = NEW.utilisateur_id) = 1
BEGIN
	SELECT RAISE(ABORT, 'client account: no API key');
END;

CREATE TRIGGER utilisateur_sites_droits_pas_client BEFORE INSERT ON utilisateur_sites_droits
WHEN (SELECT client FROM utilisateurs WHERE id = NEW.utilisateur_id) = 1
BEGIN
	SELECT RAISE(ABORT, 'client account: sites through client_sites only');
END;

CREATE TRIGGER utilisateur_groupes_pas_client BEFORE INSERT ON utilisateur_groupes
WHEN (SELECT client FROM utilisateurs WHERE id = NEW.utilisateur_id) = 1
BEGIN
	SELECT RAISE(ABORT, 'client account: no site group');
END;

CREATE TRIGGER client_sites_client_seul BEFORE INSERT ON client_sites
WHEN IFNULL((SELECT client FROM utilisateurs WHERE id = NEW.user_id), 0) <> 1
BEGIN
	SELECT RAISE(ABORT, 'client_sites: client accounts only');
END;

-- Sites a technician sees: those of migration 800, clients left out
-- (the default site included).
DROP VIEW sites_visibles;
CREATE VIEW sites_visibles (utilisateur_id, site_id) AS
	SELECT o.utilisateur_id, o.site_id FROM sites_ouverts o JOIN utilisateurs u ON u.id = o.utilisateur_id AND u.client = 0
	UNION
	SELECT u.id, s.id FROM utilisateurs u JOIN sites s ON s.par_defaut = 1 WHERE u.client = 0;
