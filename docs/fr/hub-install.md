[English](../en/hub-install.md) · **Français**

# Installer le hub

Le hub est un conteneur Docker. Il chiffre tout ce qu'il garde avec une clé maîtresse que vous lui donnez. Il sert l'interface web derrière votre proxy TLS. Il tient lui-même le tunnel WireGuard des boîtiers, sans module noyau ni privilège sur l'hôte.

## Prérequis

- Un serveur Linux avec Docker Engine et Docker Compose v2.
- Un nom DNS, ici `relais.example.com`, qui pointe **directement** sur l'adresse publique du serveur. Ni proxy HTTP ni CDN devant : le tunnel et le rebond SSH n'y passent pas.
- Un proxy inverse TLS sur le serveur. Son certificat doit être reconnu par les navigateurs **et par Debian** : les boîtiers le vérifient.
- Trois ports ouverts vers le serveur, sur son pare-feu et sur le routeur devant lui :

| Port | Usage |
|---|---|
| `443/tcp` | interface web, appairage et lien de secours des boîtiers, par le proxy |
| `51820/udp` | tunnel WireGuard des boîtiers, publié par le conteneur |
| `2222/tcp` | rebond SSH des techniciens (`ssh -J`), publié par le conteneur |

Le port `8470/tcp` du conteneur (interface web) n'est joint que par le proxy. Le port `8444/tcp` (agents, dans le tunnel) n'est jamais publié.

## 1. Fichiers

```sh
mkdir relais && cd relais
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.35.1/docker-compose.yml
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.35.1/.env.example
curl -fL --create-dirs -o deploy/hub/screen-seccomp.json https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.35.1/deploy/hub/screen-seccomp.json
cp .env.example .env
chmod 600 .env
echo "RELAIS_MASTER_KEY=$(openssl rand -base64 32)" >> .env
```

Sans `openssl` : `docker run --rm ghcr.io/ops-lorva/relais-hub:1.35.1 genkey` imprime une clé.

**Copiez tout de suite la clé maîtresse hors du serveur**, dans un coffre de mots de passe. Sans elle, plus rien ne se relit : base, bibliothèque, enregistrements, scripts, secrets. Aucune sauvegarde ne se restaure non plus. Elle n'est jamais dans une archive de sauvegarde.

Recommandé : gardez la clé hors de `.env`, en secret Docker lu par `RELAIS_MASTER_KEY_FILE`. La variable reste dans l'environnement du conteneur, que `docker inspect` affiche ; le secret est un fichier monté en lecture seule dans `/run/secrets`.

```sh
openssl rand -base64 32 > relais_master_key.txt
sudo chown 10001 relais_master_key.txt && sudo chmod 600 relais_master_key.txt
```

