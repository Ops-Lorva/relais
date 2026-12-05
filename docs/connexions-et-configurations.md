# Connexions, configurations et opérations préparées

Guide de l'admin et du technicien sur le hub, depuis la 0.7.0. Le hub est un point d'accès : il ne tient **aucun inventaire** du matériel du client. Il connaît les connexions d'un boîtier (ses consoles et les adresses SSH qu'on lui a déclarées), le nom d'hôte lu sur l'invite de l'équipement branché, et les configurations sauvegardées, rangées en fichiers dans le dossier du site.

Le format des scripts est décrit dans [`scripts.md`](scripts.md) ; le boîtier, le terminal SSH et ce que voit le client, dans [`boitier.md`](boitier.md) ; les messages entre le hub et le boîtier, dans [`protocole-agent.md`](protocole-agent.md), § 17 et 18.

Droits, en résumé :

| Action | Qui |
|---|---|
| Voir les connexions d'un boîtier, ouvrir une console | quiconque voit le site du boîtier |
| Renommer une connexion, revenir au nom lu | admin, ou technicien du site ; journalisé |
| Déclarer ou retirer une adresse SSH | admin seulement, sous élévation, journalisé (un secret du coffre peut partir vers une adresse déclarée) ; le technicien utilise les adresses déclarées |
| Ouvrir le shell du boîtier ou un terminal SSH | admin, ou technicien du site ; sous élévation, journalisé |
| Accepter une nouvelle clé d'hôte SSH | admin seulement ; sous élévation, journalisé |
| Télécharger une configuration, l'envoyer vers un boîtier | admin, ou technicien du site ; sous élévation, journalisé |
| Préparer ou annuler une opération | admin, ou technicien du site ; préparation sous élévation, journalisées |
| Gérer les identifiants du site | admin ; sous élévation, journalisé. Le technicien du site voit les noms, jamais les valeurs |

« Technicien du site » : un compte `technicien` qui a accès à tous les sites, à ce site nommément ou par un groupe de sites. Le site par défaut (voir plus bas) est ouvert à tous les techniciens.

## Connexions d'un boîtier

Fiche du boîtier, onglet **Aperçu**, carte « Connexions » :

