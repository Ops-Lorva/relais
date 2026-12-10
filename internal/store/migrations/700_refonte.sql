-- 0.7 redesign: a box's connections without an inventory. Additive
-- migration: no existing row is changed.
--
-- ports_console.nom stays the USB adapter's name, set by the agent.
-- nom_lu: host name read on the device's prompt (agent 0.7.0 or
-- console stream); nom_choisi: name given by hand, never overwritten
-- by a read name. Displayed: nom_choisi, otherwise nom_lu, otherwise "Console N".
ALTER TABLE ports_console ADD COLUMN nom_lu TEXT;
ALTER TABLE ports_console ADD COLUMN nom_lu_le INTEGER;
ALTER TABLE ports_console ADD COLUMN nom_choisi TEXT;

-- SSH (or telnet) addresses of a box, declared by hand: the only
-- targets, with its consoles, where a vault secret can go. A
-- removed row (retiree_le) stays; cle_hote is the SSH host key retained at
-- the hub's first connection.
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
	ajoutee_par INTEGER,                -- user
	ajoutee_le  INTEGER,
	retiree_le  INTEGER
);
CREATE UNIQUE INDEX connexions_declarees_active ON connexions_declarees (boitier_id, type, adresse, port)
	WHERE retiree_le IS NULL;

-- Sensitive folder (a site's Configurations): its files are neither
-- downloaded nor sent without elevation, and each access is
-- logged.
ALTER TABLE dossiers ADD COLUMN sensible INTEGER NOT NULL DEFAULT 0;
