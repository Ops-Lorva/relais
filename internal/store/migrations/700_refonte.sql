-- Refonte 0.7 : connexions d'un boîtier sans inventaire. Migration
-- additive : aucune ligne existante n'est changée.
--
-- ports_console.nom reste le nom de l'adaptateur USB, posé par l'agent.
-- nom_lu : nom d'hôte lu sur l'invite de l'équipement (agent 0.7.0 ou
-- flux de la console) ; nom_choisi : nom donné à la main, jamais écrasé
-- par un nom lu. Affiché : nom_choisi, sinon nom_lu, sinon « Console N ».
ALTER TABLE ports_console ADD COLUMN nom_lu TEXT;
ALTER TABLE ports_console ADD COLUMN nom_lu_le INTEGER;
ALTER TABLE ports_console ADD COLUMN nom_choisi TEXT;

-- Adresses SSH (ou telnet) d'un boîtier, déclarées à la main : seules
-- cibles, avec ses consoles, où un secret du coffre peut partir. Une ligne
-- retirée (retiree_le) reste ; cle_hote est la clé d'hôte SSH retenue à
-- la première connexion du hub.
CREATE TABLE connexions_declarees (
	id          INTEGER PRIMARY KEY,
	boitier_id  INTEGER NOT NULL REFERENCES boitiers (id),
	type        TEXT NOT NULL CHECK (type IN ('ssh', 'telnet')),
	adresse     TEXT NOT NULL,
	port        INTEGER NOT NULL DEFAULT 22,
	nom_lu      TEXT,
	nom_lu_le   INTEGER,
	nom_choisi  TEXT,
	cle_hote    TEXT,
	ajoutee_par INTEGER,                -- utilisateur
	ajoutee_le  INTEGER,
	retiree_le  INTEGER
);
CREATE UNIQUE INDEX connexions_declarees_active ON connexions_declarees (boitier_id, type, adresse, port)
	WHERE retiree_le IS NULL;

-- Dossier sensible (Configurations d'un site) : ses fichiers ne se
-- téléchargent ni ne s'envoient sans élévation, et chaque accès est
-- journalisé.
ALTER TABLE dossiers ADD COLUMN sensible INTEGER NOT NULL DEFAULT 0;
