-- Support d'un panneau de brassage : cuivre ('') ou fibre, simplex (un
-- brin par port) ou duplex (une paire). Par port : son connecteur (RJ45 ou
-- SFP) et son profil, accès (un réseau) ou trunk (reseau_id est alors le
-- réseau natif).
ALTER TABLE site_equipements ADD COLUMN support TEXT NOT NULL DEFAULT '' CHECK (support IN ('', 'fibre-simplex', 'fibre-duplex'));
ALTER TABLE site_ports ADD COLUMN connecteur TEXT NOT NULL DEFAULT '' CHECK (connecteur IN ('', 'rj45', 'sfp'));
ALTER TABLE site_ports ADD COLUMN mode TEXT NOT NULL DEFAULT '' CHECK (mode IN ('', 'acces', 'trunk'));
