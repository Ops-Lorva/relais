-- Key specific to each box for its PIN hashes (E1 of the
-- v1 audit): the hub no longer sends a recent agent the argon2 hash common
-- to the whole fleet, but HMAC-SHA256(box key, hash), with the
-- key. Sealed by the master key; drawn at the first sending.

ALTER TABLE boitiers ADD COLUMN cle_pin BLOB;
