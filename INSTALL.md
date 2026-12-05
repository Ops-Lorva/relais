# Installer le hub Relais

## Prérequis

Docker et Docker Compose v2, et un nom de domaine servi en HTTPS par un proxy (Traefik, Caddy, nginx…) qui joindra le port 8470 du conteneur. Le hub n'a besoin d'aucune capacité ni d'aucun module noyau sur l'hôte : le tunnel WireGuard tourne dans son processus. Il faut seulement pouvoir ouvrir **un port UDP** (51820 par défaut) et **un port TCP** (2222 par défaut, le rebond SSH) sur le pare-feu.

## 1. Fichiers

Dans un dossier dédié (`relais/`), placer `docker-compose.yml` et `.env.example` de la version voulue (ici le tag `hub-0.7.0`) :

```sh
mkdir relais && cd relais
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-0.7.0/docker-compose.yml
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-0.7.0/.env.example
```

## 2. Configuration

```sh
cp .env.example .env
chmod 600 .env
echo "RELAIS_MASTER_KEY=$(openssl rand -base64 32)" >> .env
```

Sans `openssl`, remplacer `$(openssl rand -base64 32)` par `$(docker run --rm ghcr.io/ops-lorva/relais-hub:0.7.0 relais-hub genkey)`.

Éditer `.env` :

- `RELAIS_PUBLIC_URL` : adresse publique du hub, par exemple `https://relais.example.com`. **À renseigner derrière un proxy** : sinon le hub construit les liens d'invitation et ceux des notifications avec l'adresse qu'il voit (celle du proxy, en `http`), et ces liens ne mènent nulle part ; les passkeys en dépendent aussi ;
- `RELAIS_WG_ENDPOINT` : `hôte:port` UDP par lequel les boîtiers joignent le tunnel, par exemple `relais.example.com:51820`. Ce nom DNS **ne doit pas** passer par un proxy HTTP ni par un CDN : un enregistrement DNS direct vers l'IP publique du hub ;
- `RELAIS_AGENT_URL` : URL de **secours** des boîtiers, utilisée quand le tunnel ne monte pas, par exemple `https://relais.example.com/agent/v1`.

Pour que l'assistant propose un réseau de tunnel qui ne chevauche pas ceux de l'hôte, écrire ces réseaux dans `.env` (`python3` suffit, y compris pour un /16) :

```sh
echo "RELAIS_HOST_NETWORKS=$(ip -4 -o addr show scope global | awk '{print $4}' | python3 -c 'import sys,ipaddress;print(",".join(str(ipaddress.ip_interface(l.strip()).network) for l in sys.stdin if l.strip()))')" >> .env
```

`RELAIS_SSH_LISTEN` (écoute du rebond SSH) vaut `:2222` par défaut, qu'elle soit absente ou vide ; `off` désactive le rebond. Si on la change, changer aussi le port publié de `docker-compose.yml`. `RELAIS_SSH_HOST`, facultatif, est le nom (ou l'adresse) public du rebond, avec un port public facultatif, par exemple `ssh.relais.example.com:2522` ; c'est lui que Mon compte › Accès terrain met dans l'exemple `ssh -J`, la ligne `known_hosts` et le fichier de config SSH. Par défaut : l'hôte de `RELAIS_PUBLIC_URL` et le port de `RELAIS_SSH_LISTEN`.

Ces deux variables ne sont que des valeurs par défaut : un administrateur change l'adresse publiée et le port d'écoute dans **Réglages › Tunnel et rebond**, carte « Rebond SSH » (élévation demandée, changement journalisé). La valeur enregistrée passe devant la variable. Un nouveau port est ouvert à chaud avant la fermeture de l'ancien, sans couper les rebonds en cours ; s'il ne s'ouvre pas (port pris), l'ancien reste. Au démarrage, si le port enregistré ne s'ouvre pas, le hub écoute sur celui de `RELAIS_SSH_LISTEN`. `RELAIS_SSH_LISTEN=off` désactive toujours le rebond, quoi qu'il y ait en base.

Le conteneur publie ses ports par `docker-compose.yml` : garder le même numéro des deux côtés, pour qu'un port changé dans les réglages se reporte tel quel. Pour passer à 2522 :

```yaml
    ports:
      - "2522:2522"
```

puis `docker compose up -d`, et choisir 2522 dans Réglages › Tunnel et rebond. Avec `network_mode: host` (à la place de `ports:`), le hub écoute directement sur l'hôte : un port changé dans les réglages est joignable aussitôt, sans toucher au compose ; il faut seulement l'ouvrir sur le pare-feu.

