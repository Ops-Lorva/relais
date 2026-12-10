-- Personal tokens of the SSH config file (GET /ssh-config): they only
-- serve to read this file. hash: store.HashJeton of the token, shown
-- only once. A new token revokes the previous one; a revoked
-- row stays. utilise_le: last download.
CREATE TABLE jetons_config_ssh (
	id             INTEGER PRIMARY KEY,
	utilisateur_id INTEGER NOT NULL REFERENCES utilisateurs (id),
	hash           TEXT NOT NULL UNIQUE,
	cree_le        INTEGER NOT NULL,
	utilise_le     INTEGER,
	revoque_le     INTEGER
);
CREATE UNIQUE INDEX jetons_config_ssh_actif ON jetons_config_ssh (utilisateur_id) WHERE revoque_le IS NULL;
