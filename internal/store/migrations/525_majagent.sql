-- Jalon 5, tâche 10 : mise à jour de l'agent depuis le hub.
-- Architecture Debian du paquet de l'agent du boîtier (amd64, arm64,
-- armhf), déduite de celle annoncée à l'appairage ; NULL tant qu'elle
-- n'est pas connue.
ALTER TABLE boitiers ADD COLUMN arch TEXT;
-- Reprise manuelle d'un déploiement arrêté : les échecs antérieurs
-- n'arrêtent plus le déploiement.
ALTER TABLE deploiements ADD COLUMN repris_le INTEGER;
-- Paquet envoyé au boîtier (agentproto.MajAgent.ID), lot (0 : premier
-- boîtier, puis lots de 5) et heure de l'envoi.
ALTER TABLE deploiement_boitiers ADD COLUMN maj_id INTEGER REFERENCES majs_agent (id);
ALTER TABLE deploiement_boitiers ADD COLUMN lot INTEGER;
ALTER TABLE deploiement_boitiers ADD COLUMN envoye_le INTEGER;
