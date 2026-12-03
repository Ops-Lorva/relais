<p align="center"><a href="README.md">English</a> · <b>Français</b> · <a href="README.es.md">Español</a></p>

# Relais

**Un hub auto-hébergé et un petit agent pour boîtier Raspberry Pi, qui permettent à un technicien à distance d'atteindre les équipements d'un site client (console série, SSH/Telnet, réseau) grâce à un boîtier posé sur place.**

Un boîtier Relais est installé sur site, par n'importe qui, et branché au réseau du client et aux ports console série de ses commutateurs et routeurs. Il appelle votre hub. Depuis un navigateur, vos techniciens travaillent à distance : ils ouvrent ces consoles, gardent la trace de chaque session et partagent les fichiers et scripts utiles — sans VPN vers le réseau du client et sans y ouvrir le moindre port entrant.

---

## Fonctionnement

Relais se compose de deux pièces :

| | Rôle |
|---|---|
| **Le hub** (`relais-hub`) | Un conteneur Docker sur un serveur que vous maîtrisez. Interface web, comptes, sites, bibliothèque de fichiers, catalogue de scripts, enregistrements de sessions. Tout ce qu'il stocke est chiffré par une clé maîtresse que vous fournissez. |
| **L'agent** (`relais-agent`) | Un binaire Linux statique (arm64, armv7, amd64) sur le boîtier. Il s'appaire une fois au hub, puis garde une connexion sortante ouverte et relaie les consoles série USB qui y sont branchées. |

**C'est toujours le boîtier qui appelle le hub, jamais l'inverse.** Rien n'est ouvert en entrée sur le réseau du client.

```
   Technicien (navigateur)
          │  HTTPS
          ▼
  ┌──────────────────┐      proxy inverse (TLS)
  │    relais-hub    │◄──── :8470  interface web, /api/v1/pairing, /agent/v1
  │ (Docker, SQLite, │
  │ données chiffrées│
  └──────────────────┘
          ▲
          │  WebSocket ouvert par le boîtier (sortant uniquement)
          │
  ┌───────┴──────────┐   site client
  │   relais-agent   │──── série USB ──► ports console commutateur / routeur
  │  (Raspberry Pi)  │──── Ethernet  ──► réseau du client
  └──────────────────┘
```

Le protocole entre l'agent et le hub est décrit dans [`docs/protocole-agent.md`](docs/protocole-agent.md).

## Fonctionnalités

Ce qui est livré aujourd'hui :

| Domaine | Description |
|---|---|
| **Parc** | Liste des boîtiers avec état en ligne, site, adresses détectées, passerelle et profil réseau ; fiche par boîtier |
| **Appairage** | Code à usage unique créé dans le hub (valable 24 h), `relais-agent appairer` sur le boîtier |
| **Consoles série dans le navigateur** | Terminal (xterm.js) sur tout adaptateur série USB d'un boîtier ; identifiants de port stables (`console1`…) qui suivent l'adaptateur, pas la prise USB ; 9600 bauds 8N1 |
| **Enregistrement des sessions** | Chaque session console est enregistrée, chiffrée, listée et relisible dans le navigateur |
| **Sites et droits** | Boîtiers regroupés par site client ; comptes techniciens limités à certains sites, ou à tous |
| **Comptes** | Rôles `admin` et `technicien`, e-mail et mot de passe (argon2id), clés SSH publiques sur le profil |
| **Bibliothèque de fichiers** | Dossiers et fichiers (firmwares, configurations…), chiffrés au repos, traités en flux à l'envoi |
| **Catalogue de scripts** | Import de scripts avec manifeste, versionnés et stockés chiffrés (catalogue seul : l'exécution n'est pas encore livrée) |
| **Réglages des boîtiers** | Fuseau horaire, NTP, DNS de secours, Wi-Fi de gestion et code PIN technicien, versionnés et poussés aux boîtiers connectés (stockés sur le boîtier, pas encore appliqués) |
| **Journal** | Connexions, appairages, changements de réglages et actions d'administration |

## Installation

### Hub (Docker)

Prérequis : Docker avec Compose v2, et un nom de domaine servi en HTTPS par un proxy inverse (Traefik, Caddy, nginx…) qui joint le port 8470 du conteneur.

```sh
mkdir relais && cd relais
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-0.1.1/docker-compose.yml
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-0.1.1/.env.example
cp .env.example .env && chmod 600 .env
echo "RELAIS_MASTER_KEY=$(openssl rand -base64 32)" >> .env
# éditer .env : RELAIS_AGENT_URL=https://relais.example.com/agent/v1
docker compose up -d
docker compose logs relais-hub | grep "jeton d'installation" | tail -n 1
```

Ouvrir ensuite `https://relais.example.com/setup`, coller le jeton d'installation et créer le premier administrateur. L'image `ghcr.io/ops-lorva/relais-hub` est publique.

**Sauvegarder la clé maîtresse hors du serveur.** Sans elle, la bibliothèque, les enregistrements, les scripts et les secrets des réglages ne se relisent plus.

Procédure complète, proxy inverse et mises à jour : [`INSTALL.md`](INSTALL.md).

### Agent (sur le boîtier)

Sur le boîtier, en root, avec un code d'appairage créé dans le hub (Boîtiers, Ajouter) :

