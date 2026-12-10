-- Tagged networks of a port, in addition to its (native) network: the
-- identifiers of site_reseaux, comma-separated, in order.
ALTER TABLE site_ports ADD COLUMN reseaux_tagues TEXT NOT NULL DEFAULT '';
