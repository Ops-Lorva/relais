-- Slots of a modular patch panel, in order, as JSON: name, port count
-- and medium of the cassette (0 ports: empty slot), destination. Empty:
-- a flat panel (or any other device). Validated by the code.
ALTER TABLE site_equipements ADD COLUMN slots TEXT NOT NULL DEFAULT '';
