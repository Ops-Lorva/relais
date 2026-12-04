-- Cinquième jalon : les scripts exécutés. Clés de publication et
-- signatures, publications, coffre d'identifiants, exécutions et fichiers
-- qu'elles déposent, mises à jour de l'agent, dossiers par site.
-- Migration additive : aucune ligne retirée. Plages réservées aux tâches
-- du jalon : 510–514 (T3, identifiants), 515–519 (T6, publication),
-- 520–524 (T7, exécutions), 525–529 (T10, mise à jour de l'agent).

-- Clés de publication. id : 16 hex de SHA-256 de la clé publique
-- (signature.ID) ; publique : Ed25519 en base64 ; privee : clé privée
-- chiffrée par phrase de passe (kdf en décrit les paramètres), NULL pour
-- une clé hors ligne (relais-sign). Une rotation est signée par la clé
-- précédente (rotation_par) : rotation_signature signe la charge
-- relais-cle-v1 de la nouvelle. Une clé retirée garde sa ligne.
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

-- Signatures posées : une par version de script, une par version et
-- architecture de l'agent (objet_id = scripts.id ou majs_agent.id).
-- charge_sha256 : empreinte de la charge canonique signée.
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
);
CREATE INDEX signatures_objet ON signatures (type, objet_id);

-- Publications d'un script signé. cible : "tous" ou JSON
-- {"sites":[…],"boitiers":[…]}. Retrait par retire_le.
CREATE TABLE publications (
	id         INTEGER PRIMARY KEY,
	script_id  INTEGER NOT NULL REFERENCES scripts (id),
	cible      TEXT NOT NULL,
	publie_par INTEGER,
	publie_le  INTEGER,
	retire_le  INTEGER
);
CREATE INDEX publications_script ON publications (script_id);

-- Liste des scripts du boîtier (agentproto.Scripts.Version acquittée par
-- scripts.ok), son empreinte, l'état de confiance (agentproto.ConfianceEtat
-- en JSON) et la version d'agent visée par un déploiement.
ALTER TABLE boitiers ADD COLUMN scripts_version INTEGER NOT NULL DEFAULT 0;
ALTER TABLE boitiers ADD COLUMN scripts_empreinte TEXT;
ALTER TABLE boitiers ADD COLUMN confiance TEXT;
ALTER TABLE boitiers ADD COLUMN version_cible TEXT;

-- Coffre d'identifiants des équipements. Les valeurs sont scellées par
-- chiffrement.Trousseau et jamais réaffichées. Portée : global, site
-- (site_id), boîtier (boitier_id) ou port console (boitier_id, port_id).
-- Retrait par retire_le.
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

-- Exécutions de scripts, lancées par le hub (id choisi par le hub) ou sur
-- le boîtier (remontées par execution.locale). params : JSON sans aucun
-- secret ; etapes : []agentproto.ExecutionEtat en JSON ; sortie : chemin
-- de la sortie chiffrée, relatif à RELAIS_DATA_DIR ; destination : celle
-- des fichiers déposés (agentproto.LireDestination).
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
);
CREATE INDEX executions_boitier ON executions (boitier_id, debut);

-- Fichiers déposés par relais_deposer (POST /agent/v1/depots), chiffrés
-- au repos, rattachés à l'exécution. Pas de clé étrangère vers executions :
-- le dépôt d'une exécution lancée hors ligne peut précéder son
-- execution.locale. fichier_id : copie rangée dans la bibliothèque ou le
-- dossier du site selon destination, NULL sinon (erreur_rangement dit
-- pourquoi).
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

-- Paquets de l'agent connus du hub (Release GitHub ou téléversé), chiffrés
-- au repos ; chemin relatif à RELAIS_DATA_DIR.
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

-- Déploiements d'une version de l'agent : politique auto (progressive) ou
-- manuel ; arrete_le : arrêté au premier échec ou à la main.
CREATE TABLE deploiements (
	id         INTEGER PRIMARY KEY,
	version    TEXT NOT NULL,
	politique  TEXT NOT NULL CHECK (politique IN ('auto', 'manuel')),
	lance_par  INTEGER,
	lance_le   INTEGER,
	fini_le    INTEGER,
	arrete_le  INTEGER
);

-- État d'un boîtier dans un déploiement (agentproto.MajEtat.Etat, ou
-- "attente" avant l'envoi).
CREATE TABLE deploiement_boitiers (
	deploiement_id INTEGER NOT NULL REFERENCES deploiements (id),
	boitier_id     INTEGER NOT NULL REFERENCES boitiers (id),
	etat           TEXT NOT NULL,
	maj_le         INTEGER,
	raison         TEXT,
	PRIMARY KEY (deploiement_id, boitier_id)
);

-- Dossiers par site : l'arbre des fichiers d'un site est fait des mêmes
-- dossiers que la bibliothèque, marqués de son site_id (NULL = dossier de
-- la bibliothèque). Chaque dossier d'un site porte son site_id ; la racine
-- d'un site est son unique dossier sans parent, au nom vide (le nom
-- affiché est celui du site). Les noms restent uniques par dossier parent,
-- mais un site peut avoir un dossier du même nom qu'un dossier de la
-- bibliothèque : l'index unique dossiers_nom est remplacé par deux index
-- partiels (aucune ligne touchée).
ALTER TABLE dossiers ADD COLUMN site_id INTEGER REFERENCES sites (id);
DROP INDEX dossiers_nom;
CREATE UNIQUE INDEX dossiers_nom_bibliotheque ON dossiers (IFNULL(parent_id, 0), nom) WHERE site_id IS NULL;
CREATE UNIQUE INDEX dossiers_nom_site ON dossiers (site_id, IFNULL(parent_id, 0), nom) WHERE site_id IS NOT NULL;
CREATE INDEX dossiers_site ON dossiers (site_id);
