# Recette de la 1.0.0

Ce qui a été vérifié avant de publier la 1.0.0, sur quel banc, et ce qui reste à rejouer sur du vrai matériel.

Bancs : conteneurs Debian 13, un simulateur de commutateur IOS, Chromium et Firefox. **Aucune ligne de cette grille n'a été jouée sur un vrai Raspberry Pi, un vrai commutateur ou un vrai Wi-Fi** : la dernière colonne dit ce qui doit l'être.

| Réf. | Domaine | Vérification | Banc | Résultat | À rejouer sur vrai matériel |
|---|---|---|---|---|---|
| G1 | Suite | `vet`, tests, `-race` des paquets sensibles | machine de développement | OK | non |
| G2 | Paquet | `.deb` amd64, arm64 et armhf, dépendances, droits, dépôt APT signé (altération refusée), `install.sh` rejouable, secrets affichés une seule fois, purge qui garde l'état | conteneur | OK | oui : Raspberry Pi OS 13, arm64 et armhf |
| G3 | Catalogue | tests des 30 scripts, `check-library`, rôle retiré signalé | conteneur | OK | non |
| G4 | Hub | installation (jeton, second facteur), invitation, TOTP, confirmation d'identité, archive scellée (12 caractères au moins) | conteneur, navigateurs | OK | non |
| G5 | Migration | 0.7.0 avec données vers 1.0.0, redémarrage sans rejeu | conteneur | OK | non |
| G6 | Appairage | code, `relais-agent appairer` en root, reprise du service, révocation | conteneur | OK | oui |
| G7 | Mise à jour de l'agent | pilotée par le hub, signature vérifiée, retour arrière refusé | conteneur | OK | oui |
| G8 | Tunnel et secours | WireGuard monté, repli HTTPS | conteneur | OK | oui : UDP bloqué chez un client |
| G9 | Page locale | formulaires en http sur une adresse IP ; requêtes forgées depuis une autre origine refusées | Chromium, Firefox | OK | oui : téléphone sur le Wi-Fi de gestion |
| G10 | Page locale, mode client | PIN, sortie, mise à jour IOS assistée réussie puis en échec, à 390 px | Chromium, Firefox, simulateur | OK | oui : vrai commutateur, rechargement réel |
| G11 | Page locale, mode technicien | onglets et déconnexion accessibles à 390, 430 et 520 px | Chromium | OK | oui : téléphone |
| G12 | PIN | 598 essais en 10 minutes depuis 40 adresses : 10 essais utiles, le technicien déjà entré passe toujours ; PIN court hérité signalé | conteneur | OK | non |
| G13 | Terminal | console, shell, SSH vers une adresse déclarée, second facteur | Chromium, Firefox, simulateur | OK | oui : console série USB |
| G14 | TFTP | dépôt refusé hors action ; dépôt d'un tiers pendant une sauvegarde écarté, exécution en échec | conteneur | OK | oui : vrai IOS |
| G15 | Accès | boîtier sans site réservé à l'admin ; adresse publique refusée | conteneur, tests unitaires pour l'agent | OK | non |
| G16 | Réglages | service NTP absent en avertissement, « prêt à partir » | conteneur | OK | oui |
| G17 | Scripts | import du catalogue, signature, publication, exécution | conteneur, simulateur | OK | oui |
| G18 | Interface | 1440 et 390 px, clair et sombre, français, anglais, espagnol : aucune erreur serveur, aucune erreur de script, aucun débordement | Chromium, Firefox | OK | non |
| G19 | Non joué | Wi-Fi de gestion (point d'accès, filtrage), rebond SSH par redirection de port, passkeys | — | non vérifié | oui |

## Limites connues

- Une révocation arrive au boîtier en quelques minutes, pas à la seconde.
- Un voisin du réseau du client peut faire échouer une sauvegarde par TFTP en déposant un fichier pendant l'action ; son fichier n'est jamais rangé.
- Après un échec de vérification, `ios-upgrade` laisse l'image copiée en flash : rien n'est supprimé sans accord.
- Des messages d'erreur de synchronisation d'un catalogue restent en français dans l'interface anglaise et espagnole.
