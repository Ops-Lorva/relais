-- Milestone 5, task 6: publication of the scripts.
-- Hash and size of the signed object (the script's archive), to describe
-- a signed version without rereading or decrypting its archive.
ALTER TABLE signatures ADD COLUMN sha256 TEXT;
ALTER TABLE signatures ADD COLUMN taille INTEGER;
-- Scripts refused by the box for the last acknowledged list
-- (ScriptsOK.Refuses, "slug@version", in JSON).
ALTER TABLE boitiers ADD COLUMN scripts_refuses TEXT;
