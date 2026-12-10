-- Catalog of device models, read on demand in a
-- public library. The hub only keeps names: the brands
-- (refreshed once a day) and the models of the followed brands (once
-- an hour). A model's definition and its images are only
-- kept once the model is chosen for a device.
CREATE TABLE modeles_marques (
	nom            TEXT PRIMARY KEY,
	suivie         INTEGER NOT NULL DEFAULT 0,
	modeles_maj_le INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE modeles_catalogue (
	marque  TEXT NOT NULL,
	fichier TEXT NOT NULL,   -- file name, without extension
	PRIMARY KEY (marque, fichier)
);
CREATE TABLE modeles_etat (
	cle    TEXT PRIMARY KEY,
	valeur INTEGER NOT NULL
);
-- ref: "Marque/fichier".
CREATE TABLE modeles_definitions (
	ref       TEXT PRIMARY KEY,
	marque    TEXT NOT NULL,
	modele    TEXT NOT NULL,
	reference TEXT NOT NULL DEFAULT '',
	hauteur_u INTEGER NOT NULL DEFAULT 0,
	ports     TEXT NOT NULL DEFAULT '[]',   -- JSON: connector of each port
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
