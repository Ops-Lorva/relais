-- Schéma complet du jalon 1. Heures en secondes Unix UTC (INTEGER).
-- Aucune suppression physique : on désactive, on retire, on révoque.
-- Ce fichier ne se modifie plus : toute évolution passe par une nouvelle migration.

CREATE TABLE meta (
	cle    TEXT PRIMARY KEY,   -- temoin, jeton_installation, reglages_version, demo
	valeur BLOB
);

CREATE TABLE utilisateurs (
	id                 INTEGER PRIMARY KEY,
	email              TEXT UNIQUE NOT NULL,
	nom                TEXT NOT NULL,
	role               TEXT NOT NULL CHECK (role IN ('admin', 'technicien')),
	tous_sites         INTEGER NOT NULL DEFAULT 1,
	mdp_hash           TEXT NOT NULL,
	actif              INTEGER NOT NULL DEFAULT 1,
	cree_le            INTEGER NOT NULL,
	derniere_connexion INTEGER,
	desactive_le       INTEGER
);

CREATE TABLE sites (
	id      INTEGER PRIMARY KEY,
	nom     TEXT UNIQUE NOT NULL,
	adresse TEXT DEFAULT '',
	contact TEXT DEFAULT '',
	notes   TEXT DEFAULT '',
	cree_le INTEGER
);

CREATE TABLE utilisateur_sites (
	utilisateur_id INTEGER NOT NULL REFERENCES utilisateurs (id),
	site_id        INTEGER NOT NULL REFERENCES sites (id),
	PRIMARY KEY (utilisateur_id, site_id)
);

CREATE TABLE sessions_web (
	jeton_hash     TEXT PRIMARY KEY,   -- store.HashJeton du cookie
	utilisateur_id INTEGER NOT NULL REFERENCES utilisateurs (id),
	cree_le        INTEGER,
	expire_le      INTEGER NOT NULL
);
CREATE INDEX sessions_web_utilisateur ON sessions_web (utilisateur_id);

CREATE TABLE cles_ssh (
	id             INTEGER PRIMARY KEY,
	utilisateur_id INTEGER REFERENCES utilisateurs (id),
	nom            TEXT,
	type           TEXT,
	cle            TEXT,
	empreinte      TEXT,      -- SHA256:…
	ajoutee_le     INTEGER,
	retiree_le     INTEGER
);
CREATE UNIQUE INDEX cles_ssh_active ON cles_ssh (utilisateur_id, empreinte) WHERE retiree_le IS NULL;

CREATE TABLE boitiers (
	id               INTEGER PRIMARY KEY,
	nom              TEXT UNIQUE NOT NULL,
	site_id          INTEGER REFERENCES sites (id),   -- NULL = sans site
	ip_tunnel        TEXT UNIQUE,
	jeton_hash       TEXT UNIQUE,                     -- store.HashJeton du jeton d'agent
	cle_wg           TEXT,
	version_agent    TEXT,
	nom_hote         TEXT,
	reseau_json      TEXT,                            -- agentproto.Reseau
	vu_le            INTEGER,
	reglages_version INTEGER NOT NULL DEFAULT 0,
	cree_le          INTEGER,
	revoque_le       INTEGER
);

-- Historique des sites d'un boîtier ; la ligne courante a au = NULL.
CREATE TABLE boitier_sites (
	boitier_id INTEGER NOT NULL REFERENCES boitiers (id),
	site_id    INTEGER REFERENCES sites (id),         -- NULL = sans site
	du         INTEGER NOT NULL,
	au         INTEGER
);
CREATE INDEX boitier_sites_boitier ON boitier_sites (boitier_id, du);

CREATE TABLE codes_appairage (
	code_hash  TEXT PRIMARY KEY,   -- store.HashJeton(agentproto.NormaliserCode(code))
	nom        TEXT NOT NULL,      -- nom du futur boîtier
	site_id    INTEGER REFERENCES sites (id),
	cree_par   INTEGER REFERENCES utilisateurs (id),
	cree_le    INTEGER,
	expire_le  INTEGER NOT NULL,
	utilise_le INTEGER,
	boitier_id INTEGER REFERENCES boitiers (id)
);

CREATE TABLE ports_console (
	boitier_id INTEGER NOT NULL REFERENCES boitiers (id),
	port_id    TEXT NOT NULL,      -- "console1"…
	nom        TEXT DEFAULT '',
	adaptateur INTEGER DEFAULT 0,
	repond     INTEGER DEFAULT 0,
	vitesse    INTEGER DEFAULT 0,
	serie      TEXT DEFAULT '',   -- équipement branché
	maj_le     INTEGER,
	PRIMARY KEY (boitier_id, port_id)
);

