-- Fourth milestone: remote access. Tools launched from the hub
-- (executions, captures dropped by the box), SSH jumps through the hub.
-- The box's shell is a terminal session (sessions_terminal.type
-- = 'shell'). The SSH server's host key is sealed in reglages
-- (key ssh_cle_hote). Additive migration: no column or row
-- removed. Ranges reserved for the tasks of the milestone: 410–414 (shell),
-- 415–419 (SSH jump), 420–424 (tools).

-- Tools launched from a box's sheet. id is chosen by the hub and
-- repeated in outil.*; params is the request in JSON; resultat is an
-- agentproto.ResultatOutil in JSON, sealed.
CREATE TABLE outils_executions (
	id         TEXT PRIMARY KEY,
	boitier_id INTEGER NOT NULL REFERENCES boitiers (id),
	type       TEXT NOT NULL CHECK (type IN ('capture', 'scan', 'ping', 'traceroute', 'dns')),
	params     TEXT,
	lance_par  INTEGER,                -- user
	lance_le   INTEGER NOT NULL,
	fini_le    INTEGER,                -- NULL = in progress
	resultat   BLOB,
	erreur     TEXT
);
CREATE INDEX outils_executions_boitier ON outils_executions (boitier_id, lance_le);

-- Captures dropped by the box (POST /agent/v1/captures), encrypted
-- at rest; chemin is relative to RELAIS_DATA_DIR.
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
CREATE INDEX captures_boitier ON captures (boitier_id, recue_le);
CREATE INDEX captures_outil ON captures (outil_id);

-- SSH jumps through the hub: opening, closing and volume only (the
-- content is end-to-end encrypted). octets_entree: from the workstation to the
-- box; octets_sortie: from the box to the workstation.
CREATE TABLE rebonds_ssh (
	id             INTEGER PRIMARY KEY,
	utilisateur_id INTEGER NOT NULL,
	boitier_id     INTEGER NOT NULL REFERENCES boitiers (id),
	empreinte      TEXT,              -- SSH key used, SHA256:…
	adresse        TEXT,              -- address of the connection
	debut          INTEGER NOT NULL,
	fin            INTEGER,           -- NULL = open
	octets_entree  INTEGER DEFAULT 0,
	octets_sortie  INTEGER DEFAULT 0,
	raison_fin     TEXT
);
CREATE INDEX rebonds_ssh_boitier ON rebonds_ssh (boitier_id, debut);
CREATE INDEX rebonds_ssh_utilisateur ON rebonds_ssh (utilisateur_id, debut);
