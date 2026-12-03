-- Wi‑Fi de gestion coupé. Le réglage global vit dans reglages
-- (cle wifi_gestion, défaut activé) ; wifi_gestion est la surcharge du
-- boîtier : NULL suit le réglage global, 1 activé, 0 désactivé.
-- wifi_desactive est l'état remonté par le boîtier (etat.wifi.desactive).

ALTER TABLE boitiers ADD COLUMN wifi_gestion INTEGER CHECK (wifi_gestion IN (0, 1));
ALTER TABLE boitiers ADD COLUMN wifi_desactive INTEGER NOT NULL DEFAULT 0;
