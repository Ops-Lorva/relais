-- A client account left without any site is removed when its last site
-- is revoked (internal/utilisateurs, removeClientWithoutSite): disabled,
-- address suffixed and free again, row kept for the audit log. This does
-- the same for the accounts that lost their last site before that rule.

UPDATE sessions_web SET expire_le = unixepoch()
WHERE expire_le > unixepoch() AND utilisateur_id IN (SELECT u.id FROM utilisateurs u
	WHERE u.client = 1 AND NOT EXISTS (SELECT 1 FROM client_sites_current c WHERE c.user_id = u.id));

UPDATE invitations SET annulee_le = unixepoch()
WHERE utilise_le IS NULL AND annulee_le IS NULL AND utilisateur_id IN (SELECT u.id FROM utilisateurs u
	WHERE u.client = 1 AND NOT EXISTS (SELECT 1 FROM client_sites_current c WHERE c.user_id = u.id));

UPDATE utilisateurs SET email = email || '#removed-' || id, actif = 0, desactive_le = IFNULL(desactive_le, unixepoch())
WHERE client = 1 AND NOT EXISTS (SELECT 1 FROM client_sites_current c WHERE c.user_id = utilisateurs.id);
