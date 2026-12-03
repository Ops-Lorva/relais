# Installer le hub Relais

## Prérequis

Docker et Docker Compose v2, et un nom de domaine servi en HTTPS par un proxy (Traefik, Caddy, nginx…) qui joindra le port 8470 du conteneur.

## 1. Fichiers

Dans un dossier dédié (`relais/`), placer `docker-compose.yml` et `.env.example` de la version voulue (ici le tag `hub-0.1.1`) :

```sh
mkdir relais && cd relais
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-0.1.1/docker-compose.yml
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-0.1.1/.env.example
```

## 2. Configuration

```sh
cp .env.example .env
chmod 600 .env
echo "RELAIS_MASTER_KEY=$(openssl rand -base64 32)" >> .env
```

Sans `openssl`, remplacer `$(openssl rand -base64 32)` par `$(docker run --rm ghcr.io/ops-lorva/relais-hub:0.1.1 relais-hub genkey)`.

Éditer `.env` : renseigner `RELAIS_AGENT_URL` avec l'adresse publique du hub, par exemple `https://relais.example.com/agent/v1`.

**Sauvegarder la clé maîtresse hors du serveur** (coffre de mots de passe). Sans elle, la bibliothèque, les enregistrements, les archives de scripts et les secrets des réglages ne se relisent plus.

Variante secret Docker : mettre la clé dans un fichier, monter ce fichier en secret dans le service et définir `RELAIS_MASTER_KEY_FILE=/run/secrets/relais_master_key` à la place de `RELAIS_MASTER_KEY`.

## 3. Image

L'image `ghcr.io/ops-lorva/relais-hub` est publique : aucune connexion au registre n'est nécessaire. Sa version suit les tags `hub-X.Y.Z` du dépôt (`hub-0.1.1` → `ghcr.io/ops-lorva/relais-hub:0.1.1`).

## 4. Démarrage

```sh
docker compose up -d
docker compose ps
docker compose logs relais-hub | grep "jeton d'installation" | tail -n 1
```

Le jeton change à chaque redémarrage tant qu'aucun administrateur n'existe : prendre la dernière ligne.

## 5. Proxy

Le proxy doit joindre le service sur le port 8470 (décommenter `ports:` dans `docker-compose.yml` pour un proxy installé sur la machine, ou mettre le proxy sur le même réseau Docker). Le port 8444 reste interne.

**Proxies de confiance.** Le hub limite les essais de connexion (`/login`, `/setup`) et d'appairage (`/api/v1/pairing`) par adresse cliente (par /64 en IPv6). Derrière un proxy, toutes les requêtes arrivent de l'adresse du proxy : sans réglage, un seul client bloquerait la connexion pour tout le monde. Renseigner dans `.env` le ou les réseaux du proxy, en CIDR, séparés par des virgules :

```sh
RELAIS_TRUSTED_PROXIES=172.18.0.0/16
```

(pour Traefik dans Docker : le réseau Docker qu'il partage avec le hub, lu par `docker network inspect`). Le hub ne lit `X-Forwarded-For` que pour une connexion venue de ces réseaux, et retient l'adresse la plus à droite qui n'est pas un proxy de confiance. Vide par défaut : l'en-tête est ignoré. N'y mettre que des proxies que l'on contrôle, sinon n'importe qui choisit l'adresse comptée.

Si un proxy authentifiant (Authelia…) protège le hub, laisser passer **sans lui** `/api/v1/pairing` et `/agent/v1` : les boîtiers les appellent sans navigateur et s'authentifient eux-mêmes (code d'appairage, jeton d'agent).

## 6. Premier administrateur

Ouvrir `https://relais.example.com/setup`, saisir le jeton du point 4, l'adresse e-mail et un mot de passe de 12 caractères au moins.

## 7. Rattacher un boîtier

Dans le hub : Boîtiers, Ajouter, puis suivre `docs/agent-installation.md`.

## Mise à jour

Modifier la ligne `image:` de `docker-compose.yml` (version épinglée, jamais `latest` ; les versions sont listées dans les Releases GitHub, tags `hub-X.Y.Z`), puis :

```sh
docker compose up -d
```

La clé maîtresse et le volume `relais_data` ne changent pas.
