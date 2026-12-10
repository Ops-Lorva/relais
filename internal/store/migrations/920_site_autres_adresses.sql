-- A device present in several networks (router, managed switch on
-- two VLANs) has only one sheet: its addresses in addition to the first,
-- separated by a space.
ALTER TABLE site_equipements ADD COLUMN autres_adresses TEXT NOT NULL DEFAULT '';
