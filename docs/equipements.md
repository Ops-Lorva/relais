# Équipements, configurations et opérations préparées

Guide de l'admin et du technicien sur le hub (jalon 6). Les scripts qui lisent les équipements et leur format sont décrits dans [`scripts.md`](scripts.md) ; ce que voit le client sur le boîtier, dans [`boitier.md`](boitier.md), « Opération préparée » ; les messages entre le hub et le boîtier, dans [`protocole-agent.md`](protocole-agent.md), § 17.

Droits, en résumé :

| Action | Qui |
|---|---|
| Voir les équipements, configurations masquées, stockage, opérations | quiconque voit le site |
| Ajouter un équipement à la main, retirer un candidat | admin, ou technicien du site ; sous élévation, journalisé |
| « Relire » l'inventaire | admin, ou technicien du site ; journalisé |
| Afficher les secrets, télécharger en clair | admin, ou technicien du site ; sous élévation, journalisé |
| Classer une configuration | admin, ou technicien du site ; journalisé |
| Relire le stockage | admin, ou technicien du site |
| Supprimer sur l'équipement | admin, ou technicien du site ; sous élévation, case d'accord, journalisé |
| Préparer une opération | admin, ou technicien du site ; sous élévation, journalisé |
| Annuler une opération | admin, ou technicien du site ; journalisé |

« Technicien du site » : un compte `technicien` qui a accès à tous les sites ou à ce site nommément. Un boîtier ou un équipement sans site : admin seulement.

## Équipements

Un équipement est connu par son **numéro de série** : une série, une entrée, quel que soit son nom ou son adresse. Il est lu par les scripts qui portent le rôle `inventaire` (ligne `@equipement`) et suit le boîtier et le site de la dernière exécution qui l'a lu.

**Liste du site** (fiche du site, « Équipements », `/sites/<id>/equipment`) :

- les équipements lus : nom, modèle, version, série, connexions, dernière lecture ;
- **À identifier** : les hôtes découverts mais pas encore lus. Hôtes du dernier scan du boîtier avec SSH ou telnet ouvert (fabricant par l'adresse MAC, bannière), voisins CDP/LLDP, et ajouts à la main. « Retirer » les enlève de la liste (et retire la déclaration d'un ajout à la main) : mêmes droits que l'ajout, admin ou technicien du site, sous revalidation, journalisé ; le bouton n'apparaît qu'à eux ;
- **Ajouter** : une adresse IPv4 privée (10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16) et un nom libre. L'adresse est alors **déclarée** (voir plus bas) jusqu'à son retrait : un identifiant du coffre peut partir vers elle. Réservé à l'admin et aux techniciens du site, sous revalidation (second facteur), journalisé ; le formulaire n'apparaît qu'à eux. Tout le reste est refusé : adresse publique, loopback, link-local, multicast, non spécifiée, IPv6, et nom d'hôte (un nom se résout là où le veut celui qui tient le DNS).

**Fiche d'un équipement** (`/equipment/<id>`) :

- série, modèle, version, plateforme, ROMMON, mode (`install` ou `bundle`), site, boîtier, dernière lecture ;
- **Connexions** : ports console et adresses par lesquels il a été joint ou lu, avec leur source (console, lue par un script, ajoutée à la main) et le badge « déclarée » ;
- **VLAN**, **Voisins**, **Interfaces** : la dernière lecture, avec son heure ;
- **Exécutions** : les 20 dernières qui l'ont lu ;
- **Stockage** (voir plus bas) et **Relire** : lance tout de suite le script d'inventaire publié vers son boîtier et mène à son suivi. Refusé si le boîtier est hors ligne ou occupé (exécution, session au clavier, opération préparée), ou sans script d'inventaire publié.

Le hub relit aussi de lui-même : à la première réponse d'une console sans équipement connu, après chaque exécution sur l'équipement, et toutes les 15 min sur une console libre (voir [`scripts.md`](scripts.md), « Rôles »).

