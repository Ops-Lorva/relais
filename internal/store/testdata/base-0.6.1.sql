-- Base témoin 0.6.1 : schéma produit par store.Ouvrir au tag hub-0.6.1
-- (scripts/base-061.sh), puis données écrites à la main.

CREATE TABLE schema_migrations (
		version     TEXT PRIMARY KEY,
		appliquee_le INTEGER NOT NULL
	);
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
, pin_empreinte BLOB, pin_le INTEGER, identifiant TEXT, langue TEXT NOT NULL DEFAULT 'fr' CHECK (langue IN ('fr', 'en', 'es')));
CREATE TABLE sites (
	id      INTEGER PRIMARY KEY,
	nom     TEXT UNIQUE NOT NULL,
	adresse TEXT DEFAULT '',
	contact TEXT DEFAULT '',
	notes   TEXT DEFAULT '',
	cree_le INTEGER
);
CREATE TABLE "utilisateur_sites_droits" (
	utilisateur_id INTEGER NOT NULL REFERENCES utilisateurs (id),
	site_id        INTEGER NOT NULL REFERENCES sites (id), accorde_le INTEGER, retire_le INTEGER,
	PRIMARY KEY (utilisateur_id, site_id)
);
CREATE TABLE sessions_web (
	jeton_hash     TEXT PRIMARY KEY,   -- store.HashJeton du cookie
	utilisateur_id INTEGER NOT NULL REFERENCES utilisateurs (id),
	cree_le        INTEGER,
	expire_le      INTEGER NOT NULL
, etat TEXT NOT NULL DEFAULT 'inscription'
	CHECK (etat IN ('deuxfa', 'inscription', 'ok')), facteur TEXT);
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
, ip_tunnel_cible TEXT, tunnel_version INTEGER NOT NULL DEFAULT 0, techniciens_version INTEGER NOT NULL DEFAULT 0, techniciens_empreinte TEXT, profils_version INTEGER NOT NULL DEFAULT 0, profils_empreinte TEXT, profil_prevu TEXT, profil_actif TEXT, profil_etat TEXT, profil_etat_le INTEGER, reglages_appliques INTEGER NOT NULL DEFAULT 0, reglages_erreur TEXT, cles_version INTEGER NOT NULL DEFAULT 0, cles_empreinte TEXT, wifi_ssid TEXT, wifi_source TEXT, wifi_gestion INTEGER CHECK (wifi_gestion IN (0, 1)), wifi_desactive INTEGER NOT NULL DEFAULT 0, scripts_version INTEGER NOT NULL DEFAULT 0, scripts_empreinte TEXT, confiance TEXT, version_cible TEXT, scripts_refuses TEXT, arch TEXT);
CREATE TABLE boitier_sites (
	boitier_id INTEGER NOT NULL REFERENCES boitiers (id),
	site_id    INTEGER REFERENCES sites (id),         -- NULL = sans site
	du         INTEGER NOT NULL,
	au         INTEGER
);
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
, famille TEXT, plateforme TEXT, rommon TEXT, mode TEXT, premiere_vue INTEGER, candidat INTEGER NOT NULL DEFAULT 0);
CREATE TABLE dossiers (
	id        INTEGER PRIMARY KEY,
	parent_id INTEGER REFERENCES dossiers (id),  -- NULL = racine
	nom       TEXT NOT NULL,
	cree_le   INTEGER
, site_id INTEGER REFERENCES sites (id));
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
, source_element_id INTEGER);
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
	importe_le INTEGER, dossier TEXT NOT NULL DEFAULT '', origine TEXT NOT NULL DEFAULT 'import' CHECK (origine IN ('import', 'source')), source_element_id INTEGER, retire_le INTEGER,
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
, interrompue INTEGER NOT NULL DEFAULT 0, origine TEXT NOT NULL DEFAULT 'hub' CHECK (origine IN ('hub', 'boitier')), technicien TEXT);
CREATE TABLE journal (
	id         INTEGER PRIMARY KEY,
	quand      INTEGER NOT NULL,
	acteur_id  INTEGER REFERENCES utilisateurs (id),   -- NULL = système ou boîtier
	acteur     TEXT NOT NULL,
	boitier_id INTEGER REFERENCES boitiers (id),
	action     TEXT NOT NULL,
	detail     TEXT DEFAULT ''
);
CREATE TABLE totp (
	id             INTEGER PRIMARY KEY,
	utilisateur_id INTEGER NOT NULL,
	nom            TEXT NOT NULL,
	secret         BLOB NOT NULL,              -- scellé
	dernier_pas    INTEGER NOT NULL DEFAULT 0, -- dernier pas de 30 s accepté
	cree_le        INTEGER,
	confirme_le    INTEGER,                    -- NULL = inscription non terminée
	retire_le      INTEGER
);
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
CREATE TABLE codes_secours (
	id             INTEGER PRIMARY KEY,
	utilisateur_id INTEGER NOT NULL,
	code_hash      TEXT NOT NULL,   -- store.HashJeton
	cree_le        INTEGER,
	utilise_le     INTEGER,
	remplace_le    INTEGER
);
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
CREATE TABLE elevations (
	jeton_hash   TEXT PRIMARY KEY,
	session_hash TEXT NOT NULL,
	cree_le      INTEGER,
	expire_le    INTEGER NOT NULL
);
CREATE TABLE invitations (
	jeton_hash     TEXT PRIMARY KEY,
	utilisateur_id INTEGER NOT NULL,
	cree_par       INTEGER,
	cree_le        INTEGER,
	expire_le      INTEGER NOT NULL,
	utilise_le     INTEGER,
	annulee_le     INTEGER
);
CREATE TABLE webhooks (
	id           INTEGER PRIMARY KEY,
	nom          TEXT NOT NULL,
	type         TEXT NOT NULL CHECK (type IN ('discord', 'slack', 'json')),
	url          BLOB NOT NULL,                -- scellée
	secret       BLOB,                         -- scellé, json seulement
	evenements   TEXT NOT NULL DEFAULT '',     -- types séparés par des virgules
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
	charge          BLOB NOT NULL,             -- scellée
	cree_le         INTEGER,
	essais          INTEGER NOT NULL DEFAULT 0,
	prochain_le     INTEGER NOT NULL,
	envoye_le       INTEGER,
	abandonne_le    INTEGER,
	derniere_erreur TEXT
);
CREATE TABLE boitier_ips (
	boitier_id INTEGER NOT NULL,
	ip         TEXT NOT NULL,
	reseau     TEXT,
	du         INTEGER NOT NULL,
	au         INTEGER
);
CREATE TABLE transferts (
	id            INTEGER PRIMARY KEY,
	boitier_id    INTEGER NOT NULL,
	fichier_id    INTEGER NOT NULL,
	demande_par   INTEGER,
	demande_le    INTEGER NOT NULL,
	jusqua        INTEGER NOT NULL,   -- fin de la fenêtre de service
	telecharge_le INTEGER,
	pret_le       INTEGER,
	erreur        TEXT,
	annule_le     INTEGER
);
CREATE TABLE sources (
	id            INTEGER PRIMARY KEY,
	nom           TEXT NOT NULL,
	type          TEXT NOT NULL CHECK (type IN ('github', 'archive')),
	depot         TEXT,                          -- propriétaire/dépôt
	ref           TEXT NOT NULL DEFAULT 'main',
	url           TEXT,                          -- archive tar.gz
	entete_nom    TEXT,
	secret        BLOB,                          -- scellé : jeton ou valeur d'en-tête
	officielle    INTEGER NOT NULL DEFAULT 0,
	active        INTEGER NOT NULL DEFAULT 1,
	intervalle    INTEGER NOT NULL DEFAULT 21600, -- secondes entre deux synchronisations
	revision      TEXT,
	synchro_le    INTEGER,
	erreur        TEXT,
	cree_par      INTEGER,
	cree_le       INTEGER,
	desactivee_le INTEGER
);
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
	donnees    TEXT,            -- fichier chiffré, relatif à RELAIS_DATA_DIR
	revision   TEXT NOT NULL,
	vu_le      INTEGER,
	disparu_le INTEGER
);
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
CREATE TABLE outils_executions (
	id         TEXT PRIMARY KEY,
	boitier_id INTEGER NOT NULL REFERENCES boitiers (id),
	type       TEXT NOT NULL CHECK (type IN ('capture', 'scan', 'ping', 'traceroute', 'dns')),
	params     TEXT,
	lance_par  INTEGER,                -- utilisateur
	lance_le   INTEGER NOT NULL,
	fini_le    INTEGER,                -- NULL = en cours
	resultat   BLOB,
	erreur     TEXT
);
CREATE TABLE captures (
	id         INTEGER PRIMARY KEY,
	outil_id   TEXT,
	boitier_id INTEGER NOT NULL REFERENCES boitiers (id),
	nom        TEXT,
	taille     INTEGER,
	sha256     TEXT,
	chemin     TEXT,
	recue_le   INTEGER
);
CREATE TABLE rebonds_ssh (
	id             INTEGER PRIMARY KEY,
	utilisateur_id INTEGER NOT NULL,
	boitier_id     INTEGER NOT NULL REFERENCES boitiers (id),
	empreinte      TEXT,              -- clé SSH utilisée, SHA256:…
	adresse        TEXT,              -- adresse de la connexion
	debut          INTEGER NOT NULL,
	fin            INTEGER,           -- NULL = ouvert
	octets_entree  INTEGER DEFAULT 0,
	octets_sortie  INTEGER DEFAULT 0,
	raison_fin     TEXT
);
CREATE TABLE cles_publication (
	id                 TEXT PRIMARY KEY,
	publique           TEXT NOT NULL,
	privee             BLOB,
	kdf                TEXT,
	cree_par           INTEGER,             -- utilisateur
	cree_le            INTEGER,
	retiree_le         INTEGER,
	rotation_signature TEXT,
	rotation_par       TEXT
);
CREATE TABLE signatures (
	id            INTEGER PRIMARY KEY,
	type          TEXT NOT NULL CHECK (type IN ('script', 'agent')),
	objet_id      INTEGER NOT NULL,
	cle_id        TEXT NOT NULL,
	charge_sha256 TEXT NOT NULL,
	signature     TEXT NOT NULL,
	hors_ligne    INTEGER NOT NULL,         -- 1 : signature collée (relais-sign)
	signe_par     INTEGER,
	signe_le      INTEGER
, sha256 TEXT, taille INTEGER);
CREATE TABLE publications (
	id         INTEGER PRIMARY KEY,
	script_id  INTEGER NOT NULL REFERENCES scripts (id),
	cible      TEXT NOT NULL,
	publie_par INTEGER,
	publie_le  INTEGER,
	retire_le  INTEGER
);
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
CREATE TABLE executions (
	id              TEXT PRIMARY KEY,
	boitier_id      INTEGER NOT NULL REFERENCES boitiers (id),
	site_id         INTEGER,
	script_id       INTEGER,                -- NULL : script local
	slug            TEXT,
	version         TEXT,
	local           INTEGER NOT NULL DEFAULT 0,
	lance_par       INTEGER,                -- utilisateur
	technicien      TEXT,                   -- identifiant saisi sur le boîtier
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
, declencheur TEXT CHECK (declencheur IN ('client', 'systeme')));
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
	recu_le          INTEGER, type TEXT CHECK (type IN ('running', 'startup', 'autre')),
	UNIQUE (boitier_id, execution_id, nom)
);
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
CREATE TABLE deploiements (
	id         INTEGER PRIMARY KEY,
	version    TEXT NOT NULL,
	politique  TEXT NOT NULL CHECK (politique IN ('auto', 'manuel')),
	lance_par  INTEGER,
	lance_le   INTEGER,
	fini_le    INTEGER,
	arrete_le  INTEGER
, repris_le INTEGER);
CREATE TABLE deploiement_boitiers (
	deploiement_id INTEGER NOT NULL REFERENCES deploiements (id),
	boitier_id     INTEGER NOT NULL REFERENCES boitiers (id),
	etat           TEXT NOT NULL,
	maj_le         INTEGER,
	raison         TEXT, maj_id INTEGER REFERENCES majs_agent (id), lot INTEGER, envoye_le INTEGER,
	PRIMARY KEY (deploiement_id, boitier_id)
);
CREATE TABLE jetons_config_ssh (
	id             INTEGER PRIMARY KEY,
	utilisateur_id INTEGER NOT NULL REFERENCES utilisateurs (id),
	hash           TEXT NOT NULL UNIQUE,
	cree_le        INTEGER NOT NULL,
	utilise_le     INTEGER,
	revoque_le     INTEGER
);
CREATE TABLE equipement_connexions (
	equipement_id INTEGER NOT NULL REFERENCES equipements (id),
	type          TEXT NOT NULL CHECK (type IN ('console', 'ssh', 'telnet')),
	boitier_id    INTEGER REFERENCES boitiers (id),
	port_id       TEXT,
	adresse       TEXT,
	source        TEXT,
	declaree      INTEGER NOT NULL DEFAULT 0,
	vu_le         INTEGER
);
CREATE TABLE candidats (
	id            INTEGER PRIMARY KEY,
	site_id       INTEGER REFERENCES sites (id),
	boitier_id    INTEGER REFERENCES boitiers (id),
	adresse       TEXT NOT NULL,
	mac           TEXT,
	fabricant     TEXT,
	banniere      TEXT,
	nom           TEXT,
	source        TEXT NOT NULL CHECK (source IN ('scan', 'cdp', 'lldp', 'manuel')),
	vu_le         INTEGER,
	equipement_id INTEGER REFERENCES equipements (id),
	ajoute_par    INTEGER,                  -- utilisateur (manuel)
	retire_le     INTEGER
, ports TEXT);
CREATE TABLE equipement_interfaces (
	equipement_id INTEGER NOT NULL REFERENCES equipements (id),
	nom           TEXT NOT NULL,
	etat          TEXT,
	mode          TEXT,
	vlan          TEXT,
	poe           TEXT,
	description   TEXT,
	lu_le         INTEGER NOT NULL
);
CREATE TABLE equipement_vlans (
	equipement_id INTEGER NOT NULL REFERENCES equipements (id),
	id            INTEGER NOT NULL,
	nom           TEXT,
	lu_le         INTEGER NOT NULL
);
CREATE TABLE equipement_voisins (
	equipement_id INTEGER NOT NULL REFERENCES equipements (id),
	nom           TEXT,
	modele        TEXT,
	adresse       TEXT,
	port_local    TEXT,
	port_distant  TEXT,
	protocole     TEXT,
	lu_le         INTEGER NOT NULL
);
CREATE TABLE stockages (
	equipement_id INTEGER NOT NULL REFERENCES equipements (id),
	fs            TEXT NOT NULL,
	total         INTEGER,
	libre         INTEGER,
	lu_le         INTEGER NOT NULL
, execution_id TEXT);
CREATE TABLE equipement_fichiers (
	equipement_id INTEGER NOT NULL REFERENCES equipements (id),
	fs            TEXT NOT NULL,
	nom           TEXT NOT NULL,
	taille        INTEGER,
	etat          TEXT NOT NULL CHECK (etat IN ('en_service', 'inactif', 'autre')),
	lu_le         INTEGER NOT NULL
, execution_id TEXT);
CREATE TABLE configs (
	id            INTEGER PRIMARY KEY,
	equipement_id INTEGER REFERENCES equipements (id),
	serie         TEXT,
	site_id       INTEGER REFERENCES sites (id),
	boitier_id    INTEGER REFERENCES boitiers (id),
	type          TEXT NOT NULL CHECK (type IN ('running', 'startup', 'autre')),
	nom           TEXT,
	chemin        TEXT NOT NULL,
	sha256        TEXT NOT NULL,
	taille        INTEGER,
	execution_id  TEXT,
	origine       TEXT NOT NULL CHECK (origine IN ('script', 'tftp')),
	recue_le      INTEGER NOT NULL,
	revue_le      INTEGER,
	a_classer     INTEGER NOT NULL DEFAULT 0
, nom_hote TEXT);
CREATE TABLE operations (
	id             INTEGER PRIMARY KEY,
	boitier_id     INTEGER NOT NULL REFERENCES boitiers (id),
	site_id        INTEGER REFERENCES sites (id),
	equipement_id  INTEGER REFERENCES equipements (id),
	connexion      TEXT,
	script_id      INTEGER NOT NULL REFERENCES scripts (id),
	params         TEXT,
	identifiant_id INTEGER REFERENCES identifiants (id),
	liberer_flash  INTEGER NOT NULL DEFAULT 0,
	fichier_id     INTEGER REFERENCES fichiers (id),
	titre          TEXT,
	preparee_par   INTEGER,                 -- utilisateur
	preparee_le    INTEGER,
	jusqua         INTEGER NOT NULL,
	envoyee_le     INTEGER,
	lancee_le      INTEGER,
	execution_id   TEXT,
	terminee_le    INTEGER,
	resultat       TEXT,
	annulee_le     INTEGER
, transfert_id INTEGER REFERENCES transferts (id), annulee_par INTEGER);
CREATE TABLE equipement_executions (
	execution_id  TEXT PRIMARY KEY,
	equipement_id INTEGER NOT NULL REFERENCES equipements (id),
	boitier_id    INTEGER REFERENCES boitiers (id),
	site_id       INTEGER REFERENCES sites (id),
	lu_le         INTEGER NOT NULL,
	lignes        INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX sessions_web_utilisateur ON sessions_web (utilisateur_id);
CREATE UNIQUE INDEX cles_ssh_active ON cles_ssh (utilisateur_id, empreinte) WHERE retiree_le IS NULL;
CREATE INDEX boitier_sites_boitier ON boitier_sites (boitier_id, du);
CREATE UNIQUE INDEX fichiers_nom ON fichiers (dossier_id, nom);
CREATE INDEX sessions_terminal_boitier ON sessions_terminal (boitier_id, debut);
CREATE INDEX journal_boitier ON journal (boitier_id, id);
CREATE INDEX journal_acteur ON journal (acteur_id, id);
CREATE UNIQUE INDEX utilisateurs_identifiant ON utilisateurs (lower(identifiant)) WHERE identifiant IS NOT NULL;
CREATE INDEX totp_utilisateur ON totp (utilisateur_id);
CREATE INDEX passkeys_utilisateur ON passkeys (utilisateur_id);
CREATE INDEX codes_secours_utilisateur ON codes_secours (utilisateur_id);
CREATE INDEX invitations_utilisateur ON invitations (utilisateur_id);
CREATE INDEX envois_a_faire ON envois (prochain_le) WHERE envoye_le IS NULL AND abandonne_le IS NULL;
CREATE INDEX boitier_ips_boitier ON boitier_ips (boitier_id);
CREATE INDEX transferts_boitier_fichier ON transferts (boitier_id, fichier_id);
CREATE INDEX source_elements_presents ON source_elements (source_id, chemin) WHERE disparu_le IS NULL;
CREATE UNIQUE INDEX profils_reseau_site ON profils_reseau (site_id, nom)
	WHERE site_id IS NOT NULL AND remplace_le IS NULL AND retire_le IS NULL;
CREATE UNIQUE INDEX profils_reseau_boitier ON profils_reseau (boitier_id, nom)
	WHERE boitier_id IS NOT NULL AND remplace_le IS NULL AND retire_le IS NULL;
CREATE INDEX connexions_ssh_boitier ON connexions_ssh (boitier_id, quand);
CREATE INDEX outils_executions_boitier ON outils_executions (boitier_id, lance_le);
CREATE INDEX captures_boitier ON captures (boitier_id, recue_le);
CREATE INDEX captures_outil ON captures (outil_id);
CREATE INDEX rebonds_ssh_boitier ON rebonds_ssh (boitier_id, debut);
CREATE INDEX rebonds_ssh_utilisateur ON rebonds_ssh (utilisateur_id, debut);
CREATE UNIQUE INDEX captures_outil_boitier ON captures (outil_id, boitier_id);
CREATE INDEX signatures_objet ON signatures (type, objet_id);
CREATE INDEX publications_script ON publications (script_id);
CREATE INDEX executions_boitier ON executions (boitier_id, debut);
CREATE UNIQUE INDEX dossiers_nom_bibliotheque ON dossiers (IFNULL(parent_id, 0), nom) WHERE site_id IS NULL;
CREATE UNIQUE INDEX dossiers_nom_site ON dossiers (site_id, IFNULL(parent_id, 0), nom) WHERE site_id IS NOT NULL;
CREATE INDEX dossiers_site ON dossiers (site_id);
CREATE UNIQUE INDEX jetons_config_ssh_actif ON jetons_config_ssh (utilisateur_id) WHERE revoque_le IS NULL;
CREATE INDEX equipements_site ON equipements (site_id);
CREATE INDEX equipements_boitier ON equipements (boitier_id);
CREATE UNIQUE INDEX equipement_connexions_cle ON equipement_connexions (equipement_id, type, IFNULL(port_id, ''), IFNULL(adresse, ''));
CREATE INDEX equipement_connexions_boitier ON equipement_connexions (boitier_id);
CREATE INDEX candidats_site ON candidats (site_id, adresse);
CREATE INDEX equipement_interfaces_lu ON equipement_interfaces (equipement_id, lu_le);
CREATE INDEX equipement_vlans_lu ON equipement_vlans (equipement_id, lu_le);
CREATE INDEX equipement_voisins_lu ON equipement_voisins (equipement_id, lu_le);
CREATE INDEX stockages_lu ON stockages (equipement_id, lu_le);
CREATE INDEX equipement_fichiers_lu ON equipement_fichiers (equipement_id, lu_le);
CREATE INDEX configs_equipement ON configs (equipement_id, recue_le);
CREATE INDEX configs_a_classer ON configs (a_classer) WHERE a_classer = 1;
CREATE INDEX operations_boitier ON operations (boitier_id, jusqua);
CREATE INDEX equipement_executions_equipement ON equipement_executions (equipement_id, lu_le);
CREATE INDEX equipement_connexions_adresse ON equipement_connexions (adresse) WHERE adresse IS NOT NULL;
CREATE INDEX configs_equipement_type ON configs (equipement_id, type, recue_le);
CREATE INDEX stockages_execution ON stockages (equipement_id, execution_id);
CREATE INDEX equipement_fichiers_execution ON equipement_fichiers (equipement_id, execution_id);
CREATE INDEX operations_execution ON operations (execution_id) WHERE execution_id IS NOT NULL;
CREATE VIEW utilisateur_sites AS
	SELECT utilisateur_id, site_id FROM utilisateur_sites_droits WHERE retire_le IS NULL;
CREATE TRIGGER journal_sans_update BEFORE UPDATE ON journal
BEGIN
	SELECT RAISE(ABORT, 'journal non modifiable');
END;
CREATE TRIGGER journal_sans_delete BEFORE DELETE ON journal
BEGIN
	SELECT RAISE(ABORT, 'journal non modifiable');
END;
CREATE TRIGGER utilisateur_sites_accorder INSTEAD OF INSERT ON utilisateur_sites
BEGIN
	INSERT INTO utilisateur_sites_droits (utilisateur_id, site_id, accorde_le)
		VALUES (NEW.utilisateur_id, NEW.site_id, unixepoch())
		ON CONFLICT (utilisateur_id, site_id) DO UPDATE SET retire_le = NULL, accorde_le = excluded.accorde_le
		WHERE retire_le IS NOT NULL;
END;
INSERT INTO schema_migrations (version, appliquee_le) VALUES ('001_schema.sql', 1796083200);
INSERT INTO schema_migrations (version, appliquee_le) VALUES ('040_droits_sites.sql', 1796083200);
INSERT INTO schema_migrations (version, appliquee_le) VALUES ('070_sessions_interrompues.sql', 1796083200);
INSERT INTO schema_migrations (version, appliquee_le) VALUES ('100_jalon2.sql', 1796083200);
INSERT INTO schema_migrations (version, appliquee_le) VALUES ('101_langue.sql', 1796083200);
INSERT INTO schema_migrations (version, appliquee_le) VALUES ('200_jalon3.sql', 1796083200);
INSERT INTO schema_migrations (version, appliquee_le) VALUES ('300_wifi_gestion.sql', 1796083200);
INSERT INTO schema_migrations (version, appliquee_le) VALUES ('400_jalon4.sql', 1796083200);
INSERT INTO schema_migrations (version, appliquee_le) VALUES ('420_captures_uniques.sql', 1796083200);
INSERT INTO schema_migrations (version, appliquee_le) VALUES ('500_jalon5.sql', 1796083200);
INSERT INTO schema_migrations (version, appliquee_le) VALUES ('515_publication.sql', 1796083200);
INSERT INTO schema_migrations (version, appliquee_le) VALUES ('525_majagent.sql', 1796083200);
INSERT INTO schema_migrations (version, appliquee_le) VALUES ('540_jetons_config_ssh.sql', 1796083200);
INSERT INTO schema_migrations (version, appliquee_le) VALUES ('600_jalon6.sql', 1796083200);
INSERT INTO schema_migrations (version, appliquee_le) VALUES ('610_equipements.sql', 1796083200);
INSERT INTO schema_migrations (version, appliquee_le) VALUES ('620_configs.sql', 1796083200);
INSERT INTO schema_migrations (version, appliquee_le) VALUES ('625_stockage_lectures.sql', 1796083200);
INSERT INTO schema_migrations (version, appliquee_le) VALUES ('630_operations.sql', 1796083200);
INSERT INTO schema_migrations (version, appliquee_le) VALUES ('635_depots_type.sql', 1796083200);

-- Données
--
-- Neutres : noms inventés, adresses RFC 5737, domaine example.com.
-- Mot de passe de chaque compte : relais-test (scripts/base-061.sh hacher).
-- Valeurs scellées avec testdata/donnees-0.6.1/cle-test.txt (sceller) ;
-- leur clair est en commentaire. Configurations : donnees-0.6.1/configs/
-- <id>.rlv (chiffrer), sha256 et taille du clair dans la ligne.

-- Témoin de la clé de test (clair : relais-temoin).
INSERT INTO meta (cle, valeur) VALUES ('temoin', X'524C563167074C9126A3F37B22A45581A1CDA0D7F15691CF35572F1B5481FD7A32096FC5CBFCD06CF4C2FF94C49F7E850E57B76A77228708559CEDBC9E5271D4C305B21D49C20D4012ED00A81D89ECA2DC6A14BC29C5010A425D17BDEAF13CAA5A5AB09E49E144D23DF240DB');

-- 3 sites.
INSERT INTO sites (id, nom, adresse, contact, notes, cree_le) VALUES
	(1, 'Site Nord', '1 rue Exemple', 'Accueil Nord', '', 1794000000),
	(2, 'Site Sud', '2 rue Exemple', 'Accueil Sud', '', 1794000100),
	(3, 'Site Est', '3 rue Exemple', '', '', 1794000200);

-- 4 comptes : admin, technicien tous sites, technicien limité aux sites 1
-- et 2 (un ancien droit sur le site 3, retiré), technicien désactivé.
INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, actif, cree_le, derniere_connexion, desactive_le, identifiant, langue) VALUES
	(1, 'admin@example.com', 'Admin Test', 'admin', 1, '$argon2id$v=19$m=65536,t=2,p=1$3SJhYe8ty/o1SWij5bXqcA$Zc1H6xL+s6LWUVfiNRbT6SkyO5kvrdlcUsqudhKw6xA', 1, 1794000000, 1795900000, NULL, NULL, 'fr'),
	(2, 'tech.tous@example.com', 'Technicien Tous', 'technicien', 1, '$argon2id$v=19$m=65536,t=2,p=1$3SJhYe8ty/o1SWij5bXqcA$Zc1H6xL+s6LWUVfiNRbT6SkyO5kvrdlcUsqudhKw6xA', 1, 1794000300, 1795800000, NULL, 'tech-tous', 'fr'),
	(3, 'tech.limite@example.com', 'Technicien Limité', 'technicien', 0, '$argon2id$v=19$m=65536,t=2,p=1$3SJhYe8ty/o1SWij5bXqcA$Zc1H6xL+s6LWUVfiNRbT6SkyO5kvrdlcUsqudhKw6xA', 1, 1794000400, 1795700000, NULL, 'tech-limite', 'en'),
	(4, 'tech.inactif@example.com', 'Technicien Inactif', 'technicien', 1, '$argon2id$v=19$m=65536,t=2,p=1$3SJhYe8ty/o1SWij5bXqcA$Zc1H6xL+s6LWUVfiNRbT6SkyO5kvrdlcUsqudhKw6xA', 0, 1794000500, 1794500000, 1794600000, NULL, 'es');