Puis, dans `docker-compose.yml`, décommentez les lignes `secrets:` de `relais-hub` et de la fin du fichier, et la ligne `RELAIS_MASTER_KEY_FILE: /run/secrets/relais_master_key` ; laissez `RELAIS_MASTER_KEY` hors de `.env` (les deux variables s'excluent). L'uid 10001 est le compte du hub dans le conteneur : Compose monte le fichier avec le propriétaire et les droits qu'il a sur le serveur.

## 2. Configuration

Éditez `.env`. Une seule valeur est à remplir pour tout hub :

```sh
RELAIS_PUBLIC_URL=https://relais.example.com
```

C'est l'adresse que voient les navigateurs. Les liens d'invitation, les notifications, les passkeys et la commande d'appairage d'un nouveau boîtier en dépendent. Le hub en déduit aussi deux réglages, à ne remplir que pour une autre valeur :

- `RELAIS_WG_ENDPOINT` : `hôte:port` UDP que les boîtiers joignent pour le tunnel. Par défaut l'hôte de `RELAIS_PUBLIC_URL` et le port `RELAIS_WG_PORT`. Donnez-le si ce nom passe par un proxy HTTP ou un CDN, qui ne transportent pas l'UDP. `off` : pas de tunnel, tout passe par le lien de secours.
- `RELAIS_AGENT_URL` : le lien de secours des boîtiers (WebSocket en HTTPS), quand l'UDP est bloqué chez le client. Par défaut `<RELAIS_PUBLIC_URL>/agent/v1` si elle est en `https`.

`RELAIS_TRUSTED_PROXIES` se règle à l'étape 3, une fois le proxy en place.

Pour que le hub propose un réseau de tunnel qui ne chevauche pas ceux du serveur :

```sh
echo "RELAIS_HOST_NETWORKS=$(ip -4 -o addr show scope global | awk '{print $4}' | python3 -c 'import sys,ipaddress;print(",".join(str(ipaddress.ip_interface(l.strip()).network) for l in sys.stdin if l.strip()))')" >> .env
```

Toutes les variables :

| Variable | Défaut | Rôle |
|---|---|---|
| `RELAIS_MASTER_KEY` | — | clé maîtresse, 32 octets en base64 ; obligatoire |
| `RELAIS_MASTER_KEY_FILE` | — | fichier qui contient la clé (secret Docker, recommandé), à la place de la précédente |
| `RELAIS_PUBLIC_URL` | voir plus bas | adresse publique du hub |
| `RELAIS_WEBAUTHN_RP_ID` | hôte de `RELAIS_PUBLIC_URL` | identifiant des passkeys |
| `RELAIS_WG_ENDPOINT` | hôte de `RELAIS_PUBLIC_URL`, port `RELAIS_WG_PORT` | `hôte:port` UDP public du tunnel ; `off` le désactive |
| `RELAIS_WG_PORT` | `51820` | port UDP du tunnel dans le conteneur |
| `RELAIS_HOST_NETWORKS` | vide | réseaux du serveur à éviter pour le tunnel |
| `RELAIS_AGENT_URL` | `<RELAIS_PUBLIC_URL>/agent/v1` en `https`, sinon `http://relais-hub:8444/agent/v1` | lien de secours donné aux boîtiers ; `https://` en production |
| `RELAIS_TRUSTED_PROXIES` | vide | proxies dont le hub croit `X-Forwarded-For` et `X-Forwarded-Proto` |
| `RELAIS_SSH_LISTEN` | `:2222` | écoute du rebond SSH ; `off` le coupe |
| `RELAIS_SSH_HOST` | hôte public, port d'écoute | nom et port publics du rebond, s'ils diffèrent |
| `RELAIS_COOKIE_SECURE` | `true` | cookies en HTTPS seulement ; `false` pour un essai en HTTP |
| `RELAIS_AUDIT_STDOUT` | `true` | chaque ligne du journal d'audit écrite aussi sur la sortie standard en une ligne JSON, `"type":"relais.audit"` en tête (heure RFC 3339, action, acteur, boîtier, détail ; jamais de secret), pour un collecteur de journaux ; `false` la coupe |
| `RELAIS_LISTEN` | `:8470` | écoute de l'interface web |
| `RELAIS_AGENT_LISTEN` | `:8444` | écoute des agents dans le tunnel |
| `RELAIS_DATA_DIR` | `/data` | données (volume `relais_data`) |
| `RELAIS_BACKUP_DIR` | `/backup` | archives de sauvegarde (volume `relais_backup`) |
| `RELAIS_MAX_UPLOAD` | `4294967296` | plus gros envoi dans la bibliothèque, en octets |
| `RELAIS_SCREEN_MAX` | `4` | écrans web d'équipements simultanés, environ 250 Mo chacun ; augmentez le `mem_limit` de `relais-screen` avec |
| `RELAIS_OUI_URL` | registre de l'IEEE | liste publique des préfixes MAC, téléchargée une fois par mois pour nommer les fabricants ; `off` : aucun téléchargement |
| `RELAIS_AGENT_APT_URL`, `RELAIS_AGENT_APT_KEY_FILE` | dépôt officiel | dépôt APT signé qui authentifie les paquets de l'agent |
| `TZ` | `Europe/Paris` | fuseau des journaux du conteneur |

Précisions :

- `RELAIS_PUBLIC_URL` absente : le hub prend le schéma et l'hôte de `RELAIS_AGENT_URL` s'il est en `https`, sinon l'adresse du navigateur ; le tunnel reste alors désactivé tant que `RELAIS_WG_ENDPOINT` est vide. Une adresse en `https://` ne reçoit jamais `--insecure-http` dans la commande d'appairage.
- Changer `RELAIS_WEBAUTHN_RP_ID` rend inutilisables les passkeys déjà inscrites.
- `RELAIS_WG_PORT` se change avec la ligne `ports:` du compose.
- `RELAIS_AGENT_APT_URL` et `RELAIS_AGENT_APT_KEY_FILE` ne servent qu'à publier vos propres paquets de l'agent.
- L'interface et les dates écrites dans les notifications suivent le fuseau choisi dans Réglages › Boîtiers, pas `TZ`.
- Le port du rebond et son adresse publiée se changent aussi dans Réglages › Tunnel et rebond. La valeur enregistrée passe devant la variable. Gardez le même numéro des deux côtés de `ports:` (`"2522:2522"`).

## 3. Proxy inverse et TLS

Le proxy termine TLS et transmet tout au port `8470` du conteneur. Pour un proxy installé sur le serveur, décommentez dans `docker-compose.yml` :

```yaml
      - "127.0.0.1:8470:8470"
```

Ce que le proxy doit faire, quel qu'il soit :

- servir `https://relais.example.com` avec un certificat valide ; rediriger `http://` vers `https://` ;
- transmettre **tous** les chemins, en gardant l'en-tête `Host` ;
- poser `X-Forwarded-For` (adresse du poste) et `X-Forwarded-Proto: https` ;
- laisser passer les WebSockets (terminaux, suivi des scripts, lien de secours `/agent/v1`), sans délai d'inactivité court ;
- accepter des envois jusqu'à `RELAIS_MAX_UPLOAD` (4 Gio par défaut, pour les images système) ;
- ne mettre **aucune** authentification devant `/api/v1/pairing` et `/agent/v1` : les boîtiers s'y authentifient eux-mêmes.

Le tunnel (`51820/udp`) et le rebond SSH (`2222/tcp`) ne passent jamais par le proxy : le compose les publie directement. Le rebond limite les essais par adresse source. Ne le mettez pas derrière un relais TCP qui masque l'adresse du poste.

Déclarez ensuite le proxy au hub, dans `.env`. Avec un proxy sur le serveur qui joint `127.0.0.1:8470`, le hub voit la passerelle du réseau du compose :

```sh
docker network inspect relais_default --format '{{(index .IPAM.Config 0).Subnet}}'
# par exemple 172.18.0.0/16
echo "RELAIS_TRUSTED_PROXIES=172.18.0.0/16" >> .env
```

Ce réseau existe une fois le hub démarré (étape 4) : posez la valeur, puis relancez `docker compose up -d`. Avec un proxy dans un conteneur, mettez le réseau Docker qu'il partage avec le hub. N'y mettez que des proxies que vous tenez.

Sans ce réglage, tous les postes semblent venir du proxy :

- les limites d'essais (connexion, second facteur, appairage) sont partagées : un seul poste bloque tout le monde ;
- le journal note l'adresse du proxy ;
- la commande d'appairage affichée par le hub commence par `http://`.

## 4. Démarrage

```sh
docker compose up -d
docker compose ps
docker compose logs relais-hub | grep "jeton d'installation" | tail -n 1
```

Tant qu'aucun administrateur n'existe, le jeton d'installation change à chaque redémarrage : prenez la dernière ligne.

## 5. Première installation

Ouvrez `https://relais.example.com/setup`, collez le jeton, puis :

1. **Compte** administrateur : adresse e-mail, mot de passe de 12 caractères au moins.
2. **Double authentification** : une application TOTP ou une passkey. Notez les codes de secours hors du serveur.
3. **Réseau WireGuard** : acceptez le réseau proposé (il évite `RELAIS_HOST_NETWORKS`) ou choisissez-en un.
4. **Wi‑Fi du boîtier** : nom et mot de passe du Wi‑Fi de gestion, le même pour tout le parc.

L'installation crée aussi le **site par défaut** (« Bureau »). Les boîtiers qui ne sont pas encore chez un client y arrivent. Il se renomme, mais ne se supprime pas.

Ensuite :

- Mon compte › Accès terrain : votre identifiant court, votre PIN (8 à 12 chiffres) et votre clé SSH publique. La carte « Rebond SSH » donne l'empreinte de la clé du hub, à vérifier au premier `ssh -J`.
- Réglages › Notifications : serveur de mail, pour les invitations et les alertes.
- Réglages › Utilisateurs : invitez les techniciens (lien à usage unique, 72 h) et limitez-les à leurs sites.

Vérifiez le proxy : un échec de connexion volontaire doit apparaître dans Activité › Journal avec l'adresse de votre poste, pas celle du proxy.

## 6. Sauvegardes

Le hub se sauvegarde lui-même dans le volume `relais_backup`. Chaque archive est un ZIP complet (base, bibliothèque, enregistrements, scripts, photos de baies, images d'équipements, paquets de l'agent, captures, fichiers déposés par les exécutions) nommé `relais_backup_v<version>_<date>.zip`. Par défaut : chaque jour à 03:00, 7 archives gardées. Le rythme se règle dans Réglages › Données, carte « Sauvegardes » (heure, jour, ou expression cron) ; le changer redemande le second facteur. Chaque nouvelle archive est relue avec les contrôles d'une restauration ; une archive abîmée est renommée `.zip.incomplet` et signalée comme un échec de sauvegarde. Baisser le nombre d'archives gardées, et les archives retirées par cette rétention, envoient aux administrateurs la notification « Sauvegardes retirées ou rétention réduite » (cochée par défaut).

```sh
docker compose exec relais-hub relais-hub backup    # une archive maintenant
docker compose exec relais-hub relais-hub backups   # liste des archives
```

Copiez les archives hors du serveur. Pour les écrire sur un disque de l'hôte, remplacez `relais_backup:/backup` dans `docker-compose.yml` par un dossier qui appartient à l'uid 10001 :

```sh
sudo install -d -o 10001 -g 10001 -m 0700 /srv/relais-backup
# docker-compose.yml : - /srv/relais-backup:/backup
docker compose up -d
```

Une archive se télécharge aussi depuis Réglages › Données :

- en clair ;
- ou scellée par une phrase de passe de 12 caractères au moins (ZIP AES-256). La phrase seule la protège : choisissez-la longue.

## 7. Restaurer

Hub arrêté, avec **la même clé maîtresse** dans `.env` :

```sh
docker compose stop relais-hub
docker compose run --rm relais-hub restore /backup/relais_backup_v1.0.1_2026.12.05_03.00.00.zip --force
docker compose start relais-hub
```

Archive téléchargée, scellée ou non. Elle doit être lisible par l'uid 10001 (`chmod 644 archive.zip`) :

```sh
docker compose stop relais-hub
docker compose run --rm -T -v "$PWD/archive.zip:/restore.zip:ro" relais-hub \
  restore /restore.zip --force --password-file /dev/stdin < phrase.txt
docker compose start relais-hub
```

- L'archive est vérifiée avant que rien ne bouge.
- L'état en place est déplacé dans `avant-restauration-<date>` du volume, jamais supprimé.
- `--force` n'est utile que si le volume contient déjà des données.
- Une archive d'un hub plus récent est refusée.
- Les sessions web sont fermées : chacun se reconnecte. Les clés d'API restent valables.

L'archive ne suffit pas seule. Gardez avec elle, hors du serveur : la clé maîtresse, `.env` et `docker-compose.yml`, la configuration du proxy inverse et du TLS, la clé de signature hors ligne si vous en utilisez une, et la phrase de passe d'une archive scellée. Restaurez derrière les mêmes `RELAIS_PUBLIC_URL` et `RELAIS_WEBAUTHN_RP_ID` : sur d'autres, les passkeys ne fonctionnent plus.

Restauration interrompue (processus tué, serveur redémarré) : le hub refuse de démarrer et le dit :

```text
restore interrupted: the data folder /data is incomplete, the hub will not start on it; run again: relais-hub restore <archive> --force (previous data kept in /data/avant-restauration-<date>; …)
```

Relancez le même `restore … --force`. Rien n'est perdu : les données d'avant la première tentative restent dans le dossier indiqué.

## 8. Mise à jour

Sauvegardez, changez la version de la ligne `image:` de `docker-compose.yml` (jamais `latest`), puis :

```sh
docker compose exec relais-hub relais-hub backup
docker compose pull && docker compose up -d
```

Les migrations s'appliquent au démarrage. Ce qui change d'une version à l'autre : [Mise à jour](upgrade.md).

Le fichier compose fait tourner le hub sans aucune capacité (`cap_drop: [ALL]`), sans gain de privilège (`no-new-privileges`), sur une racine en lecture seule (`read_only: true`) avec `/tmp` en mémoire, et 1024 tâches au plus (`pids_limit`). Gardez ces lignes si vous adaptez le fichier. Pas de limite de mémoire par défaut, les envois à la bibliothèque allant jusqu'à `RELAIS_MAX_UPLOAD` ; `mem_limit: 2g` la borne s'il le faut.

## Second facteur perdu

Un admin réinitialise celui d'un autre compte dans Réglages › Utilisateurs. Pour le seul administrateur :

```sh
docker compose exec relais-hub relais-hub reset-2fa admin@example.com
```

Suite : [Installer un boîtier](box-install.md).
