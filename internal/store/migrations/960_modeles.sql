-- Catalogue de modèles d'équipements, lu à la demande dans une
-- bibliothèque publique. Le hub ne garde que des noms : les marques
-- (rafraîchies une fois par jour) et les modèles des marques suivies (une
-- fois par heure). La définition d'un modèle et ses images ne sont
-- gardées qu'une fois le modèle choisi pour un équipement.
CREATE TABLE modeles_marques (
	nom            TEXT PRIMARY KEY,
	suivie         INTEGER NOT NULL DEFAULT 0,
	modeles_maj_le INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE modeles_catalogue (
	marque  TEXT NOT NULL,
	fichier TEXT NOT NULL,   -- nom du fichier, sans extension
	PRIMARY KEY (marque, fichier)
);
CREATE TABLE modeles_etat (
	cle    TEXT PRIMARY KEY,
	valeur INTEGER NOT NULL
);
-- ref : « Marque/fichier ».
CREATE TABLE modeles_definitions (
	ref       TEXT PRIMARY KEY,
	marque    TEXT NOT NULL,
	modele    TEXT NOT NULL,
	reference TEXT NOT NULL DEFAULT '',
	hauteur_u INTEGER NOT NULL DEFAULT 0,
	ports     TEXT NOT NULL DEFAULT '[]',   -- JSON : connecteur de chaque port
	recu_le   INTEGER NOT NULL
);
CREATE TABLE modeles_images (
	ref     TEXT NOT NULL,
	face    TEXT NOT NULL CHECK (face IN ('avant', 'arriere')),
	mime    TEXT NOT NULL,
	contenu BLOB NOT NULL,
	PRIMARY KEY (ref, face)
);
ALTER TABLE site_equipements ADD COLUMN modele_ref TEXT NOT NULL DEFAULT '';
