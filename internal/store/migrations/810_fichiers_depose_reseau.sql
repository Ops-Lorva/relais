-- File dropped by the network (M2 of the v1 audit): arrived through TFTP on
-- a box, outside any action launched from the hub (a device,
-- or any workstation of the customer's network, wrote it). The interface
-- flags it with a chip. The files already kept are not marked:
-- nothing distinguishes afterwards a TFTP drop from an execution drop.

ALTER TABLE fichiers ADD COLUMN depose_reseau INTEGER NOT NULL DEFAULT 0 CHECK (depose_reseau IN (0, 1));
