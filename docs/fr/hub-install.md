[English](../en/hub-install.md) · **Français**

# Installer le hub

Le hub est un conteneur Docker. Il chiffre tout ce qu'il garde avec une clé maîtresse que vous lui donnez, sert l'interface web derrière votre proxy TLS, et tient lui-même le tunnel WireGuard des boîtiers (aucun module noyau ni privilège sur l'hôte).

## Prérequis

- un serveur Linux avec Docker Engine et Docker Compose v2 ;
- un nom DNS, ici `relais.example.com`, qui pointe **directement** sur l'adresse publique du serveur (ni proxy HTTP ni CDN devant : le tunnel et le rebond SSH n'en passent pas) ;
- un proxy inverse TLS sur le serveur, avec un certificat reconnu par les navigateurs **et par Debian** (les boîtiers vérifient le certificat du hub) ;
- trois ports ouverts vers le serveur, sur son pare-feu et sur le routeur devant lui :

| Port | Usage |
|---|---|
| `443/tcp` | interface web, appairage et lien de secours des boîtiers, par le proxy |
| `51820/udp` | tunnel WireGuard des boîtiers, publié par le conteneur |
| `2222/tcp` | rebond SSH des techniciens (`ssh -J`), publié par le conteneur |

Le port `8470/tcp` du conteneur (interface web) n'est joint que par le proxy ; le port `8444/tcp` (agents, dans le tunnel) n'est jamais publié.

## 1. Fichiers

```sh
mkdir relais && cd relais
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.0.0/docker-compose.yml
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.0.0/.env.example
cp .env.example .env
chmod 600 .env
echo "RELAIS_MASTER_KEY=$(openssl rand -base64 32)" >> .env
```

Sans `openssl` : `docker run --rm ghcr.io/ops-lorva/relais-hub:1.0.0 genkey` imprime une clé.

**Copiez tout de suite la clé maîtresse hors du serveur** (coffre de mots de passe). Sans elle, la base, la bibliothèque, les enregistrements, les scripts et les secrets ne se relisent plus, et aucune sauvegarde ne se restaure. Elle n'est jamais dans une archive de sauvegarde.

## 2. Configuration

Éditez `.env`. Trois valeurs sont à remplir pour tout hub :

```sh
RELAIS_PUBLIC_URL=https://relais.example.com
RELAIS_WG_ENDPOINT=relais.example.com:51820
RELAIS_AGENT_URL=https://relais.example.com/agent/v1
```

- `RELAIS_PUBLIC_URL` : l'adresse que voient les navigateurs. Les liens d'invitation, les notifications, les passkeys et la commande d'appairage affichée pour un nouveau boîtier en dépendent (une adresse en `https://` n'y reçoit jamais `--insecure-http`).
- `RELAIS_WG_ENDPOINT` : `hôte:port` UDP que les boîtiers joignent pour le tunnel. Vide : pas de tunnel, tout passe par le lien de secours.
- `RELAIS_AGENT_URL` : le lien de secours des boîtiers (WebSocket en HTTPS), quand l'UDP est bloqué chez le client.

Puis, derrière le proxy (étape 3), `RELAIS_TRUSTED_PROXIES`.

Pour que le hub propose un réseau de tunnel qui ne chevauche pas ceux du serveur :

```sh
echo "RELAIS_HOST_NETWORKS=$(ip -4 -o addr show scope global | awk '{print $4}' | python3 -c 'import sys,ipaddress;print(",".join(str(ipaddress.ip_interface(l.strip()).network) for l in sys.stdin if l.strip()))')" >> .env
```

Toutes les variables :

