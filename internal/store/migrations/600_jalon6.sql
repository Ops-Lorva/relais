-- Sixième jalon : équipements, configurations, stockage de l'équipement
-- distant, opérations préparées. Migration additive : aucune table
-- recréée, aucune ligne retirée ; la table equipements du premier jalon
-- garde ses colonnes et ses lignes. Plages réservées aux tâches du
-- jalon : 610–619 (T1, équipements), 620–624 (T2, configurations),
-- 625–629 (T3, stockage), 630–634 (T4, opérations).

-- Équipements : un numéro de série = une ligne (serie reste UNIQUE NOT
-- NULL). famille (manifeste.FamillesConnues, déduite de @equipement),
-- plateforme, rommon, mode (install | bundle) : lus sur l'équipement.
-- candidat = 1 : ligne posée sans lecture de l'équipement ; jamais une
-- connexion déclarée (coffre, docs/scripts.md).
ALTER TABLE equipements ADD COLUMN famille TEXT;
ALTER TABLE equipements ADD COLUMN plateforme TEXT;
ALTER TABLE equipements ADD COLUMN rommon TEXT;
ALTER TABLE equipements ADD COLUMN mode TEXT;
ALTER TABLE equipements ADD COLUMN premiere_vue INTEGER;
ALTER TABLE equipements ADD COLUMN candidat INTEGER NOT NULL DEFAULT 0;
CREATE INDEX equipements_site ON equipements (site_id);
CREATE INDEX equipements_boitier ON equipements (boitier_id);

-- Moyens de joindre un équipement : port console d'un boîtier, ou adresse
-- en SSH ou telnet. source : console | cdp | lldp | scan | manuel | script.
-- declaree = 1 seulement pour une connexion ajoutée par un humain ou
-- rattachée par le numéro de série lu sur une console du boîtier :
-- la découverte seule (scan, CDP/LLDP) ne déclare rien (décision du
-- 04/12). Seules les connexions déclarées reçoivent un identifiant du
-- coffre hors admin.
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
CREATE UNIQUE INDEX equipement_connexions_cle ON equipement_connexions (equipement_id, type, IFNULL(port_id, ''), IFNULL(adresse, ''));
CREATE INDEX equipement_connexions_boitier ON equipement_connexions (boitier_id);

-- Candidats « à identifier » : hôtes du scan (ports 22/23, fabricant par
-- l'OUI, bannière), voisins CDP/LLDP, ajouts manuels. equipement_id :
-- rattaché dès qu'une connexion lit sa série. Retrait par retire_le.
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
);
CREATE INDEX candidats_site ON candidats (site_id, adresse);

-- Instantanés lus sur l'équipement (@interface, @vlan, @voisin,
-- @stockage, @fichier) : la lecture la plus récente (lu_le) fait foi, les
-- anciennes restent.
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
CREATE INDEX equipement_interfaces_lu ON equipement_interfaces (equipement_id, lu_le);

CREATE TABLE equipement_vlans (
	equipement_id INTEGER NOT NULL REFERENCES equipements (id),
	id            INTEGER NOT NULL,
	nom           TEXT,
	lu_le         INTEGER NOT NULL
);
CREATE INDEX equipement_vlans_lu ON equipement_vlans (equipement_id, lu_le);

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
CREATE INDEX equipement_voisins_lu ON equipement_voisins (equipement_id, lu_le);

CREATE TABLE stockages (
	equipement_id INTEGER NOT NULL REFERENCES equipements (id),
	fs            TEXT NOT NULL,
	total         INTEGER,
	libre         INTEGER,
	lu_le         INTEGER NOT NULL
);
CREATE INDEX stockages_lu ON stockages (equipement_id, lu_le);

CREATE TABLE equipement_fichiers (
	equipement_id INTEGER NOT NULL REFERENCES equipements (id),
	fs            TEXT NOT NULL,
	nom           TEXT NOT NULL,
	taille        INTEGER,
	etat          TEXT NOT NULL CHECK (etat IN ('en_service', 'inactif', 'autre')),
	lu_le         INTEGER NOT NULL
);
CREATE INDEX equipement_fichiers_lu ON equipement_fichiers (equipement_id, lu_le);

-- Configurations : une version par dépôt typé (running, startup, autre),
-- chiffrée au repos (chemin relatif à RELAIS_DATA_DIR). serie et site_id :
-- ceux de l'époque. Identique à la précédente (sha256) : pas de nouvelle
-- ligne, revue_le avancé. origine : script (relais_deposer --type) ou
-- tftp (dépôt TFTP remonté) ; a_classer = 1 : équipement non trouvé.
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
);
CREATE INDEX configs_equipement ON configs (equipement_id, recue_le);
CREATE INDEX configs_a_classer ON configs (a_classer) WHERE a_classer = 1;

-- Opérations préparées (décision 6) : gardées sur le boîtier jusqu'à
-- jusqua, lancées par le client ; identifiant_id est lu au lancement
-- seulement, jamais envoyé avec l'opération. params : JSON sans secret.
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
);
CREATE INDEX operations_boitier ON operations (boitier_id, jusqua);

-- Exécutions lancées par le hub sans utilisateur (executions.LancerSysteme) :
-- origine reste 'hub' (la contrainte du jalon 5 n'est pas recréée) ;
-- declencheur dit pourquoi : client (opération préparée) ou systeme
-- (relecture automatique). NULL : lancée par un utilisateur.
ALTER TABLE executions ADD COLUMN declencheur TEXT CHECK (declencheur IN ('client', 'systeme'));
