-- Clé propre à chaque boîtier pour ses empreintes de PIN (E1 de l'audit
-- v1) : le hub n'envoie plus à un agent récent l'empreinte argon2 commune
-- à tout le parc, mais HMAC-SHA256(clé du boîtier, empreinte), avec la
-- clé. Scellée par la clé maîtresse ; tirée au premier envoi.

ALTER TABLE boitiers ADD COLUMN cle_pin BLOB;