- **les consoles** : un port par adaptateur série USB (`console1`, `console2`…), avec son état (l'équipement répond, adaptateur branché mais muet, sans adaptateur) ;
- **les adresses SSH déclarées** : ajoutées à la main par un admin, « Ajouter une adresse SSH » (le technicien ne voit pas ce formulaire). Adresse IPv4 privée seulement (10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16), port 22 par défaut ou au choix ; ni nom d'hôte (un nom se résout là où le veut celui qui tient le DNS), ni adresse publique, de boucle locale ou IPv6. « Retirer » la retire de la liste et du coffre ; la ligne est gardée.

**Nom lu.** Le hub lit le nom d'hôte sur l'invite de l'équipement (`sw-acces-01` pour `sw-acces-01>` ou `sw-acces-01#`) : sur le flux d'une console ou d'un terminal SSH ouvert depuis le hub, et, avec un agent 0.7.0, pendant la sonde de vitesse d'une console libre. Un nom lu fait 63 caractères au plus, dans `[A-Za-z0-9._-]` ; rien n'est lu sur `Username:`, `Password:`, une invite ROMMON ou un shell. Il est affiché échappé et sert au nom des fichiers de configuration.

**Renommer.** Un nom choisi (64 caractères au plus) s'affiche à la place du nom lu et n'est jamais écrasé par lui. « Revenir au nom lu » efface le nom choisi. Nom affiché : le nom choisi, sinon le nom lu, sinon « Console N » ou l'adresse.

**Connexion déclarée.** Un identifiant du coffre ne part que vers une connexion déclarée : une console du boîtier, ou une adresse SSH déclarée. Rien d'autre ne déclare : ni un nom lu, ni une adresse vue sur le réseau (scan, voisin CDP/LLDP), ni une adresse écrite par un script. Vers une adresse non déclarée, le technicien saisit l'identifiant à la main au lancement.

## Terminal

Fiche du boîtier, onglet **Terminal** : un seul terminal, avec un sélecteur par connexion.

- **Console** : terminal série partagé ; une seule personne a le clavier, les autres regardent et peuvent prendre la main ; Break. Ouvrir une console demande un second facteur récent.
- **Shell** : shell du boîtier, sous le compte `relais-shell` (voir [`boitier.md`](boitier.md), « Shell dans le navigateur »).
- **Adresse SSH** : session SSH du hub vers une adresse déclarée, à travers le boîtier (agent 0.7.0). Clé d'hôte retenue à la première connexion ; une clé changée est refusée et seul un admin accepte la nouvelle ; algorithmes anciens tolérés en dernier recours pour les vieux équipements. Détail dans [`boitier.md`](boitier.md), « Terminal SSH vers un équipement ».

Chaque session est enregistrée, dès le premier octet reçu, puis relue dans Activité › Sessions et dans l'historique du boîtier.

Depuis la console ou l'adresse SSH ouverte, trois actions :

| Action | Ce qu'elle lance |
|---|---|
| Sauvegarder la configuration | le script de rôle `sauvegarde-config` publié vers le boîtier |
| Mettre à jour l'IOS | un script publié vers le boîtier qui a un paramètre `image` de type `fichier`, avec une image de la Bibliothèque |
| Lancer un script | n'importe quel script publié vers le boîtier, sur cette connexion |

Le panneau s'ouvre à droite du terminal ; une ligne de résultat au-dessus du terminal suit l'exécution et mène au fichier déposé. Mêmes règles qu'un lancement depuis l'onglet Scripts : élévation pour un script qui prend un secret, identifiant du coffre vers une connexion déclarée seulement. Les contrôles d'une mise à jour IOS (plateforme et modèle de l'image, ROMMON, place sur la flash) sont faits par le script, sur l'équipement, au lancement.

Un agent 0.6.1 garde la console, le shell, les scripts, les outils, le tunnel et le rebond. Ce qui demande l'agent 0.7.0 (terminal vers une adresse SSH, nom lu au repos) affiche « Agent à mettre à jour ».

## Configurations sauvegardées

Une configuration sauvegardée est un **fichier du site**, dans **Site › Fichiers › Configurations**, nommé d'après le nom d'hôte et la date :

```
sw-acces-01_2026-12-05_1430.cfg           running-config
sw-acces-01_2026-12-05_1430-startup.cfg   startup-config
sw-acces-01_2026-12-05_1430-2.cfg         même minute, nom déjà pris
```

- Le nom d'hôte vient de la ligne `hostname` de la configuration, sinon du nom affiché de la connexion, sinon `config`. L'heure est celle du fuseau du hub.
- Une sauvegarde lancée par « Sauvegarder la configuration » dépose en général deux fichiers : la running-config et la startup-config.
- Un script peut faire écrire la configuration de l'équipement en TFTP sur le boîtier (`copy running-config tftp://…`, script `backup-config`) : le boîtier ne l'accepte que pendant l'exécution, de l'équipement visé (voir [`boitier.md`](boitier.md), « Fenêtre des dépôts »), et la remonte au hub, qui la range de la même façon, le type déduit du nom du fichier, avec le site de l'exécution. Un dépôt TFTP d'un agent 0.7, qui accepte toute écriture, porte la puce « Déposé par le réseau » : aucune action ne l'a demandé.
- Rien n'est comparé ni versionné par le hub : chaque sauvegarde est un fichier de plus.

Le dossier « Configurations » est **sensible** : télécharger un de ses fichiers, l'envoyer vers un boîtier, y déposer un fichier ou en déplacer un demandent une confirmation d'identité (second facteur récent), et chaque accès est inscrit au journal. Le cadenas le signale dans la liste des fichiers. Les fichiers sont chiffrés au repos, comme toute la Bibliothèque.

