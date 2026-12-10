-- Fifth milestone: executed scripts. Publishing keys and
-- signatures, publications, credential vault, executions and the files
-- they drop, agent updates, per-site folders.
-- Additive migration: no row removed. Ranges reserved for the tasks
-- of the milestone: 510–514 (T3, credentials), 515–519 (T6, publication),
-- 520–524 (T7, executions), 525–529 (T10, agent update).

-- Publishing keys. id: 16 hex of SHA-256 of the public key
-- (signature.ID); publique: Ed25519 in base64; privee: private key
-- encrypted by passphrase (kdf describes its parameters), NULL for
-- an offline key (relais-sign). A rotation is signed by the
-- previous key (rotation_par): rotation_signature signs the
-- relais-cle-v1 payload of the new one. A removed key keeps its row.
CREATE TABLE cles_publication (
	id                 TEXT PRIMARY KEY,
	publique           TEXT NOT NULL,
	privee             BLOB,
	kdf                TEXT,
	cree_par           INTEGER,             -- user
	cree_le            INTEGER,
	retiree_le         INTEGER,
	rotation_signature TEXT,
	rotation_par       TEXT
);

-- Signatures made: one per script version, one per version and
-- architecture of the agent (objet_id = scripts.id or majs_agent.id).
-- charge_sha256: hash of the signed canonical payload.
CREATE TABLE signatures (
	id            INTEGER PRIMARY KEY,
	type          TEXT NOT NULL CHECK (type IN ('script', 'agent')),
	objet_id      INTEGER NOT NULL,
	cle_id        TEXT NOT NULL,
	charge_sha256 TEXT NOT NULL,
	signature     TEXT NOT NULL,
	hors_ligne    INTEGER NOT NULL,         -- 1: pasted signature (relais-sign)
	signe_par     INTEGER,
	signe_le      INTEGER
);
CREATE INDEX signatures_objet ON signatures (type, objet_id);

-- Publications of a signed script. cible: "tous" or JSON
-- {"sites":[…],"boitiers":[…]}. Removal through retire_le.
CREATE TABLE publications (
	id         INTEGER PRIMARY KEY,
	script_id  INTEGER NOT NULL REFERENCES scripts (id),
	cible      TEXT NOT NULL,
	publie_par INTEGER,
	publie_le  INTEGER,
	retire_le  INTEGER
);
CREATE INDEX publications_script ON publications (script_id);

-- The box's list of scripts (agentproto.Scripts.Version acknowledged by
-- scripts.ok), its fingerprint, the trust state (agentproto.ConfianceEtat
-- in JSON) and the agent version targeted by a rollout.
ALTER TABLE boitiers ADD COLUMN scripts_version INTEGER NOT NULL DEFAULT 0;
ALTER TABLE boitiers ADD COLUMN scripts_empreinte TEXT;
ALTER TABLE boitiers ADD COLUMN confiance TEXT;
ALTER TABLE boitiers ADD COLUMN version_cible TEXT;

-- Credential vault of the devices. The values are sealed by
-- chiffrement.Trousseau and never redisplayed. Scope: global, site
-- (site_id), box (boitier_id) or console port (boitier_id, port_id).
-- Removal through retire_le.
CREATE TABLE identifiants (
	id          INTEGER PRIMARY KEY,
	nom         TEXT NOT NULL,
	utilisateur BLOB,
	mdp         BLOB,
	enable      BLOB,
	cle_ssh     BLOB,
	snmp        BLOB,
	portee      TEXT NOT NULL CHECK (portee IN ('global', 'site', 'boitier', 'port')),
	site_id     INTEGER REFERENCES sites (id),
	boitier_id  INTEGER REFERENCES boitiers (id),
	port_id     TEXT,
	cree_par    INTEGER,
	cree_le     INTEGER,
	modifie_le  INTEGER,
	retire_le   INTEGER
);

