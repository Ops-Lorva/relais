-- A Wi-Fi's password, typed in its window and sealed by the master key
-- like a credential's values (RLV1 object; NULL: none). identifiant_id
-- stays, no longer written nor read.
ALTER TABLE site_wifi ADD COLUMN mdp BLOB;
