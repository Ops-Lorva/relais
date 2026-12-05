-- Terminal SSH du hub (0.7.0) : clé d'hôte présentée par une adresse SSH
-- déclarée quand elle diffère de la clé retenue (cle_hote, confiance au
-- premier usage). La connexion reste bloquée tant qu'un admin n'a pas
-- accepté cette clé-là, par son empreinte (connexions.AccepterCleHote).
-- Migration additive : aucune ligne existante n'est changée.
ALTER TABLE connexions_declarees ADD COLUMN cle_hote_vue TEXT;
ALTER TABLE connexions_declarees ADD COLUMN cle_hote_vue_le INTEGER;