-- Script executions, launched by the hub (id chosen by the hub) or on
-- the box (reported by execution.locale). params: JSON without any
-- secret; etapes: []agentproto.ExecutionEtat in JSON; sortie: path
-- of the encrypted output, relative to RELAIS_DATA_DIR; destination: that
-- of the dropped files (agentproto.LireDestination).
CREATE TABLE executions (
	id              TEXT PRIMARY KEY,
	boitier_id      INTEGER NOT NULL REFERENCES boitiers (id),
	site_id         INTEGER,
	script_id       INTEGER,                -- NULL: local script
	slug            TEXT,
	version         TEXT,
	local           INTEGER NOT NULL DEFAULT 0,
	lance_par       INTEGER,                -- user
	technicien      TEXT,                   -- identifier entered on the box
	origine         TEXT NOT NULL CHECK (origine IN ('hub', 'web', 'ssh')),
	params          TEXT,
	identifiant_id  INTEGER,
	connexion       TEXT,
	destination     TEXT,
	etat            TEXT NOT NULL CHECK (etat IN ('preparation', 'encours', 'ok', 'echec', 'annulee', 'interrompue')),
	etapes          TEXT,
	debut           INTEGER,
	fin             INTEGER,
	code            INTEGER,
	derniere_erreur TEXT,
	sortie          TEXT
);
CREATE INDEX executions_boitier ON executions (boitier_id, debut);

-- Files dropped by relais_deposer (POST /agent/v1/depots), encrypted
-- at rest, attached to the execution. No foreign key to executions:
-- the drop of an execution launched offline can precede its
-- execution.locale. fichier_id: copy filed in the library or the
-- site's folder according to destination, NULL otherwise (erreur_rangement says
-- why).
CREATE TABLE depots (
	id               INTEGER PRIMARY KEY,
	execution_id     TEXT NOT NULL,
	boitier_id       INTEGER NOT NULL REFERENCES boitiers (id),
	nom              TEXT NOT NULL,
	taille           INTEGER,
	sha256           TEXT,
	chemin           TEXT,
	destination      TEXT,
	fichier_id       INTEGER REFERENCES fichiers (id),
	erreur_rangement TEXT,
	recu_le          INTEGER,
	UNIQUE (boitier_id, execution_id, nom)
);

-- Agent packages known to the hub (GitHub Release or uploaded), encrypted
-- at rest; chemin relative to RELAIS_DATA_DIR.
CREATE TABLE majs_agent (
	id         INTEGER PRIMARY KEY,
	version    TEXT NOT NULL,
	arch       TEXT NOT NULL,
	sha256     TEXT NOT NULL,
	taille     INTEGER,
	chemin     TEXT,
	origine    TEXT,                        -- "github" | "televerse"
	ajoute_par INTEGER,
	ajoute_le  INTEGER,
	UNIQUE (version, arch)
);

-- Rollouts of an agent version: auto (progressive) or
-- manual policy; arrete_le: stopped at the first failure or by hand.
CREATE TABLE deploiements (
	id         INTEGER PRIMARY KEY,
	version    TEXT NOT NULL,
	politique  TEXT NOT NULL CHECK (politique IN ('auto', 'manuel')),
	lance_par  INTEGER,
	lance_le   INTEGER,
	fini_le    INTEGER,
	arrete_le  INTEGER
);

-- State of a box in a rollout (agentproto.MajEtat.Etat, or
-- "attente" before sending).
CREATE TABLE deploiement_boitiers (
	deploiement_id INTEGER NOT NULL REFERENCES deploiements (id),
	boitier_id     INTEGER NOT NULL REFERENCES boitiers (id),
	etat           TEXT NOT NULL,
	maj_le         INTEGER,
	raison         TEXT,
	PRIMARY KEY (deploiement_id, boitier_id)
);

-- Per-site folders: a site's file tree is made of the same
-- folders as the library, marked with its site_id (NULL = folder of
-- the library). Each folder of a site carries its site_id; the root
-- of a site is its only folder without a parent, with an empty name (the displayed
-- name is the site's). The names stay unique per parent folder,
-- but a site can have a folder with the same name as a folder of the
-- library: the unique index dossiers_nom is replaced by two partial
-- indexes (no row touched).
ALTER TABLE dossiers ADD COLUMN site_id INTEGER REFERENCES sites (id);
DROP INDEX dossiers_nom;
CREATE UNIQUE INDEX dossiers_nom_bibliotheque ON dossiers (IFNULL(parent_id, 0), nom) WHERE site_id IS NULL;
CREATE UNIQUE INDEX dossiers_nom_site ON dossiers (site_id, IFNULL(parent_id, 0), nom) WHERE site_id IS NOT NULL;
CREATE INDEX dossiers_site ON dossiers (site_id);
