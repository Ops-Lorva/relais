-- Quatrième jalon : l'accès à distance. Outils lancés depuis le hub
-- (exécutions, captures déposées par le boîtier), rebonds SSH par le hub.
-- Le shell du boîtier est une session de terminal (sessions_terminal.type
-- = 'shell'). La clé d'hôte du serveur SSH est scellée dans reglages
-- (cle ssh_cle_hote). Migration additive : aucune colonne ni ligne
-- retirée. Plages réservées aux tâches du jalon : 410–414 (shell),
-- 415–419 (rebond SSH), 420–424 (outils).

-- Outils lancés depuis la fiche d'un boîtier. id est choisi par le hub et
-- repris dans outil.* ; params est la demande en JSON ; resultat est un
-- agentproto.ResultatOutil en JSON, scellé.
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
CREATE INDEX outils_executions_boitier ON outils_executions (boitier_id, lance_le);

-- Captures déposées par le boîtier (POST /agent/v1/captures), chiffrées
-- au repos ; chemin est relatif à RELAIS_DATA_DIR.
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

-- Rebonds SSH par le hub : ouverture, fermeture et volume seulement (le
-- contenu est chiffré de bout en bout). octets_entree : du poste vers le
-- boîtier ; octets_sortie : du boîtier vers le poste.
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
CREATE INDEX rebonds_ssh_boitier ON rebonds_ssh (boitier_id, debut);
CREATE INDEX rebonds_ssh_utilisateur ON rebonds_ssh (utilisateur_id, debut);
