[English](../en/upgrade.md) · **Français**

# Mise à jour

Le hub se met à jour d'abord, les boîtiers ensuite. Un hub accepte les agents plus anciens que lui : un boîtier pas encore mis à jour reste utilisable.

- [De la 1.36 à la 1.37](#de-la-136-à-la-137)
- [De la 1.32 à la 1.33](#de-la-132-à-la-133)
- [De la 1.27 à la 1.32](#de-la-127-à-la-132)
- [De la 1.3 à la 1.4.0](#de-la-13-à-la-140)
- [De la 1.2.0 à la 1.3.0](#de-la-120-à-la-130)
- [De la 1.1.0 à la 1.2.0](#de-la-110-à-la-120)
- [Depuis une 1.0.x](#depuis-une-10x)
- [Depuis une 0.6.x ou une 0.7.0](#depuis-une-06x-ou-une-070)
- [Depuis une version antérieure à la 0.6](#depuis-une-version-antérieure-à-la-06)
- [Changements de comportement de la 1.0](#changements-de-comportement-de-la-10)

## De la 1.36 à la 1.37

Le hub 1.37.0 va avec l'agent 1.7.0. Sauvegardez, changez l'image, redémarrez, puis mettez à jour les boîtiers depuis le hub comme d'habitude (Réglages › Boîtiers). Une migration, additive : rien n'est supprimé.

Un droit ouvre désormais une fonction entière, jamais une partie de ses destinations ([Groupes de droits](security.md#groupes-de-droits)) :

- **Droits fusionnés.** « Onglet Web vers une adresse saisie » (`web.libre`) rejoint « Onglet Web » (`web.ouvrir`), « Déclarer une adresse SSH » (`ssh.libre`) rejoint « SSH et telnet » (`ssh.declare`). Un groupe qui avait un ancien droit sans le droit de sa fonction reçoit ce dernier : personne ne perd un accès. Les anciennes lignes restent en base, ignorées. Un groupe qui avait « Onglet Web » seul ouvre maintenant toute adresse : vérifiez vos groupes.
- **Toute adresse.** L'onglet Web, SSH et telnet joignent toute adresse IP que le boîtier joint par son routage, privée ou publique, IPv4 ou IPv6 ; jamais un nom, le boîtier lui-même, le bouclage, le lien local ni le multicast. Un boîtier ne joint une adresse publique qu'à partir de l'agent 1.7.0 : tant qu'il n'est pas à jour, il la refuse, et l'onglet Web le dit.
- **La saisie d'un identifiant** dans l'onglet Web suit l'onglet, vers toute adresse, avec « Voir les mots de passe » et l'élévation ; le journal nomme l'origine exacte ([Sécurité](security.md#saisie-dun-identifiant-dans-longlet-web)).
- **Les onglets suivent leur droit.** Sans son droit, un onglet est caché et son adresse répond 403 : Terminal (console, ou SSH et telnet), Web, Scripts (et la préparation d'une opération), Outils, Réseau (profil réseau du boîtier). Sans le droit de l'onglet Web, les favoris web du site quittent l'export de la fiche et le serveur MCP.
- Un écran web qui ne s'ouvre pas dit pourquoi : le refus du boîtier, ou « Impossible d'ouvrir l'écran web » quand il ne donne pas de raison.

## De la 1.32 à la 1.33

Sauvegardez, changez l'image, relancez, comme d'habitude. Aucune migration. Deux choses à reporter dans votre propre `docker-compose.yml`, sous `relais-hub:` (comparez avec le [nouveau fichier](../../docker-compose.yml)) :

```yaml
    cap_drop:
      - ALL
    security_opt:
      - no-new-privileges:true
    read_only: true
    tmpfs:
      - /tmp:size=256m,mode=1777
    pids_limit: 1024
```

Le hub n'a besoin d'aucune capacité : le tunnel tourne dans son processus, tous les ports sont au-dessus de 1024. Racine en lecture seule, il n'écrit que dans `/data`, `/backup`, `/run/relais-screen` et `/tmp`. Si vous avez ajouté vos propres volumes, ou un port de rebond sous 1024 avec `network_mode: host`, vérifiez que le hub démarre (`docker compose logs relais-hub`).

Recommandé, pas obligatoire : passer la clé maîtresse de `.env` à un secret Docker ([Installer le hub](hub-install.md#1-fichiers)). La valeur ne change pas, seulement l'endroit où elle se lit.

Une commande nouvelle, hub arrêté, change la clé maîtresse : `relais-hub rotate-key` ([Sécurité](security.md#changer-la-clé-maîtresse)).

## De la 1.27 à la 1.32

Sauvegardez, changez l'image, relancez. Deux choses à faire à la main :

- 1.28 : ajoutez le service `relais-screen` du nouveau [`docker-compose.yml`](../../docker-compose.yml) et récupérez `deploy/hub/screen-seccomp.json` à côté ([Installer le hub](hub-install.md#1-fichiers)).
- 1.31 : `RELAIS_PUBLIC_URL` seul règle désormais l'URL des agents et active le tunnel, sur le même hôte en UDP 51820. Si `RELAIS_WG_ENDPOINT` était vide exprès, mettez `off`.

## De la 1.3 à la 1.4.0

Sauvegardez (`relais-hub backup`), changez l'image en `ghcr.io/ops-lorva/relais-hub:1.4.0`, relancez. Une migration ajoute trois colonnes ; rien n'est supprimé. Aucune variable nouvelle, aucun port nouveau. Les boîtiers restent en agent 1.1.1. L'agent 1.2.0, facultatif, ajoute les noms et modèles lus en mDNS pendant un relevé ; il demande un hub 1.4.1 ou plus pour les afficher. L'agent 1.3.0 y ajoute ONVIF, la découverte UDP 37020 et SNMP `public` ; le hub 1.5.0 en tire type, marque et modèle, et ajoute les autres adresses d'une fiche (une migration, une colonne). Le hub 1.6.0 les remplace par les interfaces de la fiche : au premier démarrage, les autres adresses déjà saisies deviennent des interfaces, nommées d'après le VLAN de leur réseau.

## De la 1.2.0 à la 1.3.0

Seul le hub change. Les boîtiers restent en agent 1.1.0. Aucune variable nouvelle, aucun port nouveau.

1. Sauvegardez le hub :

   ```sh
   docker compose exec relais-hub relais-hub backup
   ```

2. Dans `docker-compose.yml`, `image: ghcr.io/ops-lorva/relais-hub:1.3.0`, puis :

   ```sh
   docker compose pull && docker compose up -d
   ```

Ce qui change avec la 1.3.0 :

- La fiche d'un site gagne trois onglets : **Réseaux**, **Équipements**, **Baies**. Voir [Documenter un site](site-doc.md).
- Un nouveau droit, « Documenter le site ». Une migration le donne au groupe « Technicien » livré ; ajoutez-le à vos propres groupes si besoin. Le groupe « Administrateur » a tous les droits.
- Les photos des baies sont écrites, chiffrées, dans le dossier `baies/` du volume de données. Elles sont dans les sauvegardes du hub.
- L'adresse `/sites/<id>/equipment`, qui renvoyait à la fiche du site depuis la 0.7, est l'onglet Équipements.

À partir de la 1.3.2, le hub télécharge une fois par mois le registre public des préfixes MAC de l'IEEE pour nommer les fabricants (`RELAIS_OUI_URL`, `off` pour l'empêcher). Aucune adresse MAC ne sort du hub.

Depuis une 1.1.0, passez directement à la 1.3.0 : lisez aussi la section suivante.

## De la 1.1.0 à la 1.2.0

Seul le hub change. Les boîtiers restent en agent 1.1.0. Aucune variable nouvelle, aucun port nouveau.

1. Sauvegardez le hub :

   ```sh
   docker compose exec relais-hub relais-hub backup
   ```

2. Dans `docker-compose.yml`, `image: ghcr.io/ops-lorva/relais-hub:1.2.0`, puis :

   ```sh
   docker compose pull && docker compose up -d
   ```

Ce qui change avec la 1.2.0 :

- Ce qu'un compte peut faire tient à son **groupe de droits** (Réglages › Utilisateurs › Groupes de droits). Voir [Groupes de droits](security.md#groupes-de-droits).
- Une migration range chaque compte dans le groupe de son rôle : les admins dans « Administrateur », les techniciens dans « Technicien ». Personne ne perd un accès.
- Le groupe « Technicien » livré peut déclarer une adresse SSH et ouvrir l'onglet Web vers une adresse saisie. Décochez ces droits si vous ne les voulez pas.
- Vous créez vos propres groupes. Les droits de gestion et d'administration demandent un compte ouvert à tous les sites.
- Fiche d'un identifiant : « Voir » pose les valeurs dans les champs. Les valeurs remplacées restent dans « Anciennes valeurs », avec la date et l'auteur. Voir [Identifiants du site](box-usage.md#identifiants-du-site).

## Depuis une 1.0.x

Rien de particulier à faire : aucune variable nouvelle, aucun port nouveau. Lisez aussi [De la 1.1.0 à la 1.2.0](#de-la-110-à-la-120).

1. Sauvegardez le hub :

   ```sh
   docker compose exec relais-hub relais-hub backup
   ```

2. Dans `docker-compose.yml`, `image: ghcr.io/ops-lorva/relais-hub:1.2.0`, puis :

   ```sh
   docker compose pull && docker compose up -d
   ```

3. Mettez à jour les boîtiers : Réglages › Boîtiers, carte « Agent », version 1.1.0 (voir [Boîtiers](#3-boîtiers)). Ou, sur un boîtier :

   ```sh
   curl -fsSLO https://raw.githubusercontent.com/Ops-Lorva/relais/agent-1.3.0/deploy/install.sh
   sudo sh install.sh --version 1.3.0
   ```

Ce qui change avec la 1.1.0 :

- Nouvel onglet **Web** sur la fiche d'un boîtier : la page web d'un équipement du site, ouverte par un Chromium du boîtier dont le hub affiche l'écran. Il demande un hub et un agent 1.1.0. Voir [Web](box-usage.md#web).
- Le paquet de l'agent recommande `chromium` et `tigervnc-standalone-server`. `install.sh` les installe. Une mise à jour lancée depuis le hub ne les installe pas : sur un boîtier déjà en place, relancez `install.sh`, ou :

  ```sh
  sudo apt update && sudo apt install --no-install-recommends chromium tigervnc-standalone-server
  ```

  Sans eux, tout le reste marche et l'onglet Web répond « Chromium n'est pas installé sur ce boîtier ».

Ce qui change avec le hub 1.0.1 :

- Les fichiers livrés par les sources passent dans Scripts › Fichiers. La Bibliothèque ne garde que vos documents. Les anciennes adresses redirigent ; rien n'est déplacé ni supprimé.
- Tout lancement d'un script mène à sa page de suivi. La sortie et les étapes y arrivent au fil de l'eau.
- Un script arrêté par sa `duree_max` finit avec le motif « Durée maximale dépassée (30 min) », quel que soit l'agent.
- « Voir » affiche les valeurs d'un identifiant du site, sous élévation, pour tout compte qui voit le site. Chaque affichage est journalisé. Voir [Sécurité](security.md#modèle-de-confiance).
- Les empreintes SSH s'affichent abrégées dans les cartes, entières au survol et à la copie.
- Les erreurs des sources s'affichent dans la langue de l'interface.

Ce qui change avec l'agent 1.0.1 :

- Le boîtier revient de lui-même au tunnel après une coupure d'Internet sur le site. Un agent 1.0.0 pouvait rester en secours HTTPS jusqu'à son redémarrage.
- Nouveau menu SSH : entrées groupées et réordonnées, lignes d'état, couleurs, suivi de la taille du terminal. Voir [Menu SSH](box-usage.md#menu-ssh).
- Le paramètre `boitier: true` d'un script devient une liste des interfaces du boîtier sur la page locale et le menu SSH. Voir [Scripts](scripts.md#interface-du-boîtier).

## Depuis une 0.6.x ou une 0.7.0

Un agent 0.6.1 ou 0.7.0 reste utilisable avec un hub 1.2.0.

### 1. Sauvegarder

```sh
docker compose exec relais-hub relais-hub backup
docker compose exec relais-hub relais-hub backups
```

Copiez l'archive hors du serveur. Pour revenir en arrière, restaurez cette archive avec l'ancienne image : un hub plus ancien refuse une archive faite par un hub 1.0.

### 2. Hub

Dans `docker-compose.yml`, `image: ghcr.io/ops-lorva/relais-hub:1.2.0`, puis :

```sh
docker compose pull && docker compose up -d
docker compose logs -f relais-hub
```

Depuis une 0.6.x, reprenez aussi le `docker-compose.yml` du tag `hub-1.2.0` si le vôtre ne publie pas `2222:2222` (rebond SSH), et ouvrez ce port.

Les migrations s'appliquent au démarrage. **Rien n'est supprimé.**

Depuis la 0.7.0 :

- chaque PIN existant est marqué « à changer » (règle des 8 chiffres, plus bas) ;
- chaque boîtier reçoit une clé propre pour ses empreintes de PIN, tirée au premier envoi ;
- les fichiers gagnent la marque « Déposé par le réseau ».

Depuis une 0.6.x, s'y ajoutent celles de la 0.7.0 :

- l'inventaire du matériel du client est retiré de l'interface, ses tables gardées sous `archive_*` ;
- chaque configuration gardée devient un fichier du site, dossier « Configurations » ;
- chaque adresse d'un équipement ou d'un site devient une adresse déclarée des boîtiers concernés ;
- chaque identifiant global employé est copié dans les sites qui l'emploient ; les autres attendent dans la carte « À ranger » des Sites ;
- le site par défaut est créé, et les boîtiers sans site y sont rangés ;
- l'ancien intervalle de sauvegarde devient une planification.

Les anciennes adresses (`/equipment…`, `/configs…`, `/credentials`, `/profile`, `/users`, `/settings/storage`…) redirigent vers leur nouvelle place. Une configuration n'est jamais servie par une redirection.

### 3. Boîtiers

Réglages › Boîtiers, carte « Agent » :

1. Récupérez la version 1.3.0 dans « Versions publiées ».
2. Signez-la : clé du hub, ou charges à signer avec `relais-sign` (voir [Signature](signing.md)).
3. Déployez-la par étapes, ou boîtier par boîtier.

Chaque boîtier vérifie la signature et s'installe. Il revient seul à sa version précédente si la nouvelle ne démarre pas sainement.

Ou, sur le boîtier :

```sh
curl -fsSLO https://raw.githubusercontent.com/Ops-Lorva/relais/agent-1.3.0/deploy/install.sh
sudo sh install.sh --version 1.3.0
```

Un boîtier non mis à jour garde la console, le shell, les scripts, les outils, le tunnel et le rebond. Ce qui demande un agent plus récent affiche « Agent à mettre à jour ».

## Depuis une version antérieure à la 0.6

Un hub 0.1 à 0.5 passe directement en 1.2.0. Les migrations s'appliquent dans l'ordre au démarrage, celles décrites plus haut comprises.

Sauvegardez d'abord. Depuis la 0.1, copiez le volume `relais_data` : `relais-hub backup` n'existe pas encore. Puis, en plus de l'[étape 2](#2-hub) :

1. Reprenez le `docker-compose.yml` et le `.env.example` du tag `hub-1.2.0`. Ils publient `51820/udp` (tunnel) et `2222/tcp` (rebond), et ajoutent le volume `relais_backup`. Ouvrez ces deux ports.
2. Depuis la 0.1, ajoutez à `.env` `RELAIS_PUBLIC_URL`, `RELAIS_WG_ENDPOINT` et `RELAIS_HOST_NETWORKS` ([Installer le hub](hub-install.md#2-configuration)). `RELAIS_AGENT_URL` devient le lien de secours, en `https://`.
3. Depuis la 0.1, chaque compte inscrit un second facteur à sa prochaine connexion. Le PIN technicien commun laisse place à un PIN par utilisateur (Mon compte › Accès terrain). Un admin choisit ensuite le réseau du tunnel dans Réglages › Tunnel et rebond.

Boîtiers :

- Un agent antérieur à la 0.5.0 n'est pas mis à jour par le hub. Mettez-le à jour sur le boîtier avec `install.sh` ([étape 3](#3-boîtiers)).
- Un agent 0.2 installé à la main (`/usr/local/bin/relais-agent`) est repris par le paquet. Ses fichiers sont renommés `.avant-paquet`, son appairage est gardé.
- Avant la 0.4.0, le hub ne propose ni shell ni outils sur ce boîtier tant qu'il n'est pas mis à jour.

## Changements de comportement de la 1.0

**Dépôt TFTP à la main refusé hors action** (agent 1.0.0).

- Le boîtier n'accepte une écriture TFTP que pendant une action qui l'attend (sauvegarde, script, opération), de l'équipement visé.
- Un `copy running-config tftp://…` tapé à la main est refusé.
- Un agent 0.7 accepte encore tout : le hub marque ses dépôts « Déposé par le réseau ».
- Un dépôt qui cite une exécution inconnue du hub est refusé.

**PIN de 8 chiffres.**

- Un nouveau PIN fait 8 à 12 chiffres.
- Un PIN plus court marche encore. Le compte est invité à le changer, et l'admin le voit dans la liste des utilisateurs (« PIN court »).
- Un agent 1.0 reçoit un vérificateur propre au boîtier, et non plus l'empreinte commune au parc.

**Adresses SSH déclarées par un admin.** Un technicien ne déclare ni ne retire plus d'adresse SSH. Il utilise celles qu'un admin a déclarées (IPv4 privées seulement).

**Hub en https à l'appairage.** Un boîtier refuse d'appairer un hub en `http://` et n'essaie jamais un lien de secours en `http://`, sauf `--insecure-http` (banc d'essai). Vérifiez `RELAIS_PUBLIC_URL` et `RELAIS_AGENT_URL`.

**Paquets d'agent vérifiés par signature.** Un paquet doit figurer dans l'index signé du dépôt APT pour que :

- le hub importe une version depuis une Release ;
- l'aide root le garde pour le retour arrière ;
- `install.sh --source release` l'installe.

Pour vos propres paquets : `RELAIS_AGENT_APT_URL` et `RELAIS_AGENT_APT_KEY_FILE`.

**Aussi :**

- un boîtier sans site n'est ouvert qu'aux admins ;
- le shell du navigateur ne peut plus toucher au pare-feu ni aux interfaces ;
- le compte `tech` n'a plus de transfert SSH ;
- un agent 1.0 ne relaie un flux TCP que vers une adresse privée ;
- une archive scellée demande une phrase de 12 caractères au moins.
