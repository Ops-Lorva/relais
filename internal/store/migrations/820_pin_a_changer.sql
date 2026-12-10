-- PIN to change (E1 of the v1 audit): a new PIN has 8 digits at
-- least; an existing PIN, from before the rule, stays accepted, but the hub
-- does not know its length: it is marked to change. The account sees an
-- invitation in Mon compte › Accès terrain, the admin sees it in the
-- users list. A PIN drawn or chosen afterwards resets it to 0.

ALTER TABLE utilisateurs ADD COLUMN pin_a_changer INTEGER NOT NULL DEFAULT 0 CHECK (pin_a_changer IN (0, 1));
UPDATE utilisateurs SET pin_a_changer = 1 WHERE pin_empreinte IS NOT NULL;
