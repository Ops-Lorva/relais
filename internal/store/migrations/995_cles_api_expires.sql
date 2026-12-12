-- Optional expiry of an API key, chosen at its creation: past expires_at
-- the key is refused as an unknown one (and its Go mode is off). NULL:
-- never expires, the default, as for the keys made before. Named after
-- 995_cles_api.sql so that it sorts after it.
ALTER TABLE cles_api ADD COLUMN expires_at INTEGER;