INSERT INTO utilisateur_sites_droits (utilisateur_id, site_id, accorde_le, retire_le) VALUES
	(3, 1, 1794000400, NULL),
	(3, 2, 1794000400, NULL),
	(3, 3, 1794000400, 1794100000);

-- 4 boîtiers : Nord et Sud, un sans site, un révoqué (site Est).
INSERT INTO boitiers (id, nom, site_id, ip_tunnel, jeton_hash, cle_wg, version_agent, nom_hote, vu_le, cree_le, revoque_le, arch) VALUES
	(1, 'relais-nord', 1, '10.77.0.2', 'jeton-nord', 'cle-wg-nord', '0.6.1', 'relais-nord', 1795990000, 1794001000, NULL, 'arm64'),
	(2, 'relais-sud', 2, '10.77.0.3', 'jeton-sud', 'cle-wg-sud', '0.6.1', 'relais-sud', 1795990000, 1794001100, NULL, 'arm64'),
	(3, 'relais-libre', NULL, '10.77.0.4', 'jeton-libre', 'cle-wg-libre', '0.6.1', 'relais-libre', 1795990000, 1794001200, NULL, 'amd64'),
	(4, 'relais-ancien', 3, NULL, NULL, NULL, '0.5.2', 'relais-ancien', 1794200000, 1794001300, 1794300000, 'arm64');