```sh
curl -fsSL https://raw.githubusercontent.com/Ops-Lorva/relais/main/deploy/install.sh \
  | sudo sh -s -- --hub https://relais.example.com --code XXXX-XXXX
```

Le script télécharge l'agent de la dernière Release `agent-X.Y.Z`, le vérifie avec `SHA256SUMS`, crée l'utilisateur `relais` et l'unité systemd, appaire le boîtier et démarre le service. Le relancer met l'agent à jour. Options et installation manuelle : [`docs/agent-installation.md`](docs/agent-installation.md).

## Configuration

Le hub lit sa configuration dans l'environnement (`.env` avec Docker Compose).

| Variable | Défaut | Description |
|---|---|---|
| `RELAIS_MASTER_KEY` | — | Clé maîtresse, 32 octets en base64. Obligatoire, sauf si `RELAIS_MASTER_KEY_FILE` est définie |
| `RELAIS_MASTER_KEY_FILE` | — | Fichier contenant la clé maîtresse (secret Docker). Ne pas définir les deux |
| `RELAIS_AGENT_URL` | `http://relais-hub:8444/agent/v1` | URL donnée aux boîtiers à l'appairage ; derrière un proxy, `https://<hub>/agent/v1` |
| `RELAIS_TRUSTED_PROXIES` | vide | CIDR ou adresses des proxies inverses de confiance, séparés par des virgules. `X-Forwarded-For` n'est lu que venant d'eux, en retenant l'adresse la plus à droite qui n'est pas un proxy de confiance. Vide : l'en-tête est ignoré |
| `RELAIS_COOKIE_SECURE` | `true` | Cookies de session réservés à HTTPS. `false` seulement pour un essai en HTTP |
| `RELAIS_LISTEN` | `:8470` | Écoute de l'interface web et de l'API d'appairage |
| `RELAIS_AGENT_LISTEN` | `:8444` | Écoute réservée au tunnel des agents ; jamais publiée |
| `RELAIS_DATA_DIR` | `/data` | Dossier des données (base, fichiers chiffrés) |
| `RELAIS_BACKUP_DIR` | `/backup` | Archives de sauvegarde (volume à part) ; la clé maîtresse n'y est jamais. Restauration par `relais-hub restore`, voir [`INSTALL.md`](INSTALL.md) |
| `RELAIS_MAX_UPLOAD` | `4294967296` | Taille maximale d'un envoi dans la bibliothèque, en octets |
| `TZ` | `Europe/Paris` | Fuseau d'affichage des heures |

Sur le boîtier, l'agent lit `RELAIS_AGENT_STATE_DIR` (l'unité systemd fixe `/var/lib/relais`) : l'endroit où il garde son identité et les réglages reçus.

## Versions

Le hub et l'agent sont publiés séparément, chacun avec son tag :

| Tag | Publie |
|---|---|
| `hub-X.Y.Z` | Image Docker `ghcr.io/ops-lorva/relais-hub:X.Y.Z` |
| `agent-X.Y.Z` | Binaires de l'agent et `SHA256SUMS` dans la Release GitHub |

La version affichée par `relais-hub version` et `relais-agent version` vient du tag, injectée à la compilation (`-ldflags`). Il n'y a pas d'image `latest` : épingler la version dans `docker-compose.yml`.

## Sécurité

- Toutes les données stockées par le hub (bibliothèque, enregistrements, scripts, secrets des réglages) sont chiffrées par la clé maîtresse.
- Les mots de passe sont hachés en argon2id ; les vérifications simultanées sont plafonnées pour borner la mémoire.
- Connexion, installation et appairage sont limités en débit par adresse cliente (par /64 en IPv6). Derrière un proxy inverse, renseigner `RELAIS_TRUSTED_PROXIES`, sinon tous les clients partagent le compteur du proxy.
- Le boîtier n'ouvre que des connexions sortantes ; les agents s'authentifient par un jeton propre à chaque boîtier, délivré à l'appairage.

Pour signaler une faille, voir [`SECURITY.md`](SECURITY.md). Merci de ne pas ouvrir de ticket public.

## Développement

```sh
make test    # go vet et go test
make build   # bin/relais-hub
make image   # image Docker étiquetée à la version du hub
make agent   # binaires de l'agent et SHA256SUMS dans bin/
```

`make` passe par `scripts/go`, qui limite la machine à deux compilations simultanées. Go 1.27 ou plus récent.

## Feuille de route

À venir dans la 0.2, pas encore disponible :

- PIN technicien personnels (un par utilisateur, à la place du PIN unique des réglages du boîtier)
- Tunnel WireGuard entre boîtier et hub, servi par le hub lui-même
- Double authentification (TOTP, passkeys, codes de secours)
- Invitations par e-mail et notifications (e-mail, Discord, Slack, JSON signé)
- Interface en français, anglais et espagnol
- Fichiers de la bibliothèque envoyés sur un boîtier et servis à l'équipement en TFTP et HTTP
- Sources de scripts et de configurations (dépôts Git, dont un catalogue officiel)
- Sauvegarde et restauration du hub

Plus tard : exécution de scripts sur le boîtier, et shell du boîtier.

## Licence

MIT, voir [`LICENSE`](LICENSE).
