-- Réseaux tagués d'un port, en plus de son réseau (natif) : les
-- identifiants de site_reseaux, séparés par des virgules, dans l'ordre.
ALTER TABLE site_ports ADD COLUMN reseaux_tagues TEXT NOT NULL DEFAULT '';
