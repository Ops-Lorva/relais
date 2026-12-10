-- Management Wi‑Fi switched off. The global setting lives in reglages
-- (key wifi_gestion, enabled by default); wifi_gestion is the box's
-- override: NULL follows the global setting, 1 enabled, 0 disabled.
-- wifi_desactive is the state reported by the box (etat.wifi.desactive).

ALTER TABLE boitiers ADD COLUMN wifi_gestion INTEGER CHECK (wifi_gestion IN (0, 1));
ALTER TABLE boitiers ADD COLUMN wifi_desactive INTEGER NOT NULL DEFAULT 0;
