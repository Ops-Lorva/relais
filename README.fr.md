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
| **L'agent** (`relais-agent`) | Un binaire Linux statique (arm64, armv7, amd64) sur le boîtier. Il s'appaire une fois au hub, puis garde un tunnel WireGuard sortant vers lui, relaie les consoles série USB qui y sont branchées et sert aux équipements les fichiers préparés. |

**C'est toujours le boîtier qui appelle le hub, jamais l'inverse.** Rien n'est ouvert en entrée sur le réseau du client.

```
   Technicien (navigateur)
          │  HTTPS
          ▼
  ┌──────────────────┐      proxy inverse (TLS)
  │    relais-hub    │◄──── :8470  interface web, /api/v1/pairing, /agent/v1
  │ (Docker, SQLite, │
  │ données chiffrées│◄──── :51820/udp  WireGuard, servi par le processus du hub
  │ WireGuard)       │
  └──────────────────┘
          ▲
          │  tunnel WireGuard ouvert par le boîtier (sortant uniquement) ;
          │  WebSocket par l'URL publique en secours
  ┌───────┴──────────┐   site client
  │   relais-agent   │──── série USB ──► ports console commutateur / routeur
  │  (Raspberry Pi)  │──── Ethernet  ──► réseau du client
  └──────────────────┘
```

Le protocole entre l'agent et le hub est décrit dans [`docs/protocole-agent.md`](docs/protocole-agent.md).

## Fonctionnalités

Ce qui est livré aujourd'hui (hub 0.2, agent 0.2) :

