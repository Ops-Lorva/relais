-- Équipements d'un site, saisis à la main : fiche générique (type,
-- marque, modèle, numéro de série, adresses IP et MAC, nombre de ports, identifiant
-- du coffre) et, par port, son libellé, son réseau et ce qui y est
-- branché : le port d'un autre équipement du site (lien tenu des deux
-- côtés) ou un texte libre. Retrait par retire_le.
CREATE TABLE site_equipements (
	id             INTEGER PRIMARY KEY,
	site_id        INTEGER NOT NULL REFERENCES sites (id),
	nom            TEXT NOT NULL,
	type           TEXT NOT NULL CHECK (type IN ('switch', 'routeur', 'pare-feu', 'borne', 'serveur', 'enregistreur', 'camera', 'panneau', 'onduleur', 'autre')),
	marque         TEXT NOT NULL DEFAULT '',
	modele         TEXT NOT NULL DEFAULT '',
	numero_serie   TEXT NOT NULL DEFAULT '',
	adresse        TEXT NOT NULL DEFAULT '',
	mac            TEXT NOT NULL DEFAULT '',
	ports          INTEGER NOT NULL DEFAULT 0 CHECK (ports BETWEEN 0 AND 128),
	identifiant_id INTEGER REFERENCES identifiants (id),
	note           TEXT NOT NULL DEFAULT '',
	cree_le        INTEGER NOT NULL,
	modifie_le     INTEGER NOT NULL,
	retire_le      INTEGER
);
CREATE INDEX site_equipements_site ON site_equipements (site_id);

-- Un port a une face, « avant » ; un panneau de brassage en a deux,
-- « avant » (vers le switch) et « arriere » (vers la prise ou l'équipement
-- au bout). Libellé et réseau du port sont portés par la face avant.
CREATE TABLE site_ports (
	equipement_id      INTEGER NOT NULL REFERENCES site_equipements (id),
	numero             INTEGER NOT NULL CHECK (numero BETWEEN 1 AND 128),
	face               TEXT NOT NULL DEFAULT 'avant' CHECK (face IN ('avant', 'arriere')),
	libelle            TEXT NOT NULL DEFAULT '',
	reseau_id          INTEGER REFERENCES site_reseaux (id),
	vers_equipement_id INTEGER REFERENCES site_equipements (id),
	vers_port          INTEGER,
	vers_face          TEXT CHECK (vers_face IN ('avant', 'arriere')),
	vers_texte         TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (equipement_id, numero, face)
);
CREATE INDEX site_ports_vers ON site_ports (vers_equipement_id, vers_port, vers_face);
