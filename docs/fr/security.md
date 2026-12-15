[English](../en/security.md) · **Français**

# Sécurité

## Modèle de confiance

**Un technicien qui a un compte est une personne de confiance.** Il lit les identifiants de ses sites (bouton « Voir »), et il est root sur leurs boîtiers : sa clé SSH y est poussée. Chaque lecture d'identifiant est notée au journal, jamais la valeur.

**La personne à qui on ne fait pas confiance n'a pas de compte.** Elle branche le boîtier, ou passe par le mode client de la page locale. Aucun identifiant n'y apparaît : une opération préparée reçoit les siens du hub au moment de démarrer, et le client ne voit que les étapes.

**Qui tient un compte admin du hub tient les boîtiers en root.** C'est le modèle, pas un défaut :

- le hub pousse les clés SSH de ses utilisateurs sur les boîtiers ;
- il ouvre le rebond vers eux ;
- le compte `tech` d'un boîtier est root par `sudo`.

Prendre le hub, ou un compte admin, c'est prendre le parc.

Le **site par défaut** est ouvert à tous les techniciens : un boîtier qui y reste est à la portée de chacun d'eux. Rangez chaque boîtier dans le site de son client avant l'envoi.

Protégez donc le hub comme le parc entier :

- second facteur pour tous les comptes (imposé) ;
- peu de comptes admin ;
- hub derrière un proxy TLS, avec `RELAIS_TRUSTED_PROXIES` ;
- système de l'hôte tenu à jour ;
- sauvegardes et clé maîtresse hors du serveur.

## Groupes de droits

Ce qu'un compte peut faire tient à son **groupe de droits** (Réglages › Utilisateurs › Groupes de droits). Un compte a un seul groupe. Les sites qu'il voit se règlent à part, sur sa fiche.

Deux groupes sont livrés :

- **Administrateur** : tous les droits, tous les sites. Il ne se modifie pas. Il reste toujours un compte actif dans ce groupe.
- **Technicien** : les droits de terrain, sauf les clés d'API. Il se modifie.

Créez les vôtres en cochant les droits voulus.