| Variable | Défaut | Rôle |
|---|---|---|
| `RELAIS_MASTER_KEY` | — | clé maîtresse, 32 octets en base64 ; obligatoire, sauf `RELAIS_MASTER_KEY_FILE` |
| `RELAIS_MASTER_KEY_FILE` | — | fichier qui contient la clé (secret Docker) ; jamais les deux |
| `RELAIS_PUBLIC_URL` | schéma et hôte de `RELAIS_AGENT_URL` s'il est en `https` | adresse publique du hub, reprise dans les liens et la commande d'appairage ; absente, la commande prend l'adresse du navigateur |
| `RELAIS_WEBAUTHN_RP_ID` | hôte de `RELAIS_PUBLIC_URL` | identifiant des passkeys ; le changer rend les passkeys inscrites inutilisables |
| `RELAIS_WG_ENDPOINT` | vide | `hôte:port` UDP public du tunnel |
| `RELAIS_WG_PORT` | `51820` | port UDP du tunnel dans le conteneur ; à changer avec `ports:` du compose |
| `RELAIS_HOST_NETWORKS` | vide | réseaux du serveur à éviter pour le tunnel |
| `RELAIS_AGENT_URL` | `http://relais-hub:8444/agent/v1` | lien de secours donné aux boîtiers ; en `https://` en production |
| `RELAIS_TRUSTED_PROXIES` | vide | réseaux ou adresses des proxies dont le hub croit `X-Forwarded-For` et `X-Forwarded-Proto` |
| `RELAIS_SSH_LISTEN` | `:2222` | écoute du rebond SSH ; `off` le coupe |
| `RELAIS_SSH_HOST` | hôte de `RELAIS_PUBLIC_URL`, port d'écoute | nom et port publics du rebond, si différents |
| `RELAIS_COOKIE_SECURE` | `true` | cookies en HTTPS seulement ; `false` pour un essai en HTTP seulement |
| `RELAIS_LISTEN` | `:8470` | écoute de l'interface web |
| `RELAIS_AGENT_LISTEN` | `:8444` | écoute des agents dans le tunnel |
| `RELAIS_DATA_DIR` | `/data` | données (volume `relais_data`) |
| `RELAIS_BACKUP_DIR` | `/backup` | archives de sauvegarde (volume `relais_backup`) |
| `RELAIS_MAX_UPLOAD` | `4294967296` | plus gros envoi dans la bibliothèque, en octets |
| `RELAIS_AGENT_APT_URL`, `RELAIS_AGENT_APT_KEY_FILE` | dépôt officiel et sa clé | dépôt APT signé qui authentifie les paquets de l'agent ; seulement pour publier vos propres paquets |
| `TZ` | `Europe/Paris` | fuseau des journaux du conteneur ; l'interface suit le fuseau choisi dans Réglages › Boîtiers |

Le port du rebond et son adresse publiée se changent aussi dans Réglages › Tunnel et rebond ; la valeur enregistrée passe devant la variable. Gardez le même numéro des deux côtés de `ports:` (`"2522:2522"`).

## 3. Proxy inverse et TLS

Le proxy termine TLS et transmet tout au port `8470` du conteneur. Pour un proxy installé sur le serveur, décommentez dans `docker-compose.yml` :

```yaml
      - "127.0.0.1:8470:8470"
```

Ce que le proxy doit faire, quel qu'il soit :

- servir `https://relais.example.com` avec un certificat valide ; rediriger `http://` vers `https://` ;
- transmettre **tous** les chemins, en gardant l'en-tête `Host` ;
- poser `X-Forwarded-For` (adresse du poste) et `X-Forwarded-Proto: https` ;
- laisser passer les WebSockets (terminaux, suivi des scripts, lien de secours des boîtiers `/agent/v1`), sans délai d'inactivité court ;
- accepter des envois jusqu'à `RELAIS_MAX_UPLOAD` (4 Gio par défaut : images système dans la bibliothèque) ;
- ne mettre **aucune** authentification devant `/api/v1/pairing` et `/agent/v1` : les boîtiers s'y authentifient eux-mêmes.

Le tunnel (`51820/udp`) et le rebond SSH (`2222/tcp`) ne passent jamais par le proxy : le compose les publie directement. Le rebond limite les essais par adresse source : ne le mettez pas derrière un relais TCP qui masque l'adresse du poste.

Déclarez ensuite le proxy au hub, dans `.env`. Avec un proxy sur le serveur qui joint `127.0.0.1:8470`, le hub voit la passerelle du réseau du compose :

```sh
docker network inspect relais_default --format '{{(index .IPAM.Config 0).Subnet}}'
# par exemple 172.18.0.0/16
echo "RELAIS_TRUSTED_PROXIES=172.18.0.0/16" >> .env
```

