-- Avertissement non bloquant des réglages appliqués (NTP absent), tenu à
-- part de reglages_erreur : il ne retient plus « prêt à partir ».

ALTER TABLE boitiers ADD COLUMN reglages_avertissement TEXT;

UPDATE boitiers SET reglages_avertissement = 'ntp_absent', reglages_erreur = NULL
	WHERE reglages_erreur = 'NTP : service absent';
