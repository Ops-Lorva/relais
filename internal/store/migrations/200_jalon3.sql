-- Third milestone: the field box. Network profiles, state of the box
-- (profile, applied settings, SSH keys, management Wi‑Fi), console
-- sessions opened on the box, reported SSH connections. Additive
-- migration: no column or row removed. Ranges reserved for the tasks
-- of the milestone: 210–214 (SSH keys), 215–219 (local sessions), 220–229
-- (profiles), 230–234 (settings).

-- Network profiles: a site template (site_id) or a box profile
-- (boitier_id), never both. A modification creates a new row;
-- the old one keeps remplace_le. contenu is an agentproto.Profil in JSON.
CREATE TABLE profils_reseau (
	id          INTEGER PRIMARY KEY,
	site_id     INTEGER,
	boitier_id  INTEGER,
	nom         TEXT NOT NULL,
	contenu     TEXT NOT NULL,
	version     INTEGER NOT NULL,
	origine     TEXT NOT NULL DEFAULT 'hub' CHECK (origine IN ('hub', 'boitier')),
	cree_par    INTEGER,
	cree_le     INTEGER,
	remplace_le INTEGER,
	retire_le   INTEGER,
	CHECK ((site_id IS NULL) <> (boitier_id IS NULL))
);
CREATE UNIQUE INDEX profils_reseau_site ON profils_reseau (site_id, nom)
	WHERE site_id IS NOT NULL AND remplace_le IS NULL AND retire_le IS NULL;
CREATE UNIQUE INDEX profils_reseau_boitier ON profils_reseau (boitier_id, nom)
	WHERE boitier_id IS NOT NULL AND remplace_le IS NULL AND retire_le IS NULL;

-- State of the box as seen from the hub.
ALTER TABLE boitiers ADD COLUMN profils_version INTEGER NOT NULL DEFAULT 0;   -- last acknowledged list (profils.ok)
ALTER TABLE boitiers ADD COLUMN profils_empreinte TEXT;                       -- fingerprint of the sent list
ALTER TABLE boitiers ADD COLUMN profil_prevu TEXT;
ALTER TABLE boitiers ADD COLUMN profil_actif TEXT;
ALTER TABLE boitiers ADD COLUMN profil_etat TEXT;                             -- actif | essai | retour | echec
ALTER TABLE boitiers ADD COLUMN profil_etat_le INTEGER;
ALTER TABLE boitiers ADD COLUMN reglages_appliques INTEGER NOT NULL DEFAULT 0; -- applied version (etat.reglages)
ALTER TABLE boitiers ADD COLUMN reglages_erreur TEXT;
ALTER TABLE boitiers ADD COLUMN cles_version INTEGER NOT NULL DEFAULT 0;      -- last acknowledged list (cles_ssh.ok)
ALTER TABLE boitiers ADD COLUMN cles_empreinte TEXT;
ALTER TABLE boitiers ADD COLUMN wifi_ssid TEXT;
ALTER TABLE boitiers ADD COLUMN wifi_source TEXT;                             -- local | hub

-- Console sessions opened on the box (local web page), dropped
-- by the agent. technicien is the identifier announced by the box.
ALTER TABLE sessions_terminal ADD COLUMN origine TEXT NOT NULL DEFAULT 'hub' CHECK (origine IN ('hub', 'boitier'));
ALTER TABLE sessions_terminal ADD COLUMN technicien TEXT;

-- SSH connections to the box, on behalf of the key's owner.
CREATE TABLE connexions_ssh (
	id             INTEGER PRIMARY KEY,
	boitier_id     INTEGER NOT NULL,
	utilisateur_id INTEGER,              -- NULL or 0: password, unknown key
	empreinte      TEXT,
	origine        TEXT,                 -- source address
	action         TEXT NOT NULL,        -- entree | sortie
	quand          INTEGER NOT NULL,     -- box time
	recu_le        INTEGER NOT NULL      -- hub time
);
CREATE INDEX connexions_ssh_boitier ON connexions_ssh (boitier_id, quand);
