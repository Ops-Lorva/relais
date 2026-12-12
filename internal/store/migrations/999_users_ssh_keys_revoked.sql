-- SSH keys revoked with the account's access (password reset by link,
-- second factor reset, disabling): retiree_le is set as for a removal, so
-- the jump host and the boxes drop the key; revoquee_le tells the profile
-- it was revoked rather than removed by its owner. Nothing is deleted.

ALTER TABLE cles_ssh ADD COLUMN revoquee_le INTEGER;
