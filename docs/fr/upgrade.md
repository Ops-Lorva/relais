[English](../en/upgrade.md) · **Français**

# Mise à jour vers la 1.0.0

Depuis un hub 0.6.x ou 0.7.0 ; depuis une version plus ancienne, voir aussi [Avant la 0.6](#depuis-une-version-antérieure-à-la-06). Le hub se met à jour d'abord, les boîtiers ensuite : un agent 0.6.1 ou 0.7.0 reste utilisable avec un hub 1.0.0.

## 1. Sauvegarder

```sh
docker compose exec relais-hub relais-hub backup
docker compose exec relais-hub relais-hub backups
```

Copiez l'archive hors du serveur. Pour revenir en arrière, on restaure cette archive avec l'ancienne image : un hub plus ancien refuse une archive faite par un hub 1.0.0.

## 2. Hub

Dans `docker-compose.yml`, `image: ghcr.io/ops-lorva/relais-hub:1.0.0`, puis :

```sh
docker compose pull && docker compose up -d
docker compose logs -f relais-hub
```

Depuis une 0.6.x, reprenez aussi le `docker-compose.yml` du tag `hub-1.0.0` si le vôtre ne publie pas `2222:2222` (rebond SSH), et ouvrez ce port.

Les migrations s'appliquent au démarrage. **Rien n'est supprimé.**

Depuis la 0.7.0 :

- chaque PIN existant est marqué « à changer » (règle des 8 chiffres, ci-dessous) ;
- chaque boîtier reçoit une clé propre pour ses empreintes de PIN, tirée au premier envoi ;
- les fichiers gagnent la marque « Déposé par le réseau ».

Depuis une 0.6.x, s'y ajoutent celles de la 0.7.0 :

- l'inventaire du matériel du client est retiré de l'interface, ses tables gardées sous `archive_*` ;
- chaque configuration gardée devient un fichier du site, dossier « Configurations » ;
- chaque adresse d'un équipement ou d'un site devient une adresse déclarée des boîtiers concernés ;
- chaque identifiant global employé est copié dans les sites qui l'emploient ; les autres attendent dans la carte « À ranger » des Sites ;
- le site par défaut est créé, et les boîtiers sans site y sont rangés ;
- l'ancien intervalle de sauvegarde devient une planification.

Les anciennes adresses (`/equipment…`, `/configs…`, `/credentials`, `/profile`, `/users`, `/settings/storage`…) redirigent vers leur nouvelle place ; une configuration n'est jamais servie par une redirection.

## 3. Boîtiers

Réglages › Boîtiers, carte « Agent » : récupérez la version 1.0.0 dans « Versions publiées », signez-la (clé du hub, ou charges à signer avec `relais-sign`, voir [Signature](signing.md)), puis déployez-la par étapes ou boîtier par boîtier. Chaque boîtier vérifie la signature, s'installe, et revient seul à sa version précédente si la nouvelle ne démarre pas sainement.

Ou, sur le boîtier :

```sh
curl -fsSLO https://raw.githubusercontent.com/Ops-Lorva/relais/agent-1.0.0/deploy/install.sh
sudo sh install.sh --version 1.0.0
```

Un boîtier non mis à jour garde la console, le shell, les scripts, les outils, le tunnel et le rebond ; ce qui demande un agent plus récent affiche « Agent à mettre à jour ».

## Depuis une version antérieure à la 0.6

Un hub 0.1 à 0.5 passe directement en 1.0.0 : les migrations s'appliquent dans l'ordre au démarrage, celles décrites plus haut comprises. Sauvegardez d'abord (depuis la 0.1, copiez le volume `relais_data` : `relais-hub backup` n'existe pas encore), puis, en plus de l'étape 2 :

1. Reprenez le `docker-compose.yml` et le `.env.example` du tag `hub-1.0.0` : ils publient `51820/udp` (tunnel) et `2222/tcp` (rebond) et ajoutent le volume `relais_backup`. Ouvrez ces deux ports.
2. Depuis la 0.1, ajoutez à `.env` `RELAIS_PUBLIC_URL`, `RELAIS_WG_ENDPOINT` et `RELAIS_HOST_NETWORKS` ([Installer un hub](hub-install.md#2-configuration)) ; `RELAIS_AGENT_URL` devient la liaison de secours, en `https://`.
3. Depuis la 0.1, chaque compte inscrit un second facteur à sa prochaine connexion, et le PIN technicien commun laisse place à un PIN par utilisateur (Mon compte › Accès terrain) ; un admin choisit ensuite le réseau du tunnel dans Réglages › Tunnel et rebond.

Boîtiers : un agent antérieur à la 0.5.0 n'est pas mis à jour par le hub. Mettez-le à jour sur le boîtier avec `install.sh` (étape 3) ; un agent 0.2 installé à la main (`/usr/local/bin/relais-agent`) est repris par le paquet, ses fichiers renommés `.avant-paquet`, son appairage gardé. Avant la 0.4.0, le hub ne propose ni shell ni outils sur ce boîtier tant qu'il n'est pas mis à jour.

## Changements de comportement

| Changement | Effet |
|---|---|
| **Dépôt TFTP à la main refusé hors action** (agent 1.0.0) | le boîtier n'accepte une écriture TFTP que pendant une action qui l'attend (sauvegarde, script, opération), de l'équipement visé ; un `copy running-config tftp://…` tapé à la main est refusé. Un agent 0.7 accepte encore tout : le hub marque ses dépôts « Déposé par le réseau ». Un dépôt qui cite une exécution inconnue du hub est refusé |
| **PIN de 8 chiffres** | un nouveau PIN fait 8 à 12 chiffres. Un PIN plus court marche encore, mais le compte est invité à le changer et l'admin le voit dans la liste des utilisateurs (« PIN court »). Un agent 1.0.0 reçoit un vérificateur propre au boîtier, et non plus l'empreinte commune au parc |
| **Adresses SSH déclarées par un admin** | un technicien ne déclare ni ne retire plus d'adresse SSH ; il utilise celles qu'un admin a déclarées (IPv4 privées seulement) |
| **Hub en https à l'appairage** | un boîtier refuse d'appairer un hub en `http://` et n'essaie jamais un lien de secours en `http://`, sauf `--insecure-http` (banc d'essai). Vérifiez `RELAIS_PUBLIC_URL` et `RELAIS_AGENT_URL` |
| **Paquets d'agent vérifiés par signature** | le hub n'importe une version d'une Release, l'aide root ne garde un paquet pour le retour arrière, et `install.sh --source release` n'installe un `.deb`, que s'il figure dans l'index signé du dépôt APT. Pour vos propres paquets : `RELAIS_AGENT_APT_URL` et `RELAIS_AGENT_APT_KEY_FILE` |

Aussi : un boîtier sans site n'est ouvert qu'aux admins ; le shell du navigateur ne peut plus toucher au pare-feu ni aux interfaces ; le compte `tech` n'a plus de transfert SSH ; un agent 1.0.0 ne relaie un flux TCP que vers une adresse privée ; une archive scellée demande une phrase de 12 caractères au moins.
