-- Sixth milestone: devices, configurations, storage of the remote
-- device, prepared operations. Additive migration: no table
-- recreated, no row removed; the equipements table of the first milestone
-- keeps its columns and its rows. Ranges reserved for the tasks of the
-- milestone: 610–619 (T1, devices), 620–624 (T2, configurations),
-- 625–629 (T3, storage), 630–634 (T4, operations).

-- Devices: one serial number = one row (serie stays UNIQUE NOT
-- NULL). famille (manifeste.FamillesConnues, deduced from @equipement),
-- plateforme, rommon, mode (install | bundle): read on the device.
-- candidat = 1: row set without reading the device; never a
-- declared connection (vault, docs/scripts.md).
ALTER TABLE equipements ADD COLUMN famille TEXT;
ALTER TABLE equipements ADD COLUMN plateforme TEXT;
ALTER TABLE equipements ADD COLUMN rommon TEXT;
ALTER TABLE equipements ADD COLUMN mode TEXT;
ALTER TABLE equipements ADD COLUMN premiere_vue INTEGER;
ALTER TABLE equipements ADD COLUMN candidat INTEGER NOT NULL DEFAULT 0;
CREATE INDEX equipements_site ON equipements (site_id);
CREATE INDEX equipements_boitier ON equipements (boitier_id);

-- Ways to reach a device: a box's console port, or an address
-- over SSH or telnet. source: console | cdp | lldp | scan | manuel | script.
-- declaree = 1 only for a connection added by a human or
-- attached through the serial number read on a console of the box:
-- discovery alone (scan, CDP/LLDP) declares nothing (decision of
-- 04/12). Only declared connections receive a credential from the
-- vault outside admin.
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

-- "À identifier" candidates: scan hosts (ports 22/23, vendor through
-- the OUI, banner), CDP/LLDP neighbours, manual additions. equipement_id:
-- attached as soon as a connection reads its serial. Removal through retire_le.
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
	ajoute_par    INTEGER,                  -- user (manual)
	retire_le     INTEGER
);
CREATE INDEX candidats_site ON candidats (site_id, adresse);

-- Snapshots read on the device (@interface, @vlan, @voisin,
-- @stockage, @fichier): the most recent read (lu_le) is authoritative, the
-- old ones stay.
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

-- Configurations: one version per typed drop (running, startup, other),
-- encrypted at rest (chemin relative to RELAIS_DATA_DIR). serie and site_id:
-- those of the time. Identical to the previous one (sha256): no new
-- row, revue_le moved forward. origine: script (relais_deposer --type) or
-- tftp (reported TFTP drop); a_classer = 1: device not found.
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

-- Prepared operations (decision 6): kept on the box until
-- jusqua, launched by the customer; identifiant_id is read at launch
-- only, never sent with the operation. params: JSON without a secret.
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
	preparee_par   INTEGER,                 -- user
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

-- Executions launched by the hub without a user (executions.LancerSysteme):
-- origine stays 'hub' (the milestone 5 constraint is not recreated);
-- declencheur says why: client (prepared operation) or systeme
-- (automatic reread). NULL: launched by a user.
ALTER TABLE executions ADD COLUMN declencheur TEXT CHECK (declencheur IN ('client', 'systeme'));