Une configuration déposée par une exécution reste aussi attachée à cette exécution ; la télécharger depuis sa page suit la même règle. Une configuration sans site (dépôt TFTP d'un boîtier sans site) va dans un dossier « Configurations » sous le dossier des résultats de la Bibliothèque : seuls les admins la voient.

Les fichiers d'un site sont cloisonnés : ils ne se voient que depuis la fiche du site, la Bibliothèque ne montre aucun dossier de site, et un fichier d'un site ne part que vers un boîtier de ce site.

À la montée en 0.7.0, chaque configuration gardée par une version précédente est convertie en fichier de ce dossier, une fois, au démarrage ; les anciennes adresses `/configs/…` mènent à la page du site, jamais au contenu.

## Identifiants

Les identifiants (utilisateur, mot de passe, `enable`, clé SSH, communauté SNMP) se gèrent dans **Site › Identifiants**, et seulement là : il n'y a plus d'identifiant global. Les valeurs sont chiffrées et jamais réaffichées. Seul un admin crée, modifie ou retire un identifiant, sous élévation ; le technicien du site voit les noms et les types de valeurs, pour les choisir au lancement d'un script.

À la montée en 0.7.0, un identifiant global employé par un site est copié dans ce site ; un global jamais employé reste de côté et s'affiche aux admins dans la carte « À ranger » de la liste des sites, d'où on le range dans un site.

## Site par défaut

L'installation crée un site par défaut (« Bureau » en français, « Office » en anglais, « Oficina » en espagnol) pour les boîtiers qui ne sont pas encore chez un client : un boîtier appairé sans site choisi y arrive. Tous les techniciens le voient et y agissent. Il se renomme, ne se supprime pas. Un boîtier resté sans aucun site (révoqué, ou d'avant le site par défaut) n'est ouvert qu'aux admins : console, shell, rebond SSH, clés SSH et liste des techniciens poussées au boîtier.

## Opérations préparées

Une opération préparée laisse le client lancer d'un bouton, sur la page web locale du boîtier, un script entièrement réglé par un technicien : typiquement une mise à jour IOS. Le client ne choisit rien.

**Préparer** (Scripts › Opérations, « Préparer », ou « Préparer pour le client » depuis le terminal) :

1. le boîtier ;
2. la connexion, parmi les consoles et adresses SSH déclarées du boîtier ;
3. le script, parmi les scripts `public: client` publiés vers ce boîtier ;
4. le fichier, de la Bibliothèque ou des fichiers du site du boîtier ;
5. les modèles visés : vide, le hub reprend la liste de compatibilité du fichier, que le script vérifie ;
6. l'identifiant, parmi ceux du site du boîtier, aucun par défaut ;
7. la validité : 1, 3 ou 7 jours ;
8. le titre montré au client ;
9. « Libérer la flash si besoin (fichiers inactifs seulement) ».

« Envoyer au boîtier » demande la revalidation. L'opération part au boîtier sans aucun secret, s'il est en ligne, sinon à sa connexion. Le boîtier télécharge et vérifie le fichier, qu'il sert jusqu'à l'échéance. L'identifiant ne quitte le hub qu'au moment où le client appuie sur « Démarrer » ; les contrôles de compatibilité et de place se font à ce moment, par le script.

**Suivre** (`/operations/<id>`) : boîtier, connexion, script, fichier, identifiant, accord flash, préparée par, envoyée, lancée, terminée, et le lien vers l'exécution. États : Préparée, Sur le boîtier, En cours, Terminée, Échec, Annulée, Expirée.

**Annuler** : tant qu'elle n'est pas lancée. Le boîtier la retire, à sa prochaine connexion s'il est hors ligne. Une opération lancée ne s'annule pas : l'exécution s'annule depuis sa page.

Le hub publie `operation.terminee` ou `operation.echec` à la fin, et « Console sans réponse après redémarrage » (`equipement.non_revenu`) si le script le signale (ligne `@alerte`), aux utilisateurs du site qui ont choisi ces événements. Ce que voit le client : [`boitier.md`](boitier.md), « Opération préparée ».