| Domaine | Description |
|---|---|
| **Parc** | Liste des boîtiers avec état en ligne, site, adresses détectées, passerelle et profil réseau ; fiche par boîtier avec l'état du tunnel ; révocation d'un boîtier |
| **Appairage** | Code à usage unique créé dans le hub (valable 24 h) ; le boîtier reçoit son adresse de tunnel et sa configuration WireGuard |
| **Tunnel WireGuard** | Servi dans le processus du hub (un port UDP publié, aucun privilège, aucun module noyau sur l'hôte). Réseau du tunnel proposé sans chevaucher ceux de l'hôte, modifiable ensuite avec renumérotation des boîtiers un par un. Si l'UDP est bloqué, le boîtier passe par l'URL publique et réessaie le tunnel toutes les 5 minutes |
| **Consoles série dans le navigateur** | Terminal (xterm.js) sur tout adaptateur série USB d'un boîtier ; identifiants de port stables (`console1`…) qui suivent l'adaptateur, pas la prise USB ; 9600 bauds 8N1. Ouvrir un terminal demande un second facteur récent |
| **Enregistrement des sessions** | Chaque session console est enregistrée, chiffrée, listée et relisible dans le navigateur |
| **Double authentification** | Obligatoire pour tous les comptes : applications TOTP et passkeys (plusieurs par compte), codes de secours, connexion par passkey seule. Revalidation toutes les 15 minutes, par onglet, avant un terminal et les actions sensibles. Réinitialisation par un admin ou par `relais-hub reset-2fa` |
| **Comptes et invitations** | Rôles `admin` et `technicien` ; nouveaux utilisateurs invités par un lien à usage unique (72 h), envoyé par e-mail ; clés SSH publiques et langue sur le profil |
| **Sites et droits** | Boîtiers regroupés par site client ; comptes techniciens limités à certains sites, ou à tous |
| **Mode technicien sur le boîtier** | Chaque technicien a un identifiant court et un PIN personnel (tiré au hasard, ou choisi). Les boîtiers reçoivent la liste des techniciens autorisés sur leur site ; sur le boîtier, `relais-agent technicien` vérifie le PIN sur place, avec limite d'essais, et le hub journalise qui est entré |
| **Notifications** | E-mail SMTP et webhooks (Discord, Slack, JSON signé HMAC), avec bouton de test, file persistée et réessais ; chaque utilisateur choisit ses événements |
| **Bibliothèque de fichiers** | Dossiers et fichiers (firmwares, configurations…), chiffrés au repos, traités en flux à l'envoi |
| **Fichiers vers les équipements** | Un fichier de la bibliothèque se prépare sur un boîtier pour une durée choisie ; le boîtier le télécharge par le tunnel, vérifie SHA-512 et MD5, et le sert aux équipements en TFTP (port 69, avec un dossier de dépôt) et en HTTP (port 8069, lecture seule) |
| **Sources de scripts et de configurations** | Dépôts GitHub publics ou privés (jeton en lecture seule) et archives `tar.gz` en HTTPS, synchronisés à la demande et périodiquement ; affichés en lecture seule dans le catalogue de scripts et la bibliothèque, avec « Copier dans ma bibliothèque ». La source officielle de Relais est déclarée par défaut |
| **Catalogue de scripts** | Import de scripts avec manifeste, versionnés et stockés chiffrés (catalogue seul : l'exécution n'est pas encore livrée) |
| **Réglages des boîtiers** | Fuseau horaire, NTP, DNS de secours et Wi-Fi de gestion, versionnés et poussés aux boîtiers connectés (stockés sur le boîtier, pas encore appliqués) |
| **Sauvegarde et restauration** | Archive ZIP complète et autonome du hub (base, bibliothèque, enregistrements, sources), planifiée avec rétention, téléchargeable (scellée en AES-256 au choix), `relais-hub backup`, `backups` et `restore` ; la clé maîtresse n'y est jamais |
| **Langues** | Interface en français, anglais et espagnol, choisie sur le profil ; avant connexion, la langue du navigateur |
| **Journal** | Connexions, appairages, mode technicien, changements de réglages et actions d'administration |

## Installation

### Hub (Docker)

Prérequis : Docker avec Compose v2, un nom de domaine servi en HTTPS par un proxy inverse (Traefik, Caddy, nginx…) qui joint le port 8470 du conteneur, et un port UDP (51820) ouvert vers l'hôte pour le tunnel.

```sh
mkdir relais && cd relais
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-0.2.0/docker-compose.yml
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-0.2.0/.env.example
cp .env.example .env && chmod 600 .env
echo "RELAIS_MASTER_KEY=$(openssl rand -base64 32)" >> .env
# éditer .env : RELAIS_PUBLIC_URL, RELAIS_WG_ENDPOINT, RELAIS_AGENT_URL
docker compose up -d
docker compose logs relais-hub | grep "jeton d'installation" | tail -n 1
```

Ouvrir ensuite `https://relais.example.com/setup`, coller le jeton d'installation et suivre l'assistant : premier administrateur, second facteur, réseau du tunnel, Wi-Fi de gestion. L'image `ghcr.io/ops-lorva/relais-hub` est publique.

**Sauvegarder la clé maîtresse hors du serveur.** Sans elle, la bibliothèque, les enregistrements, les scripts et les secrets des réglages ne se relisent plus.

Procédure complète, proxy inverse, mise à jour depuis la 0.1, sauvegardes : [`INSTALL.md`](INSTALL.md).

### Agent (sur le boîtier)

Sur le boîtier, en root, avec un code d'appairage créé dans le hub (Boîtiers, Ajouter) :

```sh
curl -fsSL https://raw.githubusercontent.com/Ops-Lorva/relais/agent-0.2.0/deploy/install.sh \
  | sudo sh -s -- --version 0.2.0 --hub https://relais.example.com --code XXXX-XXXX
```

Le script télécharge l'agent de la Release `agent-0.2.0`, le vérifie avec `SHA256SUMS`, installe `wireguard-tools` et charge le module `wireguard`, crée l'utilisateur `relais` et l'unité systemd, appaire le boîtier et démarre le service. Le relancer met l'agent à jour. Pour que le code n'apparaisse pas dans `ps`, le passer dans `RELAIS_PAIRING_CODE` plutôt que par `--code`. Options et installation manuelle : [`docs/agent-installation.md`](docs/agent-installation.md).

## Configuration

Le hub lit sa configuration dans l'environnement (`.env` avec Docker Compose).

| Variable | Défaut | Description |
|---|---|---|
| `RELAIS_MASTER_KEY` | — | Clé maîtresse, 32 octets en base64. Obligatoire, sauf si `RELAIS_MASTER_KEY_FILE` est définie |
| `RELAIS_MASTER_KEY_FILE` | — | Fichier contenant la clé maîtresse (secret Docker). Ne pas définir les deux |
| `RELAIS_PUBLIC_URL` | schéma et hôte de `RELAIS_AGENT_URL` s'il est en `https` | URL publique du hub. Obligatoire derrière un proxy : les liens d'invitation et des notifications en dépendent |
| `RELAIS_WEBAUTHN_RP_ID` | hôte de `RELAIS_PUBLIC_URL` | Identifiant des passkeys (nom de domaine). Vide : passkeys désactivées |
| `RELAIS_WG_ENDPOINT` | vide | `hôte:port` UDP public du tunnel, tel que les boîtiers le joignent (DNS direct, ni proxy HTTP ni CDN). Vide : tunnel désactivé, les boîtiers passent par `RELAIS_AGENT_URL` |
| `RELAIS_WG_PORT` | `51820` | Port UDP du tunnel dans le conteneur |
| `RELAIS_HOST_NETWORKS` | vide | Réseaux de l'hôte (CIDR, séparés par des virgules), pour que le réseau de tunnel proposé ne les chevauche pas |
| `RELAIS_AGENT_URL` | `http://relais-hub:8444/agent/v1` | URL de secours donnée aux boîtiers, quand le tunnel ne monte pas ; derrière un proxy, `https://<hub>/agent/v1` |
| `RELAIS_TRUSTED_PROXIES` | vide | CIDR ou adresses des proxies inverses de confiance, séparés par des virgules. `X-Forwarded-For` n'est lu que venant d'eux, en retenant l'adresse la plus à droite qui n'est pas un proxy de confiance. Vide : l'en-tête est ignoré |
| `RELAIS_COOKIE_SECURE` | `true` | Cookies de session réservés à HTTPS. `false` seulement pour un essai en HTTP |
| `RELAIS_LISTEN` | `:8470` | Écoute de l'interface web et de l'API d'appairage |
| `RELAIS_AGENT_LISTEN` | `:8444` | Écoute des agents, dans le tunnel ; jamais publiée |
| `RELAIS_DATA_DIR` | `/data` | Dossier des données (base, fichiers chiffrés) |
| `RELAIS_BACKUP_DIR` | `/backup` | Archives de sauvegarde (volume à part) ; la clé maîtresse n'y est jamais. Restauration par `relais-hub restore`, voir [`INSTALL.md`](INSTALL.md) |
| `RELAIS_MAX_UPLOAD` | `4294967296` | Taille maximale d'un envoi dans la bibliothèque, en octets |
| `TZ` | `Europe/Paris` | Fuseau d'affichage des heures |

Sur le boîtier, l'agent lit `RELAIS_AGENT_STATE_DIR` (l'unité systemd fixe `/var/lib/relais`) : l'endroit où il garde son identité, la configuration du tunnel, la liste des techniciens, les fichiers préparés et les réglages reçus.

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
- La double authentification est obligatoire ; ouvrir un terminal, télécharger une sauvegarde et les autres actions sensibles demandent un second facteur récent.
- Les PIN techniciens ne sont jamais stockés en clair : les boîtiers ne reçoivent qu'une empreinte argon2id salée par utilisateur, et limitent les essais par identifiant et par boîtier.
- Connexion, installation et appairage sont limités en débit par adresse cliente (par /64 en IPv6). Derrière un proxy inverse, renseigner `RELAIS_TRUSTED_PROXIES`, sinon tous les clients partagent le compteur du proxy.
- Le boîtier n'ouvre que des connexions sortantes ; les agents s'authentifient par un jeton propre à chaque boîtier, délivré à l'appairage, et par le tunnel le hub vérifie en plus que l'adresse source est celle de ce boîtier. Un boîtier révoqué perd aussitôt son jeton et son pair WireGuard.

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

Pas encore disponible :

- Exécution des scripts depuis le hub (formulaires, bibliothèque d'aide sur le boîtier) ; les scripts sont seulement catalogués
- Page web locale et menu SSH du boîtier (le mode technicien passe pour l'instant par `relais-agent technicien`)
- Rebond SSH par le hub jusqu'au boîtier, et distribution des clés SSH
- Réglages des boîtiers appliqués sur le boîtier (ils sont seulement stockés)
- Publication du catalogue officiel de scripts et de configurations
- Secours du tunnel en TCP/443 (aujourd'hui, le secours est le WebSocket par l'URL publique)

## Licence

MIT, voir [`LICENSE`](LICENSE).