INSERT INTO boitier_sites (boitier_id, site_id, du, au) VALUES
	(1, 1, 1794001000, NULL),
	(2, 2, 1794001100, NULL),
	(3, 1, 1794001200, 1794400000),
	(3, NULL, 1794400000, NULL),
	(4, 3, 1794001300, NULL);

-- Ports nommés par l'adaptateur USB (agent/ports.go, decrireByID) ;
-- console1 de relais-nord porte sw-nord-01.
INSERT INTO ports_console (boitier_id, port_id, nom, adaptateur, repond, vitesse, serie, maj_le) VALUES
	(1, 'console1', 'FTDI FT232R USB UART', 1, 1, 9600, 'FOC0000A001', 1795990000),
	(1, 'console2', 'Silicon Labs CP2102 USB to UART Bridge Controller', 1, 0, 0, '', 1795990000),
	(2, 'console1', 'FTDI FT232R USB UART', 1, 1, 9600, '', 1795990000),
	(3, 'console1', 'Prolific PL2303 Serial Port', 1, 0, 0, '', 1795990000),
	(4, 'console1', 'FTDI FT232R USB UART', 0, 0, 0, '', 1794200000);

-- 5 équipements : sw-nord-01 sur console1 de relais-nord, sw-nord-02 joint
-- en SSH par relais-nord, rt-sud-01 déclaré au site Sud (sans boîtier),
-- sw-sud-02 candidat, sw-libre-01 derrière le boîtier sans site.
INSERT INTO equipements (id, serie, nom, modele, version, adresse_gestion, source, connexions_json, boitier_id, port_id, site_id, vu_le,
		famille, plateforme, rommon, mode, premiere_vue, candidat) VALUES
	(1, 'FOC0000A001', 'sw-nord-01', 'WS-C2960X-24PS-L', '15.2(7)E9', '192.0.2.11', 'console', '[]', 1, 'console1', 1, 1795900000,
		'cisco-ios', 'C2960X', '15.2(7r)E1', 'bundle', 1794002000, 0),
	(2, 'FOC0000A002', 'sw-nord-02', 'WS-C2960X-48FPS-L', '15.2(7)E9', '192.0.2.12', 'cdp', '[]', 1, NULL, 1, 1795900000,
		'cisco-ios', 'C2960X', '15.2(7r)E1', 'bundle', 1794002100, 0),
	(3, 'FOC0000B001', 'rt-sud-01', 'ISR4331/K9', '17.9.4', '198.51.100.21', 'scan', '[]', NULL, NULL, 2, 1795900000,
		'cisco-iosxe', 'ISR4300', '16.12(2r)', 'install', 1794002200, 0),
	(4, 'FOC0000B002', 'sw-sud-02', 'C9200L-24P-4G', '17.9.4', '198.51.100.22', 'lldp', '[]', 2, NULL, 2, 1795900000,
		'cisco-iosxe', 'C9200L', '', 'install', 1794002300, 1),
	(5, 'FOC0000C001', 'sw-libre-01', 'WS-C2960C-8TC-L', '15.2(7)E9', '203.0.113.31', 'scan', '[]', 3, NULL, NULL, 1795900000,
		'cisco-ios', 'C2960C', '', 'bundle', 1794002400, 0);

