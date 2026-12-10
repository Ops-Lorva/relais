-- Non-blocking warning of the applied settings (NTP missing), kept
-- apart from reglages_erreur: it no longer holds back "prêt à partir".

ALTER TABLE boitiers ADD COLUMN reglages_avertissement TEXT;

UPDATE boitiers SET reglages_avertissement = 'ntp_absent', reglages_erreur = NULL
	WHERE reglages_erreur = 'NTP : service absent';
