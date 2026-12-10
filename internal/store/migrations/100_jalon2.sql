-- Second milestone: personal PINs, two-factor authentication, invitations,
-- notifications, tunnel, files served by the boxes, script
-- sources. Additive migration: no column or row removed. The
-- reglages.pin_technicien row of the first milestone stays, ignored. The new tables
-- declare no foreign key: their links are kept by the code.

-- Personal technician PIN. pin_empreinte is sealed (JSON {kdf, empreinte}).
-- The short identifier is not secret: its uniqueness reveals nothing.
ALTER TABLE utilisateurs ADD COLUMN pin_empreinte BLOB;
ALTER TABLE utilisateurs ADD COLUMN pin_le INTEGER;
ALTER TABLE utilisateurs ADD COLUMN identifiant TEXT;
CREATE UNIQUE INDEX utilisateurs_identifiant ON utilisateurs (lower(identifiant)) WHERE identifiant IS NOT NULL;

-- Two-factor authentication.
CREATE TABLE totp (
	id             INTEGER PRIMARY KEY,
	utilisateur_id INTEGER NOT NULL,
	nom            TEXT NOT NULL,
	secret         BLOB NOT NULL,              -- sealed
	dernier_pas    INTEGER NOT NULL DEFAULT 0, -- last accepted 30 s step
	cree_le        INTEGER,
	confirme_le    INTEGER,                    -- NULL = enrolment not finished
	retire_le      INTEGER
);
CREATE INDEX totp_utilisateur ON totp (utilisateur_id);

CREATE TABLE passkeys (
	id             INTEGER PRIMARY KEY,
	utilisateur_id INTEGER NOT NULL,
	nom            TEXT NOT NULL,
	credential_id  BLOB NOT NULL UNIQUE,
	cle_publique   BLOB NOT NULL,
	aaguid         BLOB,
	compteur       INTEGER NOT NULL DEFAULT 0,
	transports     TEXT DEFAULT '',
	drapeaux       INTEGER DEFAULT 0,
	cree_le        INTEGER,
	utilisee_le    INTEGER,
	retiree_le     INTEGER
);
CREATE INDEX passkeys_utilisateur ON passkeys (utilisateur_id);

CREATE TABLE codes_secours (
	id             INTEGER PRIMARY KEY,
	utilisateur_id INTEGER NOT NULL,
	code_hash      TEXT NOT NULL,   -- store.HashJeton
	cree_le        INTEGER,
	utilise_le     INTEGER,
	remplace_le    INTEGER
);
CREATE INDEX codes_secours_utilisateur ON codes_secours (utilisateur_id);

CREATE TABLE defis_webauthn (
	id             TEXT PRIMARY KEY,
	utilisateur_id INTEGER,
	session_hash   TEXT,
	usage          TEXT NOT NULL CHECK (usage IN ('inscription', 'connexion', 'elevation')),
	donnees        TEXT NOT NULL,
	cree_le        INTEGER,
	expire_le      INTEGER NOT NULL,
	utilise_le     INTEGER
);

-- A session opened before this migration must enrol a second factor.
ALTER TABLE sessions_web ADD COLUMN etat TEXT NOT NULL DEFAULT 'inscription'
	CHECK (etat IN ('deuxfa', 'inscription', 'ok'));
ALTER TABLE sessions_web ADD COLUMN facteur TEXT;   -- passkey | totp | secours

-- Revalidation: elevation tokens bound to a session.
CREATE TABLE elevations (
	jeton_hash   TEXT PRIMARY KEY,
	session_hash TEXT NOT NULL,
	cree_le      INTEGER,
	expire_le    INTEGER NOT NULL
);

-- Invitations by single-use link.
CREATE TABLE invitations (
	jeton_hash     TEXT PRIMARY KEY,
	utilisateur_id INTEGER NOT NULL,
	cree_par       INTEGER,
	cree_le        INTEGER,
	expire_le      INTEGER NOT NULL,
	utilise_le     INTEGER,
	annulee_le     INTEGER
);
CREATE INDEX invitations_utilisateur ON invitations (utilisateur_id);

-- Notifications.
CREATE TABLE webhooks (
	id           INTEGER PRIMARY KEY,
	nom          TEXT NOT NULL,
	type         TEXT NOT NULL CHECK (type IN ('discord', 'slack', 'json')),
	url          BLOB NOT NULL,                -- sealed
	secret       BLOB,                         -- sealed, json only
	evenements   TEXT NOT NULL DEFAULT '',     -- comma-separated types
	langue       TEXT NOT NULL DEFAULT 'en',
	actif        INTEGER NOT NULL DEFAULT 1,
	cree_par     INTEGER,
	cree_le      INTEGER,
	desactive_le INTEGER
);

CREATE TABLE abonnements (
	utilisateur_id INTEGER NOT NULL,
	evenement      TEXT NOT NULL,
	actif          INTEGER NOT NULL,
	maj_le         INTEGER,
	PRIMARY KEY (utilisateur_id, evenement)
);

