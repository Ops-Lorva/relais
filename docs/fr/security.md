[English](../en/security.md) · **Français**

# Sécurité

## Modèle de confiance

**Qui tient un compte admin du hub tient les boîtiers en root.** C'est le modèle, pas un défaut : le hub pousse les clés SSH de ses utilisateurs sur les boîtiers, ouvre le rebond vers eux, et le compte `tech` d'un boîtier est root par `sudo`. Prendre le hub, ou un compte admin, c'est prendre le parc.

Un **technicien** est root sur les boîtiers des sites qui lui sont ouverts : sa clé SSH y est poussée. Le **site par défaut** est ouvert à tous les techniciens : un boîtier qui y reste est à la portée de chacun d'eux. Rangez chaque boîtier dans le site de son client avant l'envoi.

Protégez donc le hub comme le parc entier : second facteur pour tous les comptes (imposé), peu de comptes admin, hub derrière un proxy TLS avec `RELAIS_TRUSTED_PROXIES`, système de l'hôte tenu à jour, sauvegardes et clé maîtresse hors du serveur.

## Ce que protège chaque mécanisme

| Mécanisme | Protège | Ne protège pas |
|---|---|---|
| **Clé maîtresse** (`RELAIS_MASTER_KEY`) | les données au repos : base (secrets, identifiants, clé de signature du hub), bibliothèque, enregistrements, scripts, archives de sauvegarde. Un volume ou une archive volés sans la clé ne se lisent pas | un hub en marche ou son hôte pris : la clé est dans l'environnement du conteneur |
| **Signature hors ligne** (`relais-sign`) | un hub pris ne fait ni exécuter un script de sa main, ni installer une version de l'agent qu'il aurait fabriquée | ce que le hub fait par conception : pousser une clé SSH et rebondir vers le boîtier en `tech`, lancer un script déjà signé avec ses paramètres, proposer une version déjà signée plus récente. Avec la clé sur le hub (défaut), qui tient le hub signe ce qu'il veut |
| **Confiance du boîtier** | une clé de publication nouvelle n'entre que signée par l'ancienne, ou acceptée sur place ; l'aide root de mise à jour garde sa propre copie des clés, qu'un compte `relais` compromis ne modifie pas ; aucune version inférieure n'est installée | la première clé est prise de confiance au premier usage |
| **Empreinte de PIN propre au boîtier** | le hub n'envoie au boîtier qu'un vérificateur HMAC propre à lui ; une liste `techniciens.json` copiée seule ne permet aucune recherche, et les vérificateurs d'un boîtier ne valent rien sur un autre | un **boîtier volé avec sa carte SD** donne aussi sa clé : le PIN se cherche hors ligne au coût d'argon2id (19 Mio, 2 passes, environ une seconde par essai sur un Raspberry Pi ; 8 chiffres : 10⁸ essais), et un PIN trouvé ouvre le mode technicien sur tous les boîtiers des sites de ce technicien. Un agent 0.7 reçoit encore l'empreinte commune au parc, jusqu'à sa mise à jour |
| **Limites d'essais de PIN** (boîtier) | la recherche en ligne : par identifiant et adresse, blocage après 5 échecs (délai doublé jusqu'à 15 min) ; par adresse, après 10 ; par identifiant toutes adresses, ralenti (1 min au plus entre deux essais comptés, environ 65 essais par heure) ; pour tout le boîtier, ralenti au-delà de 20 échecs par heure. Une adresse qui est déjà entrée avec cet identifiant dans les 30 derniers jours garde son propre budget : sous une attaque ciblée depuis de nombreuses adresses, le technicien y entre sans attendre | un technicien sur une adresse nouvelle attend jusqu'à une minute environ après la fin de l'attaque, et n'entre pas tant qu'elle dure. Qui partage cette adresse connue (même NAT) a son budget (5 échecs, puis blocages jusqu'à 15 min), et ces échecs comptent toujours contre l'identifiant. Un attaquant qui change d'adresse mène encore environ 65 essais par heure contre un identifiant : un PIN à 6 chiffres tient des mois, pas des années |
| **Wi‑Fi de gestion** | WPA2 ; aucun transfert vers le réseau du client : on n'y joint que le boîtier, en mode client ; le mode technicien demande un PIN, le SSH une clé | il est **commun au parc** : qui lit la phrase sur un boîtier volé rejoint le Wi‑Fi de gestion de tous les boîtiers |
| **Masquage des secrets** | rattrape l'erreur d'un script honnête | un script signé qui veut faire sortir un secret |

## Ports exposés

**Hub** :

| Port | Ouvert à | Usage |
|---|---|---|
| `443/tcp` (proxy) | Internet | interface web, `/api/v1/pairing`, lien de secours `/agent/v1` |
| `51820/udp` | Internet | tunnel WireGuard, servi par le processus du hub |
| `2222/tcp` | Internet | rebond SSH : il ne fait que relayer vers le SSH d'un boîtier visible, rien d'autre |
| `8470/tcp` | le proxy seulement | interface web du conteneur |
| `8444/tcp` | jamais publié | agents, dans le tunnel ; le hub vérifie que l'adresse source est celle du boîtier |

**Boîtier** (pare-feu `inet relais`, politique `drop`, **aucun transfert** entre interfaces) :

| Arrivée | Ouvert |
|---|---|
| Wi‑Fi de gestion (`wlan0`) | tout (page locale, SSH) |
| réseau du client, depuis une adresse privée | ping, SSH (22), TFTP (69/udp), HTTP des fichiers (8069), page locale (80→443) si le réglage l'ouvre |
| réseau du client, depuis une adresse publique | rien |
| tunnel (`relais0`) | SSH (22) seulement |

Le boîtier **sort** vers le hub (UDP du tunnel, HTTPS de secours), les dépôts APT (mises à jour de sécurité Debian, appliquées seules ; paquet `relais-agent`), DNS et NTP.

## Ce que l'agent relaie chez le client

- les **consoles série** branchées sur lui ;
- des flux TCP demandés par le hub, vers une **adresse privée** seulement (RFC 1918, `fc00::/7`), jamais Internet : son propre SSH pour le rebond, et les adresses SSH déclarées par un admin pour le terminal SSH ;
- les **scripts** signés, qui joignent le réseau du client depuis le boîtier ;
- les **outils** (ping, traceroute, DNS, scan d'un /22 au plus, capture), bornés en durée et en taille, sur les réseaux du boîtier ;
- les **fichiers** préparés par le hub, servis en TFTP et HTTP en lecture ; le TFTP n'accepte une écriture que pendant une action qui l'attend, de l'équipement visé.

Il n'ouvre jamais le réseau du client vers l'extérieur : pas de routage, pas de transfert SSH (`-L`, `-R`, `-D`) pour `tech`, rien du Wi‑Fi vers `eth0`.

## Secrets à garder hors du serveur

- la **clé maîtresse** (coffre de mots de passe) : sans elle, rien ne se relit ni ne se restaure ;
- les **archives de sauvegarde**, copiées ailleurs ;
- les **codes de secours** du second facteur des admins ;
- la **clé hors ligne** `key.relais` et sa phrase, si vous l'utilisez ;
- le mot de passe de `tech` et le Wi‑Fi d'installation, affichés une fois par `install.sh`.

## Un boîtier volé

1. Révoquez-le : fiche du boîtier, carte Administration, « Révoquer ». Son jeton et son pair WireGuard tombent aussitôt.
2. Faites changer leur PIN aux techniciens des sites qu'il servait (Mon compte › Accès terrain).
3. Tirez un nouveau mot de passe du Wi‑Fi de gestion (Réglages › Boîtiers) et réimprimez les étiquettes.
4. Considérez comme lus ce que sa carte contenait : fichiers préparés et configurations reçues en TFTP depuis moins d'une heure. Les identifiants du coffre n'y sont jamais écrits (ils restent en mémoire le temps d'un script).

## Un compte compromis

1. Désactivez-le (Réglages › Utilisateurs, « Désactiver ») : ses sessions, terminaux et rebonds se ferment, sa clé SSH quitte les boîtiers en moins d'une minute.
2. Réinitialisez son second facteur et son mot de passe avant de le réactiver.
3. Relisez Activité › Journal et Sessions. Tout compte qui voit un site peut, sous élévation, afficher les valeurs de ses identifiants (bouton « Voir ») ; chaque affichage est noté au journal (« Révèle l'identifiant », avec l'identifiant et le site, jamais la valeur) : changez les valeurs de ceux que ce compte a révélés.
4. Un compte **admin** compromis vaut un hub compromis : vérifiez les clés SSH, les adresses SSH déclarées, les scripts publiés et la clé de publication ; changez les identifiants du coffre exposés ; si l'hôte lui-même a pu être lu, la clé maîtresse et donc toutes les données le sont aussi.

## Signaler une faille

Pas d'issue publique : passez par l'onglet **Security** du dépôt GitHub, « Report a vulnerability », avec le composant (hub ou agent), la version (`relais-hub version`, `relais-agent version`), les étapes et l'effet observé. Voir [`SECURITY.md`](../../SECURITY.md). Seules les dernières versions `hub-X.Y.Z` et `agent-X.Y.Z` reçoivent les correctifs.
