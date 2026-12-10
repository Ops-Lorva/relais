-- The hub's SSH terminal (0.7.0): host key presented by a declared SSH
-- address when it differs from the retained key (cle_hote, trust on
-- first use). The connection stays blocked as long as an admin has not
-- accepted that particular key, by its fingerprint (connexions.AccepterCleHote).
-- Additive migration: no existing row is changed.
ALTER TABLE connexions_declarees ADD COLUMN cle_hote_vue TEXT;
ALTER TABLE connexions_declarees ADD COLUMN cle_hote_vue_le INTEGER;