-- Connexions : déclarées au boîtier (boitier_id posé) ou au site
-- (boitier_id NULL, équipement du site), et découvertes non déclarées.
INSERT INTO equipement_connexions (equipement_id, type, boitier_id, port_id, adresse, source, declaree, vu_le) VALUES
	(1, 'console', 1, 'console1', NULL, 'console', 1, 1795900000),
	(1, 'ssh', 1, NULL, '192.0.2.11', 'manuel', 1, 1795900000),
	(2, 'ssh', 1, NULL, '192.0.2.12', 'manuel', 1, 1795900000),
	(2, 'telnet', 1, NULL, '192.0.2.12', 'scan', 0, 1795900000),
	(3, 'ssh', NULL, NULL, '198.51.100.21', 'manuel', 1, 1795900000),
	(4, 'ssh', 2, NULL, '198.51.100.22', 'scan', 0, 1795900000),
	(5, 'ssh', 3, NULL, '203.0.113.31', 'manuel', 1, 1795900000);

-- Candidats : deux manuels (au boîtier, au site), un manuel retiré, un
-- découvert relié à sw-sud-02.
INSERT INTO candidats (id, site_id, boitier_id, adresse, mac, fabricant, banniere, nom, source, vu_le, equipement_id, ajoute_par, retire_le, ports) VALUES
	(1, 1, 1, '192.0.2.50', NULL, NULL, NULL, 'pare-feu-nord', 'manuel', 1795000000, NULL, 1, NULL, NULL),
	(2, 2, NULL, '198.51.100.50', NULL, NULL, NULL, 'routeur-sud', 'manuel', 1795000100, NULL, 1, NULL, NULL),
	(3, 1, 1, '192.0.2.51', NULL, NULL, NULL, 'ancien', 'manuel', 1795000200, NULL, 1, 1795100000, NULL),
	(4, 2, 2, '198.51.100.22', 'aa:bb:cc:00:00:22', 'Cisco', 'SSH-2.0-Cisco-1.25', 'sw-sud-02', 'lldp', 1795900000, 4, NULL, NULL, '22');

