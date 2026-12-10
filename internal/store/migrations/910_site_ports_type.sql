-- Medium of a patch panel: copper ('') or fibre, simplex (one
-- strand per port) or duplex (a pair). Per port: its connector (RJ45 or
-- SFP) and its profile, access (one network) or trunk (reseau_id is then the
-- native network).
ALTER TABLE site_equipements ADD COLUMN support TEXT NOT NULL DEFAULT '' CHECK (support IN ('', 'fibre-simplex', 'fibre-duplex'));
ALTER TABLE site_ports ADD COLUMN connecteur TEXT NOT NULL DEFAULT '' CHECK (connecteur IN ('', 'rj45', 'sfp'));
ALTER TABLE site_ports ADD COLUMN mode TEXT NOT NULL DEFAULT '' CHECK (mode IN ('', 'acces', 'trunk'));
