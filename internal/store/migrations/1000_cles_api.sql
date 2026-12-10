-- Clés d'API personnelles (serveur MCP, POST /mcp) : plusieurs par
-- compte, chacune nommée. Une clé porte les droits et les sites de son
-- compte, rien de plus, et demande le droit api.cles, qu'aucun groupe ne
-- reçoit ici (l'Administrateur a tous les droits d'office). hash :
-- store.HashJeton de la clé, montrée une seule fois. Rien ne se supprime :
-- une clé révoquée garde sa ligne. utilise_le : dernier appel.
CREATE TABLE cles_api (
	id             INTEGER PRIMARY KEY,
	utilisateur_id INTEGER NOT NULL REFERENCES utilisateurs (id),
	nom            TEXT NOT NULL,
	hash           TEXT NOT NULL UNIQUE,
	cree_le        INTEGER NOT NULL,
	utilise_le     INTEGER,
	revoque_le     INTEGER
);
CREATE INDEX cles_api_utilisateur ON cles_api (utilisateur_id) WHERE revoque_le IS NULL;