| Terrain | Ce que le droit ouvre |
|---|---|
| Console série et shell du boîtier | onglet Terminal (console, shell), rebond SSH |
| SSH et telnet | SSH et telnet depuis l'onglet Terminal, ajouter une adresse SSH ou telnet à un boîtier (sous second facteur) |
| Onglet Web | onglet Web, vers toute adresse IP que joint le boîtier ; les favoris web du site (export de la fiche, MCP) |
| Lancer un script, préparer une opération | onglet Scripts, opérations |
| Outils réseau et captures | onglet Outils |
| Profil réseau du boîtier | onglet Réseau : créer, activer, retirer un profil du boîtier |
| Fichiers du site | déposer et envoyer les fichiers du site |
| Voir les mots de passe | bouton « Voir » d'un identifiant ou du mot de passe d'un Wi‑Fi de site, l'export des identifiants pour un navigateur, la saisie d'un identifiant dans l'onglet Web (avec le droit de l'onglet Web) |
| Relire ses sessions | Activité › Sessions, les siennes |
| Documenter le site | réseaux, Wi-Fi, équipements et baies d'un site : créer, modifier, retirer ; réserver une adresse ; photos des baies |
| Clés d'API (IA, MCP) | clés d'API du profil et serveur MCP ; avec « Déclarer une adresse SSH », commandes sur les équipements : voir [Clés d'API et serveur MCP](mcp.md). Le groupe Technicien livré ne l'a pas |

| Gestion | Ce que le droit ouvre |
|---|---|
| Relire les sessions de tous | Activité › Sessions, sur les sites du compte |
| Sites et groupes de sites | créer et modifier les sites, les groupes de sites |
| Identifiants | créer, modifier, ranger, retirer les identifiants |
| Adresses déclarées et modèles de profil | retirer une adresse, accepter une clé d'hôte changée, modèles de profil d'un site |
| Boîtiers | ajouter, déplacer, révoquer un boîtier, son Wi‑Fi de gestion |
| Scripts | importer, publier, retirer ; sources et clé de publication |
| Bibliothèque | dossiers et documents |
| Journal d'audit | Activité › Journal |

| Administration | Ce que le droit ouvre |
|---|---|
| Utilisateurs et groupes de droits | comptes, invitations, groupes de droits |
| Réglages du hub | réglages, tunnel, notifications, mises à jour des boîtiers, sauvegardes |

À savoir :

- Les droits de gestion et d'administration portent sur tout le hub. Ils demandent un compte ouvert à **tous les sites** ; la fiche refuse l'autre cas. « Relire les sessions de tous » fait exception : il suit les sites du compte.
- Le droit « Utilisateurs et groupes de droits » porte sur les comptes : son titulaire met un autre compte dans n'importe quel groupe sauf Administrateur, et peut donc encore atteindre tous les autres droits par un compte qu'il crée. Un titulaire qui n'est pas administrateur ne modifie aucun compte administrateur (fiche, désactivation, invitation, second facteur), ne crée ni n'étend aucun groupe de droits avec un droit qu'il n'a pas, et ne se place pas lui-même dans un groupe qui en a un. Réservez-le.
- Seul un administrateur donne le groupe « Administrateur », à un autre compte comme à lui-même. Fixer ou changer le rôle ou le groupe de droits d'un compte redemande le second facteur, et les administrateurs reçoivent la notification « Droits modifiés » (cochée par défaut).
- Un droit retiré vaut dès la requête suivante. Un terminal déjà ouvert reste ouvert jusqu'à sa fermeture.
- Les droits règlent ce que le hub accepte. Un compte reste connu des boîtiers de ses sites par son PIN de la page locale, quel que soit son groupe ; ses clés SSH ne leur parviennent qu'avec le droit « Console série et shell du boîtier », que le rebond SSH exige aussi.
- Le second facteur redemandé avant une action sensible ne dépend pas des droits. Il vaut pendant la durée « Confirmation d'identité » (Réglages › Boîtiers, carte Hub : 15 min par défaut, 30 min, 1 h, 4 h ou Désactivée) ; une session ouverte par passkey ne vaut revalidation que pendant cette durée, ensuite la passkey est redemandée comme tout second facteur.
- « Désactivée » retire le second facteur avant d'afficher un mot de passe, d'ouvrir un terminal et les autres actions sensibles, toujours journalisées ; la sécurité du compte (seconds facteurs, clés SSH et d'API, PIN, comptes et groupes de droits, ce réglage) le demande encore, valable 15 min au moins.
- Chaque création ou modification d'un groupe est écrite au journal, avec ses droits.

## Ce que garde le boîtier

Le boîtier ne garde **aucun mot de passe d'équipement** sur sa carte. Les identifiants du coffre lui arrivent au lancement d'un script, restent en mémoire et dans l'environnement du script le temps de l'exécution, et ne sont jamais écrits. Un identifiant saisi à la main dans le menu SSH ou la page locale suit le même chemin. L'historique local des exécutions garde les paramètres sans secret et les dernières lignes de sortie, masquées.

Ce qu'il garde réellement, dans `/var/lib/relais` (dossier en 0700 du compte `relais`) :

- son **jeton** auprès du hub et sa **clé privée WireGuard** (`agent.json`) ;
- les **vérificateurs de PIN** des techniciens, propres au boîtier, et la clé qui les rend propres à lui (`techniciens.json`, `pin_cle.bin`) ;
- le **mot de passe du Wi‑Fi de gestion**, commun au parc (`reglages.json`), et celui du Wi‑Fi d'installation (`wifi_local.json`) ;
- la **clé privée du certificat** de la page locale (`web/cle.pem`) ;
- les clés de publication de confiance et les clés SSH publiques des techniciens ;
- les fichiers préparés par le hub, et les dépôts TFTP pendant une heure après leur remise ;
- ce que les scripts de rôle `inventaire` ont lu (interfaces, VLAN) ;
- l'**historique local** des 50 dernières exécutions : paramètres sans secret et 200 dernières lignes de sortie (`scripts-historique.json`). Le masquage n'y remplace que les secrets connus du hub, ceux transmis au script (coffre, ou saisie à la main) : une communauté SNMP ou une empreinte de mot de passe que le script affiche en lisant l'équipement y reste en clair.

Le mot de passe du compte `tech` n'est gardé que sous forme d'empreinte, dans `/etc/shadow`.

Les **dossiers d'exécution** (`/var/lib/relais-script/executions`) sont supprimés dès la fin du script, avec ce qu'il y a écrit, par exemple une configuration lue (communautés SNMP, empreintes de mots de passe, clés pré-partagées). Rien n'y attend le hub : un fichier déposé est copié par l'agent avant que le script reprenne la main. Un dossier resté après une coupure en cours d'exécution est supprimé après 24 heures.

Les **fichiers déposés** par les scripts (`relais_deposer`, dans `/var/lib/relais/depots-executions`) sont supprimés dès que le hub les a acceptés. Hub injoignable, ils restent jusqu'à leur remontée, sans limite d'âge : une sauvegarde non remontée n'est jamais perdue. Refusés par le hub, ils restent 24 heures pour le diagnostic sur place. L'agent les purge au démarrage, puis toutes les heures. Les dépôts TFTP des équipements restent une heure au plus après leur remise au hub, 24 heures s'il les a refusés.

## Ce que protège chaque mécanisme

### Clé maîtresse (`RELAIS_MASTER_KEY`)

- Protège les données au repos : base (secrets, identifiants, clé de signature du hub), bibliothèque, enregistrements, scripts, archives de sauvegarde. Un volume ou une archive volés ne se lisent pas sans la clé.
- Ne protège pas un hub en marche, ni un hôte pris : la clé est dans l'environnement du conteneur, ou dans son fichier secret.
- Se change, hub arrêté : [Changer la clé maîtresse](#changer-la-clé-maîtresse).

### Signature hors ligne (`relais-sign`)

- Protège : un hub pris ne fait ni exécuter un script de sa main, ni installer une version de l'agent qu'il aurait fabriquée.
- Ne protège pas ce que le hub fait par conception : pousser une clé SSH et rebondir vers le boîtier en `tech`, lancer un script déjà signé avec ses paramètres, proposer une version déjà signée plus récente.
- Avec la clé sur le hub (défaut), qui tient le hub signe ce qu'il veut. Voir [Signature](signing.md).

### Confiance du boîtier

- Protège : une clé de publication nouvelle n'entre que signée par l'ancienne, ou acceptée sur place. L'aide root de mise à jour garde sa propre copie des clés, qu'un compte `relais` compromis ne modifie pas. Aucune version inférieure n'est installée.
- Ne protège pas la première clé : elle est prise de confiance au premier usage.

### Vérificateur de PIN propre au boîtier

- Protège : le hub n'envoie au boîtier qu'un vérificateur HMAC propre à lui. Une liste `techniciens.json` copiée seule ne permet aucune recherche. Les vérificateurs d'un boîtier ne valent rien sur un autre.
- Ne protège pas un **boîtier volé avec sa carte SD** : elle donne aussi la clé. Le PIN se cherche alors hors ligne, au coût d'argon2id : 19 Mio, 2 passes, environ une seconde par essai sur un Raspberry Pi. 8 chiffres font 10⁸ essais. Un PIN trouvé ouvre le mode technicien sur tous les boîtiers des sites de ce technicien.
- Un agent 0.7 reçoit encore l'empreinte commune au parc, jusqu'à sa mise à jour.

### Limites de connexion (hub)

- par adresse : 5 essais de mot de passe par minute ; 20 essais de second facteur ou de revalidation par minute ;
- par compte, quelle que soit l'adresse : après 5 mauvais mots de passe d'affilée, chaque nouvel échec retient le compte 1 min, puis 2, 4, 8, jusqu'à 15 min au plus. Pendant ce temps, même le bon mot de passe reçoit la réponse d'un mauvais. Une réussite remet le compte à zéro ; une journée sans échec l'oublie ;
- une adresse qui s'est connectée au compte dans les 30 derniers jours n'est pas retenue : sous une attaque venue d'ailleurs, son titulaire entre encore depuis là. Une connexion par passkey ne l'est pas non plus ;
- par compte, second facteur : 5 échecs en 15 min le bloquent 15 min ;
- les compteurs par compte sont gardés en base : redémarrer le hub ne les remet pas à zéro. Ceux par adresse sont en mémoire ;
- une réinitialisation du mot de passe par lien envoyé par mail remet à zéro le compteur de mots de passe du compte : qui a prouvé la boîte mail entre aussitôt.

### Limites d'essais de PIN (boîtier)

Elles freinent la recherche en ligne :

- par identifiant et adresse : blocage après 5 échecs, délai doublé jusqu'à 15 min ;
- par adresse, tous identifiants : blocage après 10 échecs ;
- par identifiant, toutes adresses : ralenti, 1 min au plus entre deux essais comptés, soit environ 65 essais par heure ;
- pour tout le boîtier : ralenti au-delà de 20 échecs par heure ;
- une adresse déjà entrée avec cet identifiant dans les 30 derniers jours garde son propre budget. Sous une attaque ciblée depuis de nombreuses adresses, le technicien y entre sans attendre.

Ce qu'elles ne font pas :

- un technicien sur une adresse nouvelle n'entre pas tant que l'attaque dure, et attend jusqu'à une minute environ après sa fin ;
- qui partage l'adresse connue (même NAT) partage son budget : 5 échecs, puis blocages jusqu'à 15 min. Ces échecs comptent toujours contre l'identifiant ;
- un attaquant qui change d'adresse mène encore environ 65 essais par heure contre un identifiant. Un PIN à 6 chiffres tient des mois, pas des années.

### Wi‑Fi de gestion

- Protège : WPA2, et aucun transfert vers le réseau du client. On n'y joint que le boîtier, en mode client. Le mode technicien demande un PIN, le SSH une clé.
- Ne protège pas d'un boîtier volé : le Wi‑Fi est **commun au parc**. Qui lit sa phrase sur la carte rejoint le Wi‑Fi de gestion de tous les boîtiers.

### Masquage des secrets

- Rattrape l'erreur d'un script honnête.
- N'arrête pas un script signé qui veut faire sortir un secret.

### Export des mots de passe pour un navigateur

Seule sortie groupée des mots de passe d'un site hors du hub, sous forme de fichier ([Identifiants du site](box-usage.md#identifiants-du-site)).

- À quelles conditions : le droit « Voir les mots de passe », un site que le compte voit, l'élévation, un POST depuis la page du hub. Seulement les identifiants que le compte peut révéler un par un, et seulement les paires utilisateur/mot de passe.
- Protège : le fichier est construit en mémoire pour le seul téléchargement (`Content-Disposition: attachment`, `Cache-Control: no-store`), jamais écrit sur disque ni dans les journaux du hub. Une ligne au journal par export, sans aucune valeur. Aucun outil MCP ni aucune clé d'API n'y accède : une IA ne lit jamais un mot de passe.
- Ne protège pas : une fois téléchargé, le fichier garde les mots de passe en clair sur l'ordinateur du technicien, jusqu'à ce qu'il le supprime. Un tableur qui l'ouvre peut exécuter une valeur qui commence comme une formule : les valeurs sont écrites octet pour octet, pour l'import d'un navigateur.

### Saisie d'un identifiant dans l'onglet Web

Le menu « Identifiants » de l'onglet Web tape un identifiant du coffre, du site du boîtier, dans la page affichée à l'écran, sans que le technicien le voie.

- À quelles conditions : le droit « Voir les mots de passe » (`identifiants.voir`) et le droit de l'onglet Web, un site que le compte voit, l'élévation, un écran ouvert par ce compte depuis cet onglet sur ce boîtier, toujours sur ce site. Sans « Voir les mots de passe », rien n'est envoyé à l'écran, quelle que soit la page.
- Toute adresse : la cible est l'adresse que l'onglet Web a atteinte, privée ou publique, déclarée sur le boîtier ou non. C'est une décision : l'onglet Web atteint toute adresse, et la saisie le suit. Ouvrir une connexion SSH ou lancer un script avec un identifiant garde sa propre règle (adresse déclarée).
- La cible exacte est nommée deux fois : la boîte de confirmation montre l'origine de la page en entier (schéma, hôte, port ; le schéma d'une page `http://` ressort), et la ligne du journal, écrite avant toute saisie, porte le compte, l'identifiant, le site, cette origine et le boîtier, jamais la valeur. Le hub ne tape que tant que la page est encore de cette origine.
- Ne protège pas : un technicien qui a « Voir les mots de passe » peut taper un identifiant dans une page de son choix, publique comprise, comme il pourrait le lire avec le bouton « Voir » et le taper à la main. La page peut afficher ou envoyer ce qu'elle reçoit.

### Commandes par MCP

- Protège : une ligne en lecture seule passe seule ; tout le reste attend une personne dans le hub, sauf si le propriétaire de la clé a activé le mode Go, sous second facteur et pour 24 heures au plus. Redémarrage et changements de démarrage, effacement, remplacement de la configuration ou écrasement de la configuration sauvegardée, transferts vers ou depuis le réseau, sorties qui impriment des secrets (une IA ne lit jamais un secret), le port de switch du boîtier lui-même, une commande programmée (EEM, kron, alias, tclsh…), une connexion sans plateforme, la syntaxe shell sous Linux et toute commande Linux hors de la liste blanche d'inspection attendent toujours une personne. La plateforme et l'identifiant sont ceux qu'une personne a fixés sur la connexion déclarée, sous second facteur ; une IA qui modifie la fiche de l'équipement ne change ni l'un ni l'autre. Qui approuve voit les lignes nettoyées, et le texte exact sous second facteur. Une clé d'hôte n'est jamais acceptée au premier contact par une IA. Aucune ligne n'est envoyée comme réponse à une question ; une question qui demande un mot de passe, un secret, une clé, un login ou un nom d'utilisateur ne reçoit jamais de réponse. Voir [Commandes sur les équipements](mcp.md#commandes-sur-les-équipements).
- Ne protège pas : la liste toujours humaine est bâtie à partir de commandes connues sur des plateformes connues et ne peut pas être prouvée complète ; le mode Go passe sans personne les comptes et l'AAA, les lignes vty, les communautés SNMP en écriture, les serveurs HTTP/SCP de l'équipement, les changements de routage et de spanning-tree, l'adresse de management et la suppression d'un VLAN. Ne l'activez que pour un assistant et une session de confiance, pour une durée limitée. Le classement lit la ligne telle que tapée, pas ce que l'équipement en fait ; un chemin Linux n'est pas résolu (un lien symbolique peut mener ailleurs). Sous Linux, il protège d'une erreur honnête et n'est pas une frontière de sécurité : donnez à l'IA un compte qui n'a que les droits nécessaires. Le nettoyage des sorties laisse passer une syntaxe inconnue ou un secret encodé ; il connaît les valeurs actuelles des identifiants du périmètre du boîtier, pas leurs anciennes valeurs. Les enregistrements de session sont bruts, comme pour une personne.

## Ports exposés

**Hub** :

| Port | Ouvert à | Usage |
|---|---|---|
| `443/tcp` (proxy) | Internet | interface web, `/api/v1/pairing`, lien de secours `/agent/v1` |
| `51820/udp` | Internet | tunnel WireGuard, servi par le processus du hub |
| `2222/tcp` | Internet | rebond SSH : il ne relaie que vers le SSH d'un boîtier visible |
| `8470/tcp` | le proxy seulement | interface web du conteneur |
| `8444/tcp` | jamais publié | agents, dans le tunnel ; le hub vérifie que l'adresse source est celle du boîtier |

**Boîtier** : pare-feu `inet relais`, politique `drop`, **aucun transfert** entre interfaces.

| Arrivée | Ouvert |
|---|---|
| Wi‑Fi de gestion (`wlan0`) | tout (page locale, SSH) |
| réseau du client, depuis une adresse privée | ping, SSH (22), TFTP (69/udp), HTTP des fichiers (8069), page locale (80→443) si le réglage l'ouvre |
| réseau du client, depuis une adresse publique | rien |
| tunnel (`relais0`) | SSH (22) seulement |

Le boîtier **sort** vers :

- le hub : UDP du tunnel, HTTPS de secours ;
- les dépôts APT : mises à jour de sécurité Debian, appliquées seules, et paquet `relais-agent` ;
- DNS et NTP.

## Ce que l'agent relaie chez le client

- les **consoles série** branchées sur lui ;
- des flux TCP demandés par le hub, vers une adresse IP littérale, privée ou publique, son routage décidant où elle va (depuis l'agent 1.7.0 ; avant, adresses privées seulement) : son propre SSH pour le rebond, les adresses SSH déclarées, les pages de l'écran web rendu par le hub. Jamais ses propres adresses, ses tunnels, la boucle locale, le lien-local (`169.254.0.0/16`, `fe80::/10`), le multicast ni la diffusion ;
- l'**écran web** : un Chromium du boîtier ouvert sur une page à une adresse IP saisie par un compte qui a le droit de l'onglet Web. Il tourne sous un compte à part (`relais-web`), sans accès à l'état de l'agent ni au tunnel, et ne joint que des adresses IP littérales : un filtre local refuse les noms, le boîtier lui-même, ses tunnels, la boucle locale et le lien-local. Son profil est jeté à la fermeture : aucun mot de passe saisi ne reste sur la carte. Seul son écran remonte au hub ; votre navigateur ne charge rien de l'équipement ;
- les **scripts** signés, qui joignent le réseau du client depuis le boîtier ;
- les **outils** (ping, traceroute, DNS, scan d'un /22 au plus, capture), bornés en durée et en taille, sur les réseaux du boîtier ;
- les **fichiers** préparés par le hub, servis en lecture en TFTP et HTTP. Le TFTP n'accepte une écriture que pendant une action qui l'attend, de l'équipement visé.

Il n'ouvre jamais le réseau du client vers l'extérieur : pas de routage, pas de transfert SSH (`-L`, `-R`, `-D`) pour `tech`, et le Wi‑Fi de gestion ne sort que vers internet (adresses publiques, traduites derrière le boîtier), jamais vers les adresses privées du client ni les tunnels.

Avec `relais-screen` à côté du hub ([écran web côté hub](../web-screen-hub.md), en anglais), l'écran web est rendu là plutôt que sur le boîtier : un Chromium par session, sous son propre compte, dans un conteneur sans aucun réseau, son bac à sable actif. Sa seule sortie est le hub, qui porte chacune de ses requêtes vers le boîtier de la session, et vers aucun autre, par un flux TCP vers une adresse IP littérale ; les noms ne sont pas résolus. Ses outils de développement, ses propres pages, les sources des pages et les fichiers locaux sont bloqués, comme les sélecteurs de fichiers, les téléchargements, l'impression et les fenêtres de navigation privée ; toute fenêtre d'outils de développement ou page du navigateur ouverte par un raccourci est fermée. Son profil est neuf à chaque session et jeté à la fin, son gestionnaire de mots de passe et son remplissage automatique désactivés : aucun mot de passe saisi ne reste. relais-screen pilote chaque navigateur par son canal DevTools, que lui seul détient, pour la barre d'adresse et les identifiants que le hub saisit : un identifiant va du coffre à relais-screen puis dans la page, seulement tant que la page est de l'origine confirmée par le technicien, jamais vers le navigateur du technicien ; une page qui l'affiche l'affiche à l'écran. Le boîtier ne fait alors que relayer du TCP.

## Agent lite sur un hôte partagé

L'agent lite ([Installer l'agent lite](lite-install.md)) tourne sur un serveur qui a un autre rôle. La sûreté de l'hôte ne dépend pas du hub : l'agent et son paquet la garantissent, même face à un hub compromis.

- **Trois verrous.** L'unité lance `relais-agent lite`, qui ne construit que le lien au hub, les flux shell et tcp, les outils et les voisins ; `/etc/relais/installation.json` dit `"mode": "lite"`, et le service complet refuse de démarrer sur un tel hôte ; `install.sh` s'arrête avant toute étape sur un hôte qui a `relais-agent-lite` ou ce fichier.
- **Rien pour changer l'hôte.** Le paquet ne contient ni aide root, ni règle sudo, ni règle polkit, ni configuration SSH ou APT, ni règle udev, ni module du noyau, ni mise à jour automatique. L'agent tourne sous `relais` avec `CAP_NET_RAW` au plus : aucun changement de route, d'interface, de pare-feu, de nom d'hôte ou d'horloge n'est possible, le noyau le refuse.
- **Ordres refusés.** Réglages, profils réseau, techniciens, clés SSH, fichiers à servir, scripts, opérations et mises à jour de l'agent reçoivent une erreur ; une configuration de tunnel est acquittée et ignorée. Les flux console et le rebond SSH vers le sshd de l'hôte sont refusés.
- **Paquets ajoutés.** Le script d'installation installe les outils réseau absents (`nmap`, `tshark`, `traceroute`, `iputils-ping`) par apt, sans paquets recommandés et sans `dumpcap` setuid ; `--no-tools` ne fait que les lister. La désinstallation les laisse.
- **Aucun port en écoute.** Ni TFTP, ni HTTP de fichiers, ni page locale : seulement des sockets Unix.
- **Services et données de l'hôte hors de portée.** Le hub peut joindre les services de l'hôte par ses adresses LAN, sur tout port, jamais par la boucle locale ni par les tunnels. L'agent et le shell ne joignent pas la boucle locale (le MongoDB d'un contrôleur UniFi, souvent sans mot de passe), sauf le résolveur de systemd, et ne voient pas les dossiers de données du contrôleur, de MongoDB ni des conteneurs. Le shell tourne sous `relais-shell`, sans aucune capacité, sans sudo, avec `/var/lib`, `/var/log`, `/srv` et `/opt` remplacés par des dossiers vides.
- **Jamais aux dépens de l'hôte.** Plafonds de mémoire, de processeur et de tâches, priorité d'E/S la plus basse, première victime en cas de manque de mémoire ; une boucle de plantages s'arrête après cinq redémarrages en dix minutes.

Ce qu'un hub compromis obtient encore sur un hôte lite : un shell sans privilège, des connexions TCP vers les adresses que l'hôte route (publiques comprises depuis l'agent 1.7.0) et vers les services de l'hôte par ses adresses LAN, et les outils réseau, captures du trafic de l'hôte comprises tant que `CAP_NET_RAW` est accordé.

## Secrets à garder hors du serveur

- la **clé maîtresse**, dans un coffre de mots de passe : sans elle, rien ne se relit ni ne se restaure ;
- les **archives de sauvegarde**, copiées ailleurs, et la phrase de passe des archives scellées ;
- `.env`, `docker-compose.yml` et la configuration du proxy inverse et du TLS : une restauration demande la même adresse publique, sinon les passkeys ne fonctionnent plus ;
- les **codes de secours** du second facteur des admins ;
- la **clé hors ligne** `key.relais` et sa phrase, si vous l'utilisez ;
- le mot de passe de `tech` et le Wi‑Fi d'installation, affichés une fois par `install.sh`.

## Changer la clé maîtresse

`relais-hub rotate-key`, hub arrêté, rescelle tout sous une nouvelle clé maîtresse.

Ce que scelle la clé maîtresse. Chaque valeur secrète et chaque fichier gardé est scellé par sa propre clé AES-256-GCM, elle-même emballée par la clé maîtresse dans un en-tête de 79 octets. Un changement de clé ne réécrit que cet en-tête :

- dans la base : le témoin de clé ; les réglages scellés (mot de passe SMTP, clé privée WireGuard du tunnel, clé d'hôte SSH du rebond et les autres réglages secrets) ; les identifiants des sites et leur historique ; les secrets TOTP ; les vérificateurs de PIN des techniciens et la clé de PIN de chaque boîtier ; les adresses et secrets des webhooks ; les secrets des sources de la bibliothèque ; les notifications en attente ; les demandes de commandes par MCP et leurs sorties ; les résultats des outils ;
- dans le dossier de données : bibliothèque, enregistrements de console, dépôts des boîtiers, sorties de scripts, captures, photos de baies, paquets de l'agent, scripts importés et sources.

La clé de publication du hub est scellée par une clé dérivée de la clé maîtresse : elle est rescellée elle aussi. Restent en clair : les sources extraites et la liste des constructeurs. Les archives de sauvegarde portent les données telles qu'elles étaient, sous la clé du jour.

Marche à suivre :

```sh
docker compose run --rm relais-hub genkey > relais_master_key.new
sudo chown 10001 relais_master_key.new && sudo chmod 600 relais_master_key.new
docker compose exec relais-hub relais-hub backup
docker compose stop relais-hub
docker compose run --rm -v "$PWD/relais_master_key.new:/run/relais_master_key.new:ro" \
  -e RELAIS_NEW_MASTER_KEY_FILE=/run/relais_master_key.new relais-hub rotate-key
```

La clé actuelle se lit comme d'habitude (`RELAIS_MASTER_KEY` ou `RELAIS_MASTER_KEY_FILE`), la nouvelle dans `RELAIS_NEW_MASTER_KEY_FILE` ou `RELAIS_NEW_MASTER_KEY`, jamais sur la ligne de commande. Mettez ensuite la nouvelle clé à la place de l'ancienne (fichier secret ou `.env`), `docker compose up -d`, et faites une sauvegarde.

- La commande refuse tant que le hub tourne, et quand la clé actuelle n'ouvre pas la base.
- Elle travaille sur une copie du dossier de données, puis la relit avec la nouvelle clé : il faut autant de place libre que de données. Ensuite seulement, les données actuelles passent dans `avant-rotation-<date>`, dans le dossier de données, jamais supprimé.
- Interrompue en route, elle laisse un marqueur : le hub, les outils en ligne de commande et les restaurations refusent de démarrer. Relancez la même commande, avec les mêmes clés : elle termine.
- Elle affiche ce qu'elle a rescellé, et les objets repris tels quels : déjà illisibles avant, ou scellés par une autre clé. Jamais une clé, jamais une valeur.
- Les valeurs elles-mêmes ne changent pas. Si l'ancienne clé a fui avec une copie des données, changez les secrets à leur source : [Un hub compromis](#un-hub-compromis).
- Les archives faites avant le changement demandent toujours l'ancienne clé : une restauration sous la nouvelle les refuse. Gardez l'ancienne clé tant que vous les gardez. Pour en restaurer une : ancienne clé remise en place, restauration, puis `rotate-key` de nouveau.
- Une fois le hub reparti avec la nouvelle clé, `avant-rotation-<date>` ne se lit qu'avec l'ancienne. Supprimez-le quand vous n'en avez plus besoin.

## Un boîtier volé

1. Révoquez-le : fiche du boîtier, carte Administration, « Révoquer ». Son jeton et son pair WireGuard tombent aussitôt.
2. Faites changer leur PIN aux techniciens des sites qu'il servait (Mon compte › Accès terrain).
3. Tirez un nouveau mot de passe du Wi‑Fi de gestion (Réglages › Boîtiers) et réimprimez les étiquettes.
4. Considérez comme lu ce que sa carte gardait ([Ce que garde le boîtier](#ce-que-garde-le-boîtier)). En particulier les configurations lues par des scripts : changez les communautés SNMP et les secrets qu'elles contiennent.

## Un compte compromis

Mon compte › Sécurité liste les sessions ouvertes du compte (ouverture, adresse, navigateur) et en ferme une, ou toutes les autres. Une session prend fin après 2 heures sans activité (un terminal ou un écran ouvert compte comme activité), 12 heures au plus. Ses terminaux et écrans web prennent fin avec elle : aussitôt quand elle est fermée là ou par une déconnexion, en moins d'une minute quand elle finit autrement.

Chaque ligne du journal d'audit est aussi écrite sur la sortie standard du hub, en une ligne JSON (`RELAIS_AUDIT_STDOUT`, active par défaut). Envoyez-la à un collecteur de journaux hors du hub : ce qui est déjà parti reste, même si le hub est pris plus tard.

1. Désactivez-le (Réglages › Utilisateurs, « Désactiver »). Ses sessions, terminaux et rebonds se ferment ; ses clés SSH, ses clés d'API et son jeton de configuration SSH sont révoqués. Ses clés SSH quittent les boîtiers en moins d'une minute.
2. Réinitialisez son second facteur et son mot de passe avant de le réactiver. La réactivation ne rend pas ses clés : elles restent affichées « Révoquée » dans son profil, et leur titulaire les ajoute de nouveau.

Une réinitialisation du mot de passe par lien envoyé par mail et une réinitialisation du second facteur révoquent aussi les clés SSH, les clés d'API et le jeton de configuration SSH du compte.
3. Relisez Activité › Journal et Sessions. Chaque affichage d'un identifiant y est noté (« Révèle l'identifiant », avec l'identifiant et le site), et chaque export pour un navigateur (« Exporte les mots de passe pour un navigateur », avec le site). Changez les valeurs de ceux que ce compte a révélés ou exportés.
   Les connexions par mot de passe, les connexions refusées et les revalidations du second facteur y sont notées avec l'adresse du client ; de même les jetons de boîtier et codes d'appairage refusés, les appels d'API refusés et les clés refusées par le rebond SSH. Une tentative refusée est notée au plus une fois par adresse et par minute, 60 par minute en tout : un flot de requêtes ne remplit pas la base.
4. Un compte **admin** compromis vaut un hub compromis :
   - vérifiez les clés SSH, les adresses SSH déclarées, les scripts publiés et la clé de publication ;
   - changez les identifiants du coffre exposés ;
   - si l'hôte lui-même a pu être lu, la clé maîtresse l'est aussi, et donc toutes les données : voir [Un hub compromis](#un-hub-compromis).

## Un hub compromis

Qui a tenu l'hôte, ou un compte admin, a pu lire la clé maîtresse et tous les secrets, et agir avec les droits du hub. Dans cet ordre :

1. **Gardez les traces** avant de rien changer : `docker compose logs relais-hub`, ce que votre collecteur de journaux a reçu de la sortie d'audit, une sauvegarde (`relais-hub backup`) gardée hors ligne.
2. **L'hôte.** Si le serveur lui-même a été atteint, installez-en un neuf et restaurez-y une sauvegarde ([Restaurer](hub-install.md#7-restaurer)), en choisissant une archive d'avant l'intrusion si vous pouvez la dater.
3. **La clé maîtresse** : `relais-hub rotate-key` ([Changer la clé maîtresse](#changer-la-clé-maîtresse)). Elle rend inutile une copie volée du volume ou des archives à venir ; elle ne change pas les secrets que garde le hub, qui suivent.
4. **Les comptes.** Aucun bouton ne ferme toutes les sessions d'un coup. Pour chaque compte : désactivez-le puis réactivez-le (Réglages › Utilisateurs), ce qui ferme ses sessions, terminaux et rebonds et révoque ses clés SSH, ses clés d'API et son jeton de configuration SSH ; réinitialisez son second facteur (Réglages › Utilisateurs, ou `relais-hub reset-2fa <email>`) ; faites choisir à son titulaire un nouveau mot de passe, réenrôler un facteur et tirer de nouveaux codes de secours. Vérifiez qu'aucun compte n'a été ajouté.
5. **Clés d'API** et **clés SSH** : leurs titulaires en créent de nouvelles (Mon compte) ; vérifiez les adresses SSH déclarées.
6. **Les boîtiers.** Révoquez chaque boîtier (page de l'appareil, « Révoquer »), puis réappairez-le avec un nouveau code ([Réappairer](box-install.md#mettre-à-jour-réappairer-retirer)) : son jeton et son pair de tunnel tombent, il reçoit un nouveau jeton. Tirez un nouveau mot de passe du Wi‑Fi de gestion (Réglages › Boîtiers) et réimprimez les étiquettes.
7. **La clé de publication.** Avec la clé sur le hub, l'intrus a pu signer des scripts et des paquets de l'agent. Passez à une clé hors ligne ([Signature](signing.md)) ; relisez les scripts publiés. Les boîtiers prennent une nouvelle clé signée par la précédente, ou acceptée sur place.
8. **Les secrets des webhooks** (Réglages › Notifications, chaque webhook), le **mot de passe SMTP** et les **secrets des sources de la bibliothèque** : changez-les d'abord au service, puis dans le hub.
9. **Les identifiants gardés** : changez sur les équipements chaque mot de passe, clé et communauté que gardait le hub, puis dans le hub. Un intrus sur l'hôte les a tous lus, pas seulement ceux que le journal montre révélés.

La clé WireGuard du hub et la clé d'hôte SSH du rebond gardent leur valeur : aucune commande ne les régénère dans cette version. L'étape 3 les rescelle ; qui les a lues peut encore se faire passer pour le hub auprès d'un boîtier dont il intercepte le trafic, ou pour le rebond auprès d'un technicien.

Pour vérifier : le journal d'audit montre « Change la clé maîtresse », les comptes désactivés et réactivés, les facteurs réinitialisés ; chaque boîtier revient en ligne après son réappairage ; chaque webhook répond à son test (« Envoyer un test ») ; `docker compose logs relais-hub` montre le démarrage sans erreur.

Ce qui ne se rattrape pas : ce qui a été lu (identifiants, enregistrements, bibliothèque, configurations) reste connu tant qu'il n'est pas changé à sa source ; les commandes, scripts et transferts lancés sur les boîtiers pendant l'intrusion ont eu lieu ; ce que la clé de publication a signé reste valable sur les boîtiers tant qu'elle n'est pas remplacée ; les archives et les dossiers `avant-rotation-` restent lisibles avec l'ancienne clé.

## Signaler une faille

Pas d'issue publique. Passez par l'onglet **Security** du dépôt GitHub, « Report a vulnerability », avec :

- le composant : hub ou agent ;
- la version : `relais-hub version`, `relais-agent version` ;
- les étapes et l'effet observé.

Voir [`SECURITY.md`](../../SECURITY.md). Seules les dernières versions `hub-X.Y.Z` et `agent-X.Y.Z` reçoivent les correctifs.