-- Bibliothèque : une image IOS, le dossier Résultats ; arbre du site Nord.
INSERT INTO dossiers (id, parent_id, nom, cree_le, site_id) VALUES
	(1, NULL, 'Images IOS', 1794003000, NULL),
	(2, NULL, 'Résultats', 1794003100, NULL),
	(3, NULL, '', 1794003200, 1),
	(4, 3, 'Plans', 1794003300, 1);
INSERT INTO fichiers (id, dossier_id, nom, taille, sha512, md5, type, compatibilite, notes, chemin, ajoute_par, ajoute_le) VALUES
	(1, 1, 'c2960x-universalk9-mz.152-7.E9.bin', 26476544, 'aa', 'bb', 'ios', 'C2960X', '', 'bibliotheque/1.rlv', 1, 1794003400),
	(2, 4, 'plan-baie.pdf', 120000, 'cc', 'dd', '', '', '', 'bibliotheque/2.rlv', 1, 1794003500);

-- Scripts : sauvegarde (rôle sauvegarde-config), mise à jour IOS,
-- inventaire ; publiés vers tous les boîtiers.
INSERT INTO scripts (id, slug, nom, version, public, besoin, manifeste, chemin, etat, importe_par, importe_le, dossier, origine) VALUES
	(1, 'get-config', 'Sauvegarder la configuration', '1.0.0', 'client', 'console', 'nom: Sauvegarder la configuration
version: "1.0.0"
public: client
besoin: [console]
roles: [sauvegarde-config]
familles: [cisco-ios, cisco-iosxe]
parametres:
  - id: acces
    type: identifiant
executable: run.sh
', 'scripts/1.rlv', 'publie', 1, 1794004000, '', 'import'),
	(2, 'ios-upgrade', 'Mise à jour IOS', '1.0.0', 'client', 'console', 'nom: Mise à jour IOS
version: "1.0.0"
public: client
besoin: [console]
parametres:
  - id: image
    type: fichier
    requis: true
  - id: liberer_flash
    type: case
  - id: acces
    type: identifiant
executable: run.sh
', 'scripts/2.rlv', 'publie', 1, 1794004100, '', 'import'),
	(3, 'inventaire', 'Inventaire', '1.0.0', 'client', 'console', 'nom: Inventaire
version: "1.0.0"
public: client
besoin: [console]
roles: [inventaire]
familles: [cisco-ios, cisco-iosxe]
parametres:
  - id: acces
    type: identifiant
executable: run.sh
', 'scripts/3.rlv', 'publie', 1, 1794004200, '', 'import');
INSERT INTO publications (script_id, cible, publie_par, publie_le, retire_le) VALUES
	(1, 'tous', 1, 1794004300, NULL),
	(2, 'tous', 1, 1794004300, NULL),
	(3, 'tous', 1, 1794004300, NULL);

-- Identifiants de chaque portée. Deux globaux : « Accès commun », employé
-- par des exécutions des sites Nord et Sud et par une opération en attente
-- au site Sud ; « Ancien accès », jamais employé.
INSERT INTO identifiants (id, nom, utilisateur, mdp, enable, portee, site_id, boitier_id, port_id, cree_par, cree_le, modifie_le, retire_le) VALUES
	-- admin-test / MotDePasse-Global-1 / Enable-Global-1
	(1, 'Accès commun', X'524C563167074C9126A3F37B9ADA6DE6543322E57CFDF87F20573113508907791E56CA1A449CAC9569276F5722872D27AC0474F582B23706A5B37CC52B58C562B0F888E89852325CD3E8A259AF9D254A4C482CE6672ABB059AD2181EAC257ED6C5D7CC6C22439FBD3E', X'524C563167074C9126A3F37B96A0B64E400FB1C5D8810DDB6A1C37A36FEFD1C9661F01BB5F72B4D5F2769907CE57626F1A94FBC478F10966CA55A08C5ECB309F1E2394AE78E339073232C77F835128E7BAE030A45785AAF11A304DA95138CDB426333E54BA7A7F111039CF35FD491441152A', X'524C563167074C9126A3F37B1D96FCA1DC2E00B6379D99EE19B9E86F923E734C51DF797CBDF48ED79CF1F361A9590765B8C102FA9C38B695CE5F54DBAD4A087CE8C0BBA679AD1123CC1756A300A38F11DE165EE68F6E9C3376BC60469178D1908B05E40F10EC60F49F8546CB62FB', 'global', NULL, NULL, NULL, 1, 1794005000, 1794005000, NULL),
	-- ancien-test / MotDePasse-Global-2
	(2, 'Ancien accès', X'524C563167074C9126A3F37BADAEAF0E1257A4F3E0019BBBB500D16AAA8862827BFEFC97F15C67317DC7A32CCF4FDA07F6642C8D21064682E6A9E2AAFAF355E300DDED307AA49533E87C18EFC0B5A18A6DE13E41A065EA71F8B1A98CE5890281FE850B4E8B2B78493340', X'524C563167074C9126A3F37BF0A98F9CC9B5005CCE34B4FD1E2B45F2C370516B9DA2E941FF18E5C33B5107E390019C67B49F98CAE2298B88522B653A4F55AC12C605D4F834B68B267FF0AD0898F153BE77B71EF970B964B9E178532529C86787BEAA8114BC4D1373D720DCD0792904D3872D', NULL, 'global', NULL, NULL, NULL, 1, 1794005100, 1794005100, NULL),
	-- nord-test / MotDePasse-Site-1
	(3, 'Accès Nord', X'524C563167074C9126A3F37B1C8C23FB1C9BBB456B46AD32BAD4C93890B2B106FD2B5590FB9EE2B95978416B54949AABCCF306782315E8D972FE14211D77E6599EA49CB9A3D55B6018C22173DA91B5D4DD47775C928F900CAC520F2F3E0DAFA8ACDE53E7F87C3584', X'524C563167074C9126A3F37BAB9AD73C9531645D09C901DCC91F5C194527506DD4DC1430C9C0403F75B6A6474D2C854597C0F91D40C2D7F2FE45C67812CCDEC6CE8FD6FF7DB0E2FFF30C37A49CAD731A7CEDEB824057723172B5F6EB766F4F20E1FE4FCE2E2BD9AD5CFC73D9A3B86261', NULL, 'site', 1, NULL, NULL, 1, 1794005200, 1794005200, NULL),
	-- sud-test / MotDePasse-Site-2
	(4, 'Accès Sud', X'524C563167074C9126A3F37BEA833FB010E89370A1B1CD7928353472FF1154A3F08C4017DB69A7734667011B3345B99AD813C5D8B4CD746005D55E856DB218F69D3B9660654DE2C6ABBBF4603BD24B6FF38CE8BBEC3D3C766923DFEE3175AA2774B60692B99B41', X'524C563167074C9126A3F37B497725E908A876C7A1033BCB8840597CA21DCEAF4206D3ED6E9C8C1C3734B83A1C2E915ADAF844A55283A72EC18EF28886CFC408EB78855FD2F2A3E5153883FA85E51A6BFE6B198C2EDE97EF1AA78C22607741840D6EA502B8B5A7928C0177DC2DE9294F', NULL, 'site', 2, NULL, NULL, 1, 1794005300, 1794005300, NULL),
	-- boitier-test / MotDePasse-Boitier-1
	(5, 'Accès relais-nord', X'524C563167074C9126A3F37B8EEFF64941C0E8FC27C752BA5F1C2299FEC244A67842A6F638D4B8DCFF292EDC485D6710AC561737C767D571B08C6F9ADC3A9DCDD6B47EC65CFFB26FFB20DFD604EEB7F82B55B2032D91305E9AFDCF79572F4A4942D29B14E48BCD1E9328C5', X'524C563167074C9126A3F37B4BEE998108384DC7ADF5A534135BF0B6DDCE0BA3CD8D161AE9944A9077B58DA9A6E97AF548752C572C12E8A8C11B936587F4DB76B66E0B50BD61A09C30C0DCD8AA696FF7F8DCE002423450C4EEF224BE2272B005E2D78E6C4585BC187BD7FFBE66E0CCF7365350', NULL, 'boitier', NULL, 1, NULL, 1, 1794005400, 1794005400, NULL),
	-- console-test / MotDePasse-Port-1
	(6, 'Accès console1', X'524C563167074C9126A3F37B07330AF03F74AD167571BDFEBD18F9CD8B6F5B5D2D7F351F8DD7B6E7E88629D077F04683E2858A825E1764C8A5C3F2A4A0FDB863FDA7E8BD4983A5229250253E9F216FFF1EFD1F9230D8F83218917ED7E33C901DCD1945A0831A05DEEDF620', X'524C563167074C9126A3F37BB7AB53DD7E7A05CE9EF2D35580745741E5B521F27ECABF028F4253A9CEA7CD10FF7DDB2F855E5CE003B6C1FC7337D8D5960E2C67268459F830C4E3396FDBEB74655900EC8406214BC71BEBA2139D44679B4042DD12FB9AE64C3A3E7964F16C7948F3D74B', NULL, 'port', NULL, 1, 'console1', 1, 1794005500, 1794005500, NULL);

-- Exécutions : sauvegardes (configurations 1 à 4 et 6), une relecture,
-- la mise à jour de l'opération 2.
INSERT INTO executions (id, boitier_id, site_id, script_id, slug, version, local, lance_par, origine, params, identifiant_id, connexion, etat, etapes, debut, fin, code, declencheur) VALUES
	('h-0001', 1, 1, 1, 'get-config', '1.0.0', 0, 1, 'hub', '{}', 1, 'console:console1', 'ok', '[]', 1795000000, 1795000060, 0, 'client'),
	('h-0002', 1, 1, 1, 'get-config', '1.0.0', 0, 2, 'hub', '{}', 1, 'console:console1', 'ok', '[]', 1795500000, 1795500060, 0, 'client'),
	('h-0003', 2, 2, 1, 'get-config', '1.0.0', 0, 3, 'hub', '{}', 1, 'ssh:198.51.100.21', 'ok', '[]', 1795100000, 1795100060, 0, 'client'),
	('h-0004', 1, 1, 1, 'get-config', '1.0.0', 0, 1, 'hub', '{}', 3, 'ssh:192.0.2.12', 'ok', '[]', 1795200000, 1795200060, 0, 'client'),
	('h-0005', 3, NULL, 1, 'get-config', '1.0.0', 0, 1, 'hub', '{}', NULL, 'ssh:203.0.113.31', 'ok', '[]', 1795300000, 1795300060, 0, 'client'),
	('h-0006', 1, 1, 3, 'inventaire', '1.0.0', 0, NULL, 'hub', '{}', 3, 'console:console1', 'ok', '[]', 1795400000, 1795400030, 0, 'systeme'),
	('h-0007', 1, 1, 2, 'ios-upgrade', '1.0.0', 0, NULL, 'hub', '{"image":"1"}', 3, 'console:console1', 'ok', '[]', 1795600200, 1795600900, 0, 'systeme');
INSERT INTO equipement_executions (execution_id, equipement_id, boitier_id, site_id, lu_le, lignes) VALUES
	('h-0006', 1, 1, 1, 1795400030, 12);

-- 6 configurations : deux versions de sw-nord-01, sw-nord-02 (startup), au
-- site Nord ; rt-sud-01 au site Sud ; une « à classer » reçue en TFTP ; une
-- sans site.
INSERT INTO configs (id, equipement_id, serie, site_id, boitier_id, type, nom, chemin, sha256, taille, execution_id, origine, recue_le, revue_le, a_classer, nom_hote) VALUES
	(1, 1, 'FOC0000A001', 1, 1, 'running', 'running-config', 'configs/1.rlv', 'cfc4091c6f8cc3d33c5ad9b4b5e050495eb94d29b1e5d7204f587a87546e57e3', 333, 'h-0001', 'script', 1795000060, 1795000060, 0, 'sw-nord-01'),
	(2, 1, 'FOC0000A001', 1, 1, 'running', 'running-config', 'configs/2.rlv', '2fdae60de35a217d02a1a4fd1801400cccec16f041bf3777c87a9e38ff628d3e', 354, 'h-0002', 'script', 1795500060, 1795500060, 0, 'sw-nord-01'),
	(3, 2, 'FOC0000A002', 1, 1, 'startup', 'startup-config', 'configs/3.rlv', '21eeddaac7834f4b0e919a6844277d5d672db7f8d5bc43a12ec5f4eec6445e99', 333, 'h-0004', 'script', 1795200060, 1795200060, 0, 'sw-nord-02'),
	(4, 3, 'FOC0000B001', 2, 2, 'running', 'running-config', 'configs/4.rlv', '83b4688b93c71064f552db1953b7a306b1253109b39ed9970ce1408cce3e5f7c', 347, 'h-0003', 'script', 1795100060, 1795100060, 0, 'rt-sud-01'),
	(5, NULL, NULL, 1, 1, 'running', 'sw-inconnu-confg', 'configs/5.rlv', '08f59b096a448115a9443cc263f12da96b399c9e1597635c9a2c20770876977b', 332, NULL, 'tftp', 1795250000, 1795250000, 1, 'sw-inconnu'),
	(6, 5, 'FOC0000C001', NULL, 3, 'running', 'running-config', 'configs/6.rlv', 'ebccae426f027258b46530fe5a899f33b8ca69edc7e81201a0e36e91addb31ed', 335, 'h-0005', 'script', 1795300060, 1795300060, 0, 'sw-libre-01');

-- Opérations : une en attente au site Sud (identifiant global), une
-- terminée au site Nord.
INSERT INTO operations (id, boitier_id, site_id, equipement_id, connexion, script_id, params, identifiant_id, liberer_flash, fichier_id, titre, preparee_par, preparee_le, jusqua,
		envoyee_le, lancee_le, execution_id, terminee_le, resultat, annulee_le) VALUES
	(1, 2, 2, 3, 'ssh:198.51.100.21', 2, '{"image":"1"}', 1, 0, 1, 'Mise à jour rt-sud-01', 1, 1795800000, 1893456000,
		NULL, NULL, NULL, NULL, NULL, NULL),
	(2, 1, 1, 1, 'console:console1', 2, '{"image":"1"}', 3, 1, 1, 'Mise à jour sw-nord-01', 1, 1795600000, 1796200000,
		1795600100, 1795600200, 'h-0007', 1795600900, 'ok', NULL);

-- Webhooks en français et en anglais.
INSERT INTO webhooks (id, nom, type, url, secret, evenements, langue, actif, cree_par, cree_le) VALUES
	-- https://hooks.example.com/discord/test-fr
	(1, 'Équipe terrain', 'discord', X'524C563167074C9126A3F37BA7282EAF52C9BCCE20A29387DE9076D1C1FE1140610AE6E43D39FFA2353D8F23E83EEE8EE0F505995C411A780535120263AA37C1E16C4A0995A3A2B97B5C3829AFB4946DF0E7C9D11E7413434AC843267569CF7FC710870B9AEB4FE1ED7B5E0BD450E45394A41B5BC54659EA96F68CC2AC03FF960088DD7FF0DDA949', NULL, 'boitier.hors_ligne,boitier.en_ligne', 'fr', 1, 1, 1794006000),
	-- https://hooks.example.com/json/test-en, secret secret-webhook-en
	(2, 'Supervision', 'json', X'524C563167074C9126A3F37B9CC7288D5F2E8D7EB9D9350E00E9486C1BF0268D8B6A6D500D8631FBEC441BE3AA6B1EC927DE8FE7384F3A6905E81C74BA0BA235BDA9A828E7EA61676D35DC78A0FC7EF2DD5E7D91B2F4ADD2C4E977E562B3F4565C274F21F589DFC5C28A3F2DE8EDE23BA2CC39CAE55BD65F0384C03786D17F5F4785790D52', X'524C563167074C9126A3F37B7F6BEA184E0BE3C63FEDC3043F80527D1E0CD2DD184D3011EEBF6C0D6151F76F4B7FD505144008FFD2C4659AB0E75EB0CDD7EFBC7DF62FA7B2952C7658F88EA4B6D038B8D46D2BBFBCBDC48CC1368AB58672734774CBE2EDB2FCB968DE6AD724E3D3BDB2', 'boitier.hors_ligne', 'en', 1, 1, 1794006100);

-- Réglages : une sauvegarde du hub toutes les 12 h, Résultats retenu.
INSERT INTO reglages (cle, valeur, chiffre) VALUES
	('sauvegarde_intervalle_h', '12', 0),
	('sauvegarde_garder', '7', 0),
	('dossier_resultats', '2', 0);

INSERT INTO journal (quand, acteur_id, acteur, boitier_id, action, detail) VALUES
	(1795000060, NULL, 'relais-nord', 1, 'configs.audit.received', '1 running-config (running) FOC0000A001');
