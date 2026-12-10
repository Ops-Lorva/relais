-- A device's interfaces (Vlan100, Gi1/0/1, LAN…), each with
-- its address: a JSON array [{"nom":"","adresse":""}]. Replaces
-- autres_adresses, whose content is taken over at the hub's startup.
ALTER TABLE site_equipements ADD COLUMN interfaces TEXT NOT NULL DEFAULT '[]';
