-- Troisième jalon : le boîtier de terrain. Profils réseau, état du boîtier
-- (profil, réglages appliqués, clés SSH, Wi‑Fi de gestion), sessions de
-- console ouvertes sur le boîtier, connexions SSH remontées. Migration
-- additive : aucune colonne ni ligne retirée. Plages réservées aux tâches
-- du jalon : 210–214 (clés SSH), 215–219 (sessions locales), 220–229
-- (profils), 230–234 (réglages).

-- Profils réseau : un modèle de site (site_id) ou un profil de boîtier
-- (boitier_id), jamais les deux. Une modification crée une nouvelle ligne ;
-- l'ancienne garde remplace_le. contenu est un agentproto.Profil en JSON.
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

-- État du boîtier vu du hub.
ALTER TABLE boitiers ADD COLUMN profils_version INTEGER NOT NULL DEFAULT 0;   -- dernière liste acquittée (profils.ok)
ALTER TABLE boitiers ADD COLUMN profils_empreinte TEXT;                       -- empreinte de la liste envoyée
ALTER TABLE boitiers ADD COLUMN profil_prevu TEXT;
ALTER TABLE boitiers ADD COLUMN profil_actif TEXT;
ALTER TABLE boitiers ADD COLUMN profil_etat TEXT;                             -- actif | essai | retour | echec
ALTER TABLE boitiers ADD COLUMN profil_etat_le INTEGER;
ALTER TABLE boitiers ADD COLUMN reglages_appliques INTEGER NOT NULL DEFAULT 0; -- version appliquée (etat.reglages)
ALTER TABLE boitiers ADD COLUMN reglages_erreur TEXT;
ALTER TABLE boitiers ADD COLUMN cles_version INTEGER NOT NULL DEFAULT 0;      -- dernière liste acquittée (cles_ssh.ok)
ALTER TABLE boitiers ADD COLUMN cles_empreinte TEXT;
ALTER TABLE boitiers ADD COLUMN wifi_ssid TEXT;
ALTER TABLE boitiers ADD COLUMN wifi_source TEXT;                             -- local | hub

-- Sessions de console ouvertes sur le boîtier (page web locale), déposées
-- par l'agent. technicien est l'identifiant annoncé par le boîtier.
ALTER TABLE sessions_terminal ADD COLUMN origine TEXT NOT NULL DEFAULT 'hub' CHECK (origine IN ('hub', 'boitier'));
ALTER TABLE sessions_terminal ADD COLUMN technicien TEXT;

-- Connexions SSH au boîtier, au nom du propriétaire de la clé.
CREATE TABLE connexions_ssh (
	id             INTEGER PRIMARY KEY,
	boitier_id     INTEGER NOT NULL,
	utilisateur_id INTEGER,              -- NULL ou 0 : mot de passe, clé inconnue
	empreinte      TEXT,
	origine        TEXT,                 -- adresse source
	action         TEXT NOT NULL,        -- entree | sortie
	quand          INTEGER NOT NULL,     -- heure du boîtier
	recu_le        INTEGER NOT NULL      -- heure du hub
);
CREATE INDEX connexions_ssh_boitier ON connexions_ssh (boitier_id, quand);
