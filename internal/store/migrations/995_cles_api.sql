-- Personal API keys (MCP server, POST /mcp): several per
-- account, each named. A key carries the rights and the sites of its
-- account, nothing more, and requires the api.cles right, which no group
-- receives here (the Administrateur has all the rights automatically). hash:
-- store.HashJeton of the key, shown only once. Nothing is deleted:
-- a revoked key keeps its row. utilise_le: last call.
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