> **Rebond SSH derrière un proxy.** Un proxy HTTP ou un CDN (Cloudflare…) ne transporte pas SSH : si le nom de `RELAIS_PUBLIC_URL` passe par l'un d'eux, définir `RELAIS_SSH_HOST` avec un nom DNS direct vers l'IP publique du hub (ou cette IP). Si le port 2222 de l'hôte est déjà pris (par exemple par le SSH d'un GitLab), changer `RELAIS_SSH_LISTEN` et le mappage `ports:` de `docker-compose.yml` ensemble, et donner le port publié dans `RELAIS_SSH_HOST` s'il diffère de celui d'écoute. `RELAIS_WEBAUTHN_RP_ID` (identifiant des passkeys) vaut par défaut l'hôte de `RELAIS_PUBLIC_URL` ; `RELAIS_WG_PORT` (port d'écoute dans le conteneur, 51820) ne se change qu'avec le port publié de `docker-compose.yml`.

**Sauvegarder la clé maîtresse hors du serveur** (coffre de mots de passe). Sans elle, la bibliothèque, les enregistrements, les archives de scripts et les secrets des réglages ne se relisent plus.

Variante secret Docker : mettre la clé dans un fichier, monter ce fichier en secret dans le service et définir `RELAIS_MASTER_KEY_FILE=/run/secrets/relais_master_key` à la place de `RELAIS_MASTER_KEY`.

## 3. Image

L'image `ghcr.io/ops-lorva/relais-hub` est publique : aucune connexion au registre n'est nécessaire. Sa version suit les tags `hub-X.Y.Z` du dépôt (`hub-0.2.0` → `ghcr.io/ops-lorva/relais-hub:0.2.0`).

## 4. Démarrage

Ouvrir sur le pare-feu et sur le routeur devant l'hôte le port UDP du tunnel (`51820/udp`, ou celui de `RELAIS_WG_ENDPOINT`) et le port TCP du rebond SSH (`2222/tcp`, ou celui de `RELAIS_SSH_LISTEN` ou des réglages). Sans rebond (`RELAIS_SSH_LISTEN=off`), ce second port reste fermé.

```sh
docker compose up -d
docker compose ps
docker compose logs relais-hub | grep "jeton d'installation" | tail -n 1
```

Le jeton change à chaque redémarrage tant qu'aucun administrateur n'existe : prendre la dernière ligne.

Aucune variable ne règle le fuseau de l'interface : les heures affichées et les noms des fichiers de configuration suivent le fuseau du hub, choisi dans Réglages › Boîtiers (`Europe/Paris` par défaut), le même que celui poussé aux boîtiers. `TZ` ne touche que les journaux du conteneur.

## 5. Proxy

Vérifier que `RELAIS_PUBLIC_URL` (point 2) est l'adresse vue des navigateurs, en `https` : c'est elle qui forme les liens d'invitation.

Le proxy doit joindre le service sur le port 8470 (décommenter `ports:` dans `docker-compose.yml` pour un proxy installé sur la machine, ou mettre le proxy sur le même réseau Docker). Le port 8444 reste interne. Le tunnel WireGuard (UDP) et le rebond SSH (TCP 2222) ne passent pas par le proxy : le compose les publie directement. Le rebond parle SSH, pas HTTP : un proxy HTTP ne peut pas le relayer, et le nom DNS que les techniciens utilisent pour `ssh -J` (l'hôte de `RELAIS_PUBLIC_URL`) doit donc atteindre l'hôte du hub sans CDN ni proxy HTTP devant ce port.

Le rebond SSH limite les essais d'authentification et les connexions en poignée de main **par adresse source** (20 échecs par minute ; 8 connexions non authentifiées par adresse, 64 en tout). Il doit donc voir l'adresse réelle du poste : ne pas le placer derrière un proxy L4 (HAProxy, nginx `stream`, Traefik TCP, répartiteur de charge) qui masque l'adresse source, sans quoi tous les techniciens partagent une seule adresse et un attaquant les bloque tous. La publication de port de Docker (`2222:2222`) garde l'adresse source en IPv4 ; vérifier au journal du boîtier (rebond SSH ouvert) que l'adresse notée est bien celle du poste et non celle d'une passerelle Docker.

**Proxies de confiance.** Le hub limite les essais de connexion (`/login`, `/setup`) et d'appairage (`/api/v1/pairing`) par adresse cliente (par /64 en IPv6). Derrière un proxy, toutes les requêtes arrivent de l'adresse du proxy : sans réglage, un seul client bloquerait la connexion pour tout le monde. Renseigner dans `.env` le ou les réseaux du proxy, en CIDR, séparés par des virgules :

```sh
RELAIS_TRUSTED_PROXIES=172.18.0.0/16
```

(pour Traefik dans Docker : le réseau Docker qu'il partage avec le hub, lu par `docker network inspect`). Le hub ne lit `X-Forwarded-For` que pour une connexion venue de ces réseaux, et retient l'adresse la plus à droite qui n'est pas un proxy de confiance. Vide par défaut : l'en-tête est ignoré. N'y mettre que des proxies que l'on contrôle, sinon n'importe qui choisit l'adresse comptée.

Sans ce réglage derrière un proxy, deux effets : les limiteurs (connexion, second facteur, élévation, appairage, téléchargement de la configuration SSH) sont partagés par tous les clients, si bien qu'un seul poste qui se trompe ou qu'un attaquant bloque la connexion de tout le monde ; et le journal comme les notifications notent l'adresse du proxy au lieu de celle du poste (échecs de second facteur, par exemple), ce qui rend toute enquête impossible. Vérifier après la mise en place : un échec de connexion volontaire doit apparaître au journal avec l'adresse du poste.

Si un proxy authentifiant (Authelia…) protège le hub, laisser passer **sans lui** `/api/v1/pairing` et `/agent/v1` : les boîtiers les appellent sans navigateur et s'authentifient eux-mêmes (code d'appairage, jeton d'agent).

## 6. Assistant d'installation

Ouvrir `https://relais.example.com/setup`, saisir le jeton du point 4, puis suivre les étapes :

1. compte administrateur : adresse e-mail et mot de passe de 12 caractères au moins ; la langue de la page d'installation devient celle du compte (elle se change ensuite dans Mon compte › Préférences) ;
2. double authentification : inscrire une application TOTP ou une passkey, et conserver les codes de secours ;
3. réseau du tunnel : accepter le réseau proposé ou en choisir un autre ;
4. Wi-Fi de gestion des boîtiers.

L'installation crée aussi le **site par défaut** (« Bureau » en français), où arrivent les boîtiers appairés sans site, ceux qui ne sont pas encore chez un client. Il se renomme, ne se supprime pas.

## 7. Empreinte du rebond SSH

Au premier démarrage, le hub tire sa clé d'hôte SSH (ed25519) et la garde chiffrée en base ; elle survit aux redémarrages et aux mises à jour. Son empreinte (`SHA256:…`) s'affiche dans Mon compte › Accès terrain de chaque utilisateur (`/account/field`, carte « Rebond SSH »), avec la ligne `known_hosts` à copier et un exemple de `~/.ssh/config`. Vérifier cette empreinte au premier `ssh -J` ; elle ne doit plus changer. Mode d'emploi pour les techniciens : [`docs/boitier.md`](docs/boitier.md).

## 8. Rattacher un boîtier

Dans le hub : Boîtiers, Ajouter (choisir le site, ou laisser le site par défaut), puis suivre [`docs/agent-installation.md`](docs/agent-installation.md).

## Double authentification perdue

Un administrateur peut réinitialiser la double authentification d'un utilisateur depuis le hub (Réglages › Utilisateurs, fiche du compte). Si c'est l'unique administrateur qui a perdu ses facteurs et ses codes de secours :

```sh
docker compose exec relais-hub relais-hub reset-2fa <email>
```

Au prochain accès, le compte doit inscrire un nouveau facteur.

## Sauvegarde

**La clé maîtresse n'est jamais dans une archive.** Sans elle, une archive est inutilisable : ni la base ni les fichiers ne se déchiffrent. La garder à part, hors de la machine et hors du volume de sauvegarde (coffre de mots de passe).

Le hub se sauvegarde lui-même dans le volume `relais_backup` (`/backup` dans le conteneur, `RELAIS_BACKUP_DIR`) : une archive ZIP complète par sauvegarde (base copiée à chaud, bibliothèque, enregistrements, scripts, éléments des sources), nommée `relais_backup_v<version>_<date>.zip`, la date en UTC quel que soit le fuseau du hub. Les archives gardées : les 7 dernières par défaut ; les plus anciennes sont retirées et chaque retrait est inscrit au journal (`0` : tout garder). Un échec est notifié aux administrateurs.

La planification se règle dans **Réglages › Données**, carte « Sauvegardes », dans le fuseau du hub : jamais, toutes les heures, toutes les 6 h ou 12 h (à partir d'une heure), chaque jour à une heure, chaque semaine un jour à une heure, ou « Personnalisé » avec une expression cron à cinq champs (minute, heure, jour du mois, mois, jour de la semaine ; `*`, listes, intervalles et pas ; noms anglais des mois et des jours, `jan`, `mon`… ; alias `@hourly`, `@daily`, `@midnight`, `@weekly`, `@monthly`, `@yearly`). La prochaine exécution s'affiche sous le champ. Par défaut : chaque jour à 03:00. Un hub arrêté pendant une échéance sauvegarde une fois à son redémarrage. La même page liste les archives et les télécharge, en clair ou scellées par une phrase de passe de 12 caractères au moins (AES-256, à ouvrir avec 7-Zip, Keka ou bsdtar ; ce format fixe une dérivation de clé faible, PBKDF2-SHA1 à 1 000 tours : seule la longueur de la phrase protège l'archive).

En ligne de commande, hub en marche (pour un cron de l'hôte) :

```sh
docker exec relais-hub relais-hub backup     # crée une archive, applique la rétention, imprime son nom
docker exec relais-hub relais-hub backups    # liste les archives
```

Pour garder les archives sur un disque de l'hôte, remplacer `relais_backup:/backup` dans `docker-compose.yml` par un dossier de l'hôte (`/srv/relais-backup:/backup`) appartenant à l'uid 10001 (`chown 10001:10001 /srv/relais-backup`).

Les copies de travail des sources (`sources/extraits`) ne sont pas sauvegardées : la prochaine synchronisation les refait.

## Restaurer une archive

La restauration se fait **hub arrêté**, avec la **même clé maîtresse** dans `.env` (une archive faite avec une autre clé est refusée). Pour une archive du volume de sauvegarde :

```sh
docker compose stop relais-hub
docker compose run --rm relais-hub restore /backup/relais_backup_v0.7.0_2026.12.03_02.00.00.zip --force
docker compose start relais-hub
```

Pour une archive téléchargée, la monter dans le conteneur (fichier lisible par l'uid 10001 du conteneur : `chmod 644 archive.zip`) ; une archive scellée demande son mot de passe, lu dans un fichier (ici sur l'entrée standard) :

```sh
docker compose stop relais-hub
docker compose run --rm -T -v "$PWD/archive.zip:/restore.zip:ro" relais-hub restore /restore.zip --force --password-file /dev/stdin < mot-de-passe.txt
docker compose start relais-hub
```

`--force` n'est nécessaire que si le volume contient déjà des données : sans lui, rien n'est touché. **Rien n'est supprimé** : l'état en place est déplacé dans `avant-restauration-<date>` du volume `relais_data`. Avant de toucher au volume, la restauration vérifie l'archive (marqueur, clé, sommes de chaque fichier, intégrité de la base). Une archive d'un hub plus récent est refusée : installer au moins la version indiquée. Une archive d'un hub plus ancien est acceptée ; ses données migrent au démarrage.

## Scripts, fichiers et identifiants

> Depuis la 0.5.0, le hub signe, publie et lance les scripts, garde l'historique des exécutions et met à jour l'agent (accès sortant à `api.github.com` pour lister les versions). Voir [`docs/signature.md`](docs/signature.md) et [`docs/scripts.md`](docs/scripts.md).

**Fichiers d'un site.** Chaque site a son propre arbre de dossiers, créé au premier besoin, qui s'ouvre depuis l'onglet Fichiers de la fiche du site ; la Bibliothèque ne montre aucun dossier de site. Les droits sont ceux du site : un technicien ne voit, ne lit et ne remplit que les dossiers de ses sites, et un fichier d'un site ne part que vers un boîtier de ce site. Les configurations sauvegardées y sont rangées en fichiers (dossier sensible « Configurations ») : voir [`docs/connexions-et-configurations.md`](docs/connexions-et-configurations.md).

**Dossier des résultats.** Les fichiers qu'un script dépose avec la destination « bibliothèque » arrivent dans un dossier de la Bibliothèque. Par défaut, c'est un dossier « Résultats » à la racine, créé au premier usage. Pour en choisir un autre, un administrateur ouvre le dossier voulu dans la Bibliothèque et utilise « Ranger ici les résultats des scripts » (réglage `dossier_resultats`). La destination « site » range à la racine des fichiers du site du boîtier.

**Identifiants.** Les identifiants que les scripts utilisent pour se connecter aux équipements (utilisateur, mot de passe, mot de passe `enable`, clé SSH, communauté SNMP) appartiennent à un site et se gèrent dans l'onglet Identifiants de la fiche du site ; il n'y a plus d'identifiant global. Les valeurs sont chiffrées avec la clé maîtresse et ne sont jamais réaffichées. Seul un administrateur crée, modifie ou retire un identifiant, et chacune de ces actions demande l'élévation (second facteur récent). Un technicien ne voit que les noms des identifiants de ses sites, pour les choisir au lancement d'un script. Ils sont inclus dans les sauvegardes, chiffrés ; la clé maîtresse n'y est toujours pas.

**Accès.** Un compte `technicien` a accès à tous les sites, ou à certains : sites choisis un à un, ou groupes de sites (Sites › Groupes). Un site ajouté à un groupe est ouvert d'office aux comptes qui ont ce groupe ; un accès retiré ferme aussitôt les terminaux et les rebonds concernés. L'onglet Accès de la fiche d'un site dit qui y a accès, et par où.

## Mise à jour

Modifier la ligne `image:` de `docker-compose.yml` (version épinglée, jamais `latest` ; les versions sont listées dans les Releases GitHub, tags `hub-X.Y.Z`), puis :

```sh
docker compose up -d
```

La clé maîtresse et le volume `relais_data` ne changent pas.

### Montée vers la 0.7.0

**Sauvegarder avant** : `docker exec relais-hub relais-hub backup`, et garder l'archive. Pour revenir en arrière, restaurer cette archive avec l'image 0.6.1 : une archive faite par un hub 0.7.0 y est refusée.

Au premier démarrage, les migrations s'appliquent seules et **rien n'est supprimé** :

- l'inventaire du matériel du client (équipements, candidats, stockage, versions de configurations) est retiré de l'interface ; ses tables sont gardées, renommées `archive_*` ;
- chaque configuration gardée est convertie en fichier du site de l'époque, dans le dossier « Configurations » (les configurations « à classer » ou sans site vont dans le dossier des résultats, visibles des seuls administrateurs) ; la conversion reprend où elle s'était arrêtée si le hub est coupé ;
- chaque adresse déclarée sur un équipement ou un site devient une adresse déclarée de chaque boîtier concerné (boîtier de l'équipement, ou chaque boîtier du site) : aucun identifiant ne cesse de pouvoir partir ;
- chaque identifiant global employé est copié dans les sites qui l'ont employé ; les autres attendent dans la carte « À ranger » de la liste des sites (administrateurs) ;
- le site par défaut est créé, et les boîtiers sans site y sont rangés ;
- l'ancien intervalle de sauvegarde devient une planification équivalente.

Les anciennes adresses (`/equipment…`, `/configs…`, `/credentials`, `/profile`, `/users`, `/settings/storage`…) redirigent vers leur nouvelle place ; une configuration n'est jamais servie par une redirection. Les boîtiers en agent 0.6.1 restent utilisables ; ce qui demande l'agent 0.7.0 affiche « Agent à mettre à jour ».

### Rebond SSH

À partir de la version qui apporte le rebond SSH, le `docker-compose.yml` publie aussi `2222:2222` : reprendre cette ligne du fichier du tag, puis ouvrir `2222/tcp` sur le pare-feu (ou mettre `RELAIS_SSH_LISTEN=off` pour ne pas l'utiliser).

## Mise à jour depuis 0.1

1. Ajouter à `.env` `RELAIS_PUBLIC_URL` et `RELAIS_WG_ENDPOINT` (point 2), et `RELAIS_HOST_NETWORKS` si on veut la détection des chevauchements. `RELAIS_AGENT_URL` devient l'URL de secours : la laisser telle quelle.
2. Récupérer le `docker-compose.yml` du tag `hub-0.2.0` (il publie le port UDP 51820 et ajoute le volume de sauvegarde `relais_backup`) et ouvrir ce port sur le pare-feu.
3. `docker compose up -d`. Les données migrent seules ; le PIN technicien unique des réglages disparaît au profit d'un PIN par utilisateur.
4. Se reconnecter : tout compte existant doit inscrire un second facteur avant d'accéder au hub.
5. Dans le hub, ouvrir les réglages réseau pour choisir le réseau du tunnel, puis mettre à jour les agents (`docs/agent-installation.md`) : les boîtiers déjà appairés reçoivent leur configuration WireGuard à leur prochaine connexion.
