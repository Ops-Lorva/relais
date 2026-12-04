-- Jetons personnels du fichier de config SSH (GET /ssh-config) : ils ne
-- servent qu'à lire ce fichier. hash : store.HashJeton du jeton, montré
-- une seule fois. Un nouveau jeton révoque le précédent ; une ligne
-- révoquée reste. utilise_le : dernier téléchargement.
CREATE TABLE jetons_config_ssh (
	id             INTEGER PRIMARY KEY,
	utilisateur_id INTEGER NOT NULL REFERENCES utilisateurs (id),
	hash           TEXT NOT NULL UNIQUE,
	cree_le        INTEGER NOT NULL,
	utilise_le     INTEGER,
	revoque_le     INTEGER
);
CREATE UNIQUE INDEX jetons_config_ssh_actif ON jetons_config_ssh (utilisateur_id) WHERE revoque_le IS NULL;