CREATE TABLE equipements (
	id              INTEGER PRIMARY KEY,
	serie           TEXT UNIQUE NOT NULL,
	nom             TEXT DEFAULT '',
	modele          TEXT DEFAULT '',
	version         TEXT DEFAULT '',
	adresse_gestion TEXT DEFAULT '',
	source          TEXT DEFAULT '',   -- console | cdp | lldp | scan
	connexions_json TEXT DEFAULT '[]',
	boitier_id      INTEGER REFERENCES boitiers (id),
	port_id         TEXT,
	site_id         INTEGER REFERENCES sites (id),
	vu_le           INTEGER
);

CREATE TABLE dossiers (
	id        INTEGER PRIMARY KEY,
	parent_id INTEGER REFERENCES dossiers (id),  -- NULL = racine
	nom       TEXT NOT NULL,
	cree_le   INTEGER
);
CREATE UNIQUE INDEX dossiers_nom ON dossiers (IFNULL(parent_id, 0), nom);

CREATE TABLE fichiers (
	id            INTEGER PRIMARY KEY,
	dossier_id    INTEGER NOT NULL REFERENCES dossiers (id),
	nom           TEXT,
	taille        INTEGER,
	sha512        TEXT,
	md5           TEXT,
	type          TEXT DEFAULT '',
	compatibilite TEXT DEFAULT '',
	notes         TEXT DEFAULT '',
	chemin        TEXT,   -- relatif à RELAIS_DATA_DIR
	ajoute_par    INTEGER REFERENCES utilisateurs (id),
	ajoute_le     INTEGER
);
CREATE UNIQUE INDEX fichiers_nom ON fichiers (dossier_id, nom);

CREATE TABLE scripts (
	id         INTEGER PRIMARY KEY,
	slug       TEXT,
	nom        TEXT,
	version    TEXT,
	public     TEXT,      -- client | technicien
	besoin     TEXT DEFAULT '',   -- liste séparée par des virgules
	manifeste  TEXT,      -- relais.yaml d'origine
	chemin     TEXT,      -- archive chiffrée, relative à RELAIS_DATA_DIR
	etat       TEXT NOT NULL DEFAULT 'brouillon',
	importe_par INTEGER REFERENCES utilisateurs (id),
	importe_le INTEGER,
	UNIQUE (slug, version)
);

CREATE TABLE reglages (
	cle     TEXT PRIMARY KEY,
	valeur  BLOB,
	chiffre INTEGER NOT NULL DEFAULT 0   -- 1 = valeur scellée par chiffrement.Trousseau
);

CREATE TABLE sessions_terminal (
	id          INTEGER PRIMARY KEY,
	boitier_id  INTEGER NOT NULL REFERENCES boitiers (id),
	port_id     TEXT,
	type        TEXT DEFAULT 'console',   -- console | shell
	ouverte_par INTEGER REFERENCES utilisateurs (id),
	debut       INTEGER NOT NULL,
	fin         INTEGER,                           -- NULL = en cours
	octets      INTEGER DEFAULT 0,
	chemin      TEXT,                              -- enregistrement chiffré, relatif à RELAIS_DATA_DIR
	titre       TEXT DEFAULT ''
);
CREATE INDEX sessions_terminal_boitier ON sessions_terminal (boitier_id, debut);

CREATE TABLE journal (
	id         INTEGER PRIMARY KEY,
	quand      INTEGER NOT NULL,
	acteur_id  INTEGER REFERENCES utilisateurs (id),   -- NULL = système ou boîtier
	acteur     TEXT NOT NULL,
	boitier_id INTEGER REFERENCES boitiers (id),
	action     TEXT NOT NULL,
	detail     TEXT DEFAULT ''
);
CREATE INDEX journal_boitier ON journal (boitier_id, id);
CREATE INDEX journal_acteur ON journal (acteur_id, id);

CREATE TRIGGER journal_sans_update BEFORE UPDATE ON journal
BEGIN
	SELECT RAISE(ABORT, 'journal non modifiable');
END;

CREATE TRIGGER journal_sans_delete BEFORE DELETE ON journal
BEGIN
	SELECT RAISE(ABORT, 'journal non modifiable');
END;