**Connexion déclarée.** Un identifiant du coffre ne part que vers une connexion déclarée : un port console du boîtier, ou une adresse déclarée. Une adresse n'est déclarée que si elle est ajoutée à la main sur la liste du site. Une exécution sur une connexion déclarée ne déclare qu'elle-même : l'adresse de gestion lue en console est gardée sur la fiche, pour information, sans être déclarée (l'équipement écrit lui-même ses lignes `@` ; compromis, il attirerait sinon le coffre vers une adresse de son choix).

La découverte ne déclare rien : scan, CDP, LLDP, adresse lue par un script, même en console, candidat. Vers une telle adresse, le technicien saisit l'identifiant à la main au lancement. L'admin garde le choix du coffre en saisie libre au lancement d'un script, mais pas pour une relecture, automatique ou demandée par un humain (« Relire », « Supprimer » du stockage) : celle-ci emporte l'identifiant de la relecture automatique vers une connexion déclarée, aucun sinon. Une relecture n'emporte jamais un identifiant `global` (voir [`scripts.md`](scripts.md), « Rôles »).

Dans les formulaires de lancement, la liste « Connexion » propose les ports console du boîtier, puis les équipements du site joignables en SSH ou telnet, puis les candidats « à identifier ».

## Configurations

Une configuration arrive de deux façons :

- un script la dépose avec `relais_deposer --type running|startup|autre` (rôle `sauvegarde-config`) : elle est rattachée à l'équipement joint par la connexion de l'exécution ; `running` et `startup` ne sont jamais copiées dans la bibliothèque, qui les servirait en clair sans élévation ;
- un équipement l'écrit en TFTP sur le boîtier (`copy running-config tftp://…`) : le boîtier la remonte au hub, qui la rattache à l'unique équipement du site du boîtier dont le `hostname` figure dans le fichier.

Sinon, elle est **à classer**. Une configuration identique à la précédente du même équipement et du même type ne crée pas de nouvelle version : seule la date « Revue » avance. Les configurations sont chiffrées au repos.

Pages (`/configs`) :

- **Configurations** : les versions à classer, puis les plus récentes ;
- **historique d'un équipement** (`/configs?equipment=<id>`) : ses versions, type (Running, Startup, Autre ; badge TFTP pour un dépôt TFTP), reçue le, revue, site, taille ;
- **une version** : le texte, secrets masqués ; « Comparer à la précédente », « Télécharger (masquée) » ;
- **Comparer** : deux versions, ligne à ligne, toujours après masquage. Deux versions qui ne diffèrent que par un secret donnent « Aucune différence hors secrets ».
- **Classer** : rattache une version à classer à un équipement de son site.

Une version se voit si l'on voit son site (celui de la réception).

**Secrets masqués.** À l'affichage, dans la comparaison et dans le téléchargement masqué, la valeur qui suit un de ces mots-clés IOS devient `●●●●` : `password`, `secret`, `key`, `key-string`, `authentication-key`, `md5`, `sha`, `community`, `pre-shared-key`, `snmp-server user … auth/priv`, `snmp-server host … community`. Le type de chiffrement qui précède la valeur (0, 5, 6, 7, 8, 9) reste visible. Dans le doute, le hub masque.