Le réseau existe une fois le hub démarré (étape 4) : posez cette valeur, puis relancez `docker compose up -d`. Avec un proxy dans un conteneur, mettez le réseau Docker qu'il partage avec le hub. N'y mettez que des proxies que vous tenez. Sans ce réglage, tous les postes semblent venir du proxy : les limites d'essais (connexion, second facteur, appairage) sont partagées, un seul poste bloque tout le monde, le journal note l'adresse du proxy, et la commande d'appairage affichée par le hub commence par `http://`.

## 4. Démarrage

```sh
docker compose up -d
docker compose ps
docker compose logs relais-hub | grep "jeton d'installation" | tail -n 1
```

Le jeton d'installation change à chaque redémarrage tant qu'aucun administrateur n'existe : prenez la dernière ligne.

## 5. Première installation

Ouvrez `https://relais.example.com/setup`, collez le jeton, puis :

1. **Compte** administrateur : adresse e-mail, mot de passe de 12 caractères au moins ;
2. **Double authentification** : une application TOTP ou une passkey ; notez les codes de secours hors du serveur ;
3. **Réseau WireGuard** : acceptez le réseau proposé (il évite `RELAIS_HOST_NETWORKS`) ou choisissez-en un ;
4. **Wi‑Fi du boîtier** : nom et mot de passe du Wi‑Fi de gestion, le même pour tout le parc.

L'installation crée aussi le **site par défaut** (« Bureau »), où arrivent les boîtiers pas encore chez un client. Il se renomme, ne se supprime pas.

Ensuite :

- Mon compte › Accès terrain : votre identifiant court, votre PIN (8 à 12 chiffres) et votre clé SSH publique ; la carte « Rebond SSH » donne l'empreinte de la clé du hub, à vérifier au premier `ssh -J` ;
- Réglages › Notifications : serveur de mail, pour les invitations et les alertes ;
- Réglages › Utilisateurs : invitez les techniciens (lien à usage unique, 72 h), et limitez-les à leurs sites.

Vérifiez le proxy : un échec de connexion volontaire doit apparaître dans Activité › Journal avec l'adresse de votre poste, pas celle du proxy.

## 6. Sauvegardes

Le hub se sauvegarde lui-même dans le volume `relais_backup` : une archive ZIP complète (base, bibliothèque, enregistrements, scripts), `relais_backup_v<version>_<date>.zip`. Par défaut chaque jour à 03:00, 7 archives gardées. Le rythme se règle dans Réglages › Données, carte « Sauvegardes » (heure, jour, ou expression cron).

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

Une archive se télécharge aussi depuis Réglages › Données, en clair ou scellée par une phrase de passe de 12 caractères au moins (ZIP AES-256 : la phrase seule la protège, choisissez-la longue).

## 7. Restaurer

Hub arrêté, avec **la même clé maîtresse** dans `.env` :

```sh
docker compose stop relais-hub
docker compose run --rm relais-hub restore /backup/relais_backup_v1.0.0_2026.12.05_03.00.00.zip --force
docker compose start relais-hub
```

Archive téléchargée (lisible par l'uid 10001 : `chmod 644 archive.zip`), scellée ou non :

```sh
docker compose stop relais-hub
docker compose run --rm -T -v "$PWD/archive.zip:/restore.zip:ro" relais-hub \
  restore /restore.zip --force --password-file /dev/stdin < phrase.txt
docker compose start relais-hub
```

L'archive est vérifiée avant que rien ne bouge ; l'état en place est déplacé dans `avant-restauration-<date>` du volume, jamais supprimé. `--force` n'est utile que si le volume contient déjà des données. Une archive d'un hub plus récent est refusée.

## 8. Mise à jour

Sauvegardez, changez la version de la ligne `image:` de `docker-compose.yml` (jamais `latest`), puis :

```sh
docker compose exec relais-hub relais-hub backup
docker compose pull && docker compose up -d
```

Les migrations s'appliquent au démarrage. Ce qui change en 1.0 : [Mise à jour](upgrade.md).

## Second facteur perdu

Un admin réinitialise celui d'un autre compte dans Réglages › Utilisateurs. Pour le seul administrateur :

```sh
docker compose exec relais-hub relais-hub reset-2fa admin@example.com
```

Suite : [Installer un boîtier](box-install.md).