CREATE TABLE envois (
	id              INTEGER PRIMARY KEY,
	canal           TEXT NOT NULL CHECK (canal IN ('mail', 'webhook')),
	cible           TEXT NOT NULL,             -- utilisateur:<id> | webhook:<id> | test
	evenement       TEXT,
	charge          BLOB NOT NULL,             -- sealed
	cree_le         INTEGER,
	essais          INTEGER NOT NULL DEFAULT 0,
	prochain_le     INTEGER NOT NULL,
	envoye_le       INTEGER,
	abandonne_le    INTEGER,
	derniere_erreur TEXT
);
CREATE INDEX envois_a_faire ON envois (prochain_le) WHERE envoye_le IS NULL AND abandonne_le IS NULL;

-- Tunnel and technician lists per box.
ALTER TABLE boitiers ADD COLUMN ip_tunnel_cible TEXT;   -- renumbering in progress
ALTER TABLE boitiers ADD COLUMN tunnel_version INTEGER NOT NULL DEFAULT 0;
ALTER TABLE boitiers ADD COLUMN techniciens_version INTEGER NOT NULL DEFAULT 0;
ALTER TABLE boitiers ADD COLUMN techniciens_empreinte TEXT;

-- History of the tunnel addresses; the current row has au = NULL.
CREATE TABLE boitier_ips (
	boitier_id INTEGER NOT NULL,
	ip         TEXT NOT NULL,
	reseau     TEXT,
	du         INTEGER NOT NULL,
	au         INTEGER
);
CREATE INDEX boitier_ips_boitier ON boitier_ips (boitier_id);
INSERT INTO boitier_ips (boitier_id, ip, reseau, du, au)
	SELECT id, ip_tunnel, NULL, IFNULL(cree_le, 0), NULL FROM boitiers WHERE ip_tunnel IS NOT NULL;

-- An already installed hub does not go through the wizard again.
INSERT INTO meta (cle, valeur)
	SELECT 'installation_etape', 'fini' WHERE EXISTS (SELECT 1 FROM utilisateurs);

-- Library files prepared on a box.
CREATE TABLE transferts (
	id            INTEGER PRIMARY KEY,
	boitier_id    INTEGER NOT NULL,
	fichier_id    INTEGER NOT NULL,
	demande_par   INTEGER,
	demande_le    INTEGER NOT NULL,
	jusqua        INTEGER NOT NULL,   -- end of the service window
	telecharge_le INTEGER,
	pret_le       INTEGER,
	erreur        TEXT,
	annule_le     INTEGER
);
CREATE INDEX transferts_boitier_fichier ON transferts (boitier_id, fichier_id);

-- Script and configuration sources.
ALTER TABLE scripts ADD COLUMN dossier TEXT NOT NULL DEFAULT '';
ALTER TABLE scripts ADD COLUMN origine TEXT NOT NULL DEFAULT 'import' CHECK (origine IN ('import', 'source'));
ALTER TABLE scripts ADD COLUMN source_element_id INTEGER;
ALTER TABLE scripts ADD COLUMN retire_le INTEGER;
ALTER TABLE fichiers ADD COLUMN source_element_id INTEGER;

CREATE TABLE sources (
	id            INTEGER PRIMARY KEY,
	nom           TEXT NOT NULL,
	type          TEXT NOT NULL CHECK (type IN ('github', 'archive')),
	depot         TEXT,                          -- owner/repository
	ref           TEXT NOT NULL DEFAULT 'main',
	url           TEXT,                          -- tar.gz archive
	entete_nom    TEXT,
	secret        BLOB,                          -- sealed: token or header value
	officielle    INTEGER NOT NULL DEFAULT 0,
	active        INTEGER NOT NULL DEFAULT 1,
	intervalle    INTEGER NOT NULL DEFAULT 21600, -- seconds between two synchronisations
	revision      TEXT,
	synchro_le    INTEGER,
	erreur        TEXT,
	cree_par      INTEGER,
	cree_le       INTEGER,
	desactivee_le INTEGER
);
INSERT INTO sources (nom, type, depot, ref, officielle, active, cree_le)
	VALUES ('Relais', 'github', 'Ops-Lorva/relais-library', 'main', 1, 1, unixepoch());

CREATE TABLE source_elements (
	id         INTEGER PRIMARY KEY,
	source_id  INTEGER NOT NULL,
	type       TEXT NOT NULL CHECK (type IN ('script', 'fichier')),
	chemin     TEXT NOT NULL,
	nom        TEXT,
	version    TEXT,
	manifeste  TEXT,
	taille     INTEGER,
	sha512     TEXT,
	md5        TEXT,
	donnees    TEXT,            -- encrypted file, relative to RELAIS_DATA_DIR
	revision   TEXT NOT NULL,
	vu_le      INTEGER,
	disparu_le INTEGER
);
CREATE INDEX source_elements_presents ON source_elements (source_id, chemin) WHERE disparu_le IS NULL;
