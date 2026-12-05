-- PIN à changer (E1 de l'audit v1) : un nouveau PIN fait 8 chiffres au
-- moins ; un PIN existant, d'avant la règle, reste accepté, mais le hub
-- ne connaît pas sa longueur : il est marqué à changer. Le compte voit une
-- invitation dans Mon compte › Accès terrain, l'admin le voit dans la
-- liste des utilisateurs. Un PIN tiré ou choisi ensuite remet 0.

ALTER TABLE utilisateurs ADD COLUMN pin_a_changer INTEGER NOT NULL DEFAULT 0 CHECK (pin_a_changer IN (0, 1));
UPDATE utilisateurs SET pin_a_changer = 1 WHERE pin_empreinte IS NOT NULL;