**Afficher les secrets.** « Afficher les secrets » et « Télécharger en clair » demandent la revalidation (second facteur), et sont réservés à l'admin et aux techniciens du site de la version ; une version sans site, à l'admin. La page affiche alors « Secrets affichés ». Chaque affichage et chaque téléchargement en clair est inscrit au journal : équipement (ou fichier à classer) et numéro de version, jamais le contenu. Le fichier `running` ou `startup` déposé, téléchargé depuis la page de l'exécution qui l'a produit, suit la même règle : revalidation, droit (admin, ou technicien du site de l'exécution), même inscription au journal.

## Stockage

La page **Stockage** d'un équipement (`/equipment/<id>/storage`) montre la dernière lecture du script `inventaire-stockage` : chaque système de fichiers (libre, total), puis les fichiers en service, inactifs et autres.

- **Relire** : relance la lecture, au nom de l'utilisateur.
- **Supprimer** : cocher des fichiers **inactifs** de la dernière lecture, cocher « Je confirme la suppression de ces fichiers sur l'équipement », puis revalider. Le script reçoit les fichiers dans son paramètre `supprimer`, les supprime puis relit le stockage. Jamais un fichier en service ni « autre ». Journalisé.

Les deux sont refusés pendant une opération préparée en cours sur le boîtier. Vers la console déclarée de l'équipement, ils emportent l'identifiant du coffre de la relecture automatique ; vers une connexion non déclarée, aucun.

**Ça rentre.** Sur la fiche d'un fichier de la bibliothèque, pour chaque boîtier en ligne et chaque équipement lu qui lui est rattaché ou branché sur un de ses ports console, le hub dit si le fichier rentre, d'après la dernière lecture du stockage :

| Affiché | Sens |
|---|---|
| Rentre | le système de fichiers le plus libre a la place |
| Stockage non lu | aucune lecture : le script vérifiera |
| Manque *taille*, supprimer : *fichiers* | il manque cette place ; supprimer ces fichiers inactifs suffirait (les plus gros d'abord) |
| Manque *taille* | même les fichiers inactifs ne suffisent pas |

## Opérations préparées

Une opération préparée laisse le client lancer d'un bouton, sur la page web locale du boîtier, un script entièrement réglé par un technicien : typiquement une mise à jour IOS. Le client ne choisit rien.

**Préparer** (`/operations`, « Préparer ») :

1. le boîtier (ceux où l'on a le droit de préparer) ;
2. la connexion, parmi les connexions déclarées du boîtier ; l'équipement lu sur cette connexion s'affiche ;
3. le script, parmi les scripts `public: client` publiés vers ce boîtier ;
4. le fichier, de la bibliothèque ou du dossier du site du boîtier. Une image système (type « Image système », ou fichier qui porte une liste de compatibilité) n'est proposée que si elle est compatible avec l'équipement lu ;
5. l'identifiant, parmi ceux du coffre de la portée du boîtier (port, boîtier, site, global), aucun par défaut ;
6. la validité : 1, 3 ou 7 jours ;
7. le titre montré au client (par défaut : nom du script et de l'équipement) ;
8. « Libérer la flash si besoin (fichiers inactifs seulement) ».

« Envoyer au boîtier » demande la revalidation. Le hub vérifie alors :

- une image exige un équipement lu sur la connexion (« relisez-le avant de préparer ») ;
- compatibilité : si l'image porte une liste de modèles et que le modèle lu est connu, il doit y figurer (une entrée finie par `*` vaut pour tous les modèles qui commencent ainsi) ; sinon le nom de l'image doit commencer par la plateforme lue. Sans l'un ni l'autre, refus ;
- place : d'après la dernière lecture du stockage. Si l'image ne rentre qu'en libérant des fichiers inactifs, la case doit être cochée ; si même eux ne suffisent pas, refus. Stockage jamais lu : le script vérifie sur place ;
- l'identifiant est de la portée du boîtier.

L'opération part au boîtier, sans aucun secret, s'il est en ligne, sinon à sa connexion. Le boîtier télécharge et vérifie l'image, qu'il sert jusqu'à l'échéance de l'opération. L'identifiant ne quitte le hub qu'au moment où le client appuie sur « Démarrer ».

**Suivre** (`/operations/<id>`) : boîtier, connexion, équipement, script, fichier (prêt sur le boîtier ou en préparation), identifiant, accord flash, préparée par, envoyée, lancée, terminée, et le lien vers l'exécution. États : Préparée, Sur le boîtier, En cours, Terminée, Échec, Annulée, Expirée.

**Annuler** : tant qu'elle n'est pas lancée. Le boîtier la retire, à sa prochaine connexion s'il est hors ligne. Une opération lancée ne s'annule pas : l'exécution s'annule depuis sa page.

**Pendant l'opération**, le boîtier n'accepte aucune autre action du client et le hub ne lance aucune relecture automatique sur ce boîtier (une opération en attente les bloque aussi). Le hub publie `operation.terminee` ou `operation.echec` à la fin, et `equipement.non_revenu` si le script signale qu'un équipement n'est pas revenu (ligne `@alerte`), aux utilisateurs du site qui ont choisi ces événements.
