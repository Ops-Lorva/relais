<p align="center"><a href="README.md">English</a> · <b>Français</b> · <a href="README.es.md">Español</a></p>

# Relais

**Un hub auto-hébergé et un petit agent pour boîtier Debian, qui permettent à un technicien à distance d'atteindre les équipements d'un site client (console série, SSH/Telnet, réseau) grâce à un boîtier posé sur place.**

Un boîtier Relais est installé sur site, par n'importe qui, et branché au réseau du client et aux ports console série de ses commutateurs et routeurs. Il appelle votre hub. Depuis un navigateur, vos techniciens travaillent à distance : ils ouvrent ces consoles, gardent la trace de chaque session et partagent les fichiers et scripts utiles — sans VPN vers le réseau du client et sans y ouvrir le moindre port entrant.

---

## Fonctionnement

Relais se compose de deux pièces :

| | Rôle |
|---|---|
| **Le hub** (`relais-hub`) | Un conteneur Docker sur un serveur que vous maîtrisez. Interface web, comptes, sites, bibliothèque de fichiers, catalogue de scripts, enregistrements de sessions. Tout ce qu'il stocke est chiffré par une clé maîtresse que vous fournissez. |
| **L'agent** (`relais-agent`) | Un paquet Debian (arm64, armhf, amd64) sur le boîtier. Il s'appaire une fois au hub, puis garde un tunnel WireGuard sortant vers lui, relaie les consoles série USB qui y sont branchées et sert aux équipements les fichiers préparés. Sur place, il offre un Wi‑Fi de gestion, une page web locale et un menu SSH. |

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
  │ (boîtier Debian) │──── Ethernet  ──► réseau du client
  └──────────────────┘
```

Le protocole entre l'agent et le hub est décrit dans [`docs/protocole-agent.md`](docs/protocole-agent.md).

## Fonctionnalités

Ce qui est livré aujourd'hui (hub 1.0.0, agent 1.0.0). Le hub est un point d'accès pour la maintenance à distance à travers un boîtier : il ne tient aucun inventaire du matériel du client. L'interface compte cinq sections (Boîtiers, Sites, Scripts, Bibliothèque, Activité), plus Réglages et Mon compte.

### Hub

| Domaine | Description |
|---|---|
| **Boîtiers** | Liste des boîtiers avec état en ligne, site, consoles, côté client et version de l'agent, puces de filtre (en ligne, hors ligne, à mettre à jour) et filtre par site, panneau latéral ; fiche par boîtier en onglets Aperçu, Terminal, Scripts, Outils, Réseau et Historique, avec l'état du tunnel et un contrôle « prêt à partir » qui liste ce qui manque ; révocation d'un boîtier |
| **Appairage** | Code à usage unique créé dans le hub (valable 24 h) ; le boîtier reçoit son adresse de tunnel et sa configuration WireGuard |
| **Tunnel WireGuard** | Servi dans le processus du hub (un port UDP publié, aucun privilège, aucun module noyau sur l'hôte). Réseau du tunnel proposé sans chevaucher ceux de l'hôte, modifiable ensuite avec renumérotation des boîtiers un par un. Si l'UDP est bloqué, le boîtier passe par l'URL publique et réessaie le tunnel toutes les 5 minutes |
| **Terminal** | Un terminal par boîtier, dans le navigateur, sur une console série, le shell du boîtier ou une adresse SSH déclarée. Identifiants de port stables (`console1`…) qui suivent l'adaptateur, pas la prise USB ; vitesse détectée par le boîtier ; nom d'hôte lu sur l'invite de l'équipement, renommable, jamais écrasé. SSH depuis le hub à travers le boîtier (agent 0.7.0) : clé d'hôte retenue au premier usage, clé changée refusée tant qu'un admin ne l'accepte pas, algorithmes anciens des vieux équipements réseau tolérés en dernier recours et journalisés. Depuis le terminal : Sauvegarder la configuration, Mettre à jour l'IOS, Lancer un script. Ouvrir un terminal demande un second facteur récent. Voir [`docs/fr/box-usage.md`](docs/fr/box-usage.md) |
| **Travail à distance** | Shell du boîtier dans le navigateur (compte dédié `relais-shell`), rebond `ssh -J` par le hub (port 2222), outils lancés depuis la fiche du boîtier (ping, traceroute, DNS, scan, capture ; captures gardées chiffrées). Tout passe aussi par le lien de secours HTTPS. Shell et rebond fermés dès la perte d'un droit |
| **Enregistrement des sessions** | Chaque session console est enregistrée, chiffrée, listée et relisible dans le navigateur, y compris les sessions ouvertes sur le boîtier lui-même |
| **Profils réseau** | Modèles par site et profils propres à un boîtier : plusieurs adresses par interface, VLAN, routes, passerelle, DNS, MTU, vitesse et duplex. Activation depuis le hub avec retour automatique ; profil prévu pour l'arrivée sur site |
| **Réglages des boîtiers** | Fuseau horaire, NTP, DNS de secours, Wi‑Fi de gestion, SSH par mot de passe et accès à la page web locale depuis le réseau client ; poussés aux boîtiers et appliqués, avec l'état d'application par boîtier. Nouveau mot de passe Wi‑Fi pour tout le parc en un clic |
| **Double authentification** | Obligatoire pour tous les comptes : applications TOTP et passkeys (plusieurs par compte), codes de secours, connexion par passkey seule. Revalidation toutes les 15 minutes, par onglet, avant un terminal et les actions sensibles. Réinitialisation par un admin ou par `relais-hub reset-2fa` |
| **Comptes et invitations** | Rôles `admin` et `technicien` ; nouveaux utilisateurs invités par un lien à usage unique (72 h), envoyé par e-mail dans la langue de l'admin qui invite ; chacun choisit sa langue dans Mon compte |
| **Clés SSH** | Clés publiques dans Mon compte, distribuées aux boîtiers des sites que l'utilisateur voit ; retirées en moins d'une minute quand il perd l'accès |
| **Sites et droits** | Boîtiers regroupés par site client ; fiche du site en onglets Aperçu, Fichiers, Profils réseau, Identifiants et Accès. Un site par défaut, créé à l'installation, reçoit les boîtiers pas encore chez un client : renommable, jamais supprimé. Comptes techniciens limités à certains sites, directement ou par des groupes de sites, ou ouverts à tous ; un droit perdu ferme aussitôt terminaux et rebonds |
| **Identifiant et PIN des techniciens** | Chaque technicien a un identifiant court et un PIN personnel de 8 à 12 chiffres (tiré au hasard sur 8, ou choisi) ; les boîtiers reçoivent la liste des techniciens autorisés sur leur site |
| **Notifications** | E-mail SMTP et webhooks (deux formats de messagerie, ou JSON signé HMAC), avec bouton de test, file persistée et réessais ; chaque utilisateur choisit ses événements, dont le retour d'un profil réseau et une connexion SSH à un boîtier |
| **Bibliothèque de fichiers** | Dossiers et fichiers (firmwares, images…), chiffrés au repos, traités en flux à l'envoi, glisser-déposer. Les fichiers de chaque site vivent dans sa fiche (onglet Fichiers), cloisonnés : la Bibliothèque ne montre aucun dossier de site, et un fichier d'un site ne part que vers un boîtier de ce site |
| **Fichiers vers les équipements** | Un fichier de la bibliothèque se prépare sur un boîtier pour une durée choisie ; le boîtier le télécharge par le tunnel, vérifie SHA-512 et MD5, et le sert aux équipements en TFTP (port 69 ; dépôts des équipements acceptés seulement pendant une action qui les attend) et en HTTP (port 8069, lecture seule) |
| **Sources de scripts et de configurations** | Dépôts GitHub publics ou privés (jeton en lecture seule) et archives `tar.gz` en HTTPS, synchronisés à la demande et périodiquement ; affichés en lecture seule dans le catalogue de scripts et dans Scripts › Fichiers, avec « Copier dans ma bibliothèque ». La source officielle de Relais est déclarée par défaut |
| **Catalogue de scripts** | Import de scripts avec manifeste, versionnés et stockés chiffrés ; signés en Ed25519 par une clé de publication (créée par le hub et chiffrée par sa clé maîtresse, publication par un admin après confirmation 2FA, ou hors ligne avec `relais-sign`), puis publiés vers tout le parc ou une sélection de boîtiers |
| **Exécutions** | Lancement d'un script sur un boîtier par un formulaire généré depuis son manifeste ; suivi en direct par étapes, sortie gardée avec les secrets masqués, annulation, historique ; résultats rangés dans la bibliothèque ou le dossier du site |
| **Coffre d'identifiants** | Identifiants des équipements, par site seulement, gérés par les admins dans la fiche du site ; chiffrés, choisis au lancement, transmis au boîtier en mémoire seulement. Qui voit le site peut en afficher les valeurs à la demande (sous élévation, journalisé, remasquées après 30 s) ; elles ne sont jamais dans une page. Un identifiant du coffre ne part que vers une connexion déclarée |
| **Connexions** | Consoles d'un boîtier et adresses SSH déclarées par un admin (IPv4 privée seulement), avec le nom d'hôte lu sur l'invite et un nom choisi ; seules cibles d'un identifiant du coffre |
| **Configurations sauvegardées** | Fichiers nommés d'après le nom d'hôte et la date (`sw-01_2026-12-05_1430.cfg`, running et startup) dans les Fichiers du site, dossier « Configurations » ; sensibles : téléchargement, envoi vers un boîtier, dépôt et déplacement demandent une confirmation d'identité et sont journalisés |
| **Opérations préparées** | Mise à jour IOS assistée sur une connexion, préparée par un technicien et lancée par le client d'un bouton sur le boîtier, les identifiants ne partant qu'au lancement ; compatibilité et place vérifiées par le script sur l'équipement au lancement. Demandent un agent 0.6.0 : un agent plus ancien est signalé « à mettre à jour » |
| **Mise à jour de l'agent** | Version choisie parmi les Releases publiées, ou paquet téléversé, vérifiée puis signée ; déploiement progressif (`auto`) ou boîtier par boîtier (`manuel`). Un agent antérieur à 0.5.0 est écarté et signalé sur sa fiche |
| **Sauvegarde et restauration** | Archive ZIP complète et autonome du hub (base, bibliothèque, enregistrements, sources), planifiée par rythme, heure, jour ou expression cron (noms et alias admis) dans le fuseau du hub, 7 archives gardées par défaut, noms d'archives en UTC ; téléchargeable (scellée en AES-256 au choix), `relais-hub backup`, `backups` et `restore` ; la clé maîtresse n'y est jamais |
| **Langues** | Interface en français, anglais et espagnol, choisie dans Mon compte ; avant connexion, la langue du navigateur |
| **Journal** | Dans Activité, avec les enregistrements de sessions : connexions, appairages, mode technicien, connexions SSH aux boîtiers, téléchargements de fichiers sensibles, changements de profils et de réglages, actions d'administration |

### Boîtier

| Domaine | Description |
|---|---|
| **Paquet et installation** | Paquet Debian `relais-agent` (arm64, armhf, amd64) et `install.sh` : paquet du dépôt APT signé, réglages locaux avant rattachement, secrets tirés une fois, appairage. Mises à jour de sécurité de Debian seulement, appliquées automatiquement |
| **Réglages système appliqués** | Pare-feu (`nftables`), SSH par mot de passe, fuseau et NTP, appliqués par une aide root à usage unique qui revalide chaque demande ; l'agent lui-même n'est pas root |
| **Wi‑Fi de gestion** | Point d'accès WPA2 sur `wlan0` (`10.42.0.1`, DHCP pour les clients) ; Wi‑Fi propre au boîtier avant rattachement, celui du hub ensuite (alors en lecture seule sur le boîtier). Désactivable depuis le hub, pour tout le parc ou un seul boîtier ; il revient si le boîtier est révoqué. Rien n'est transféré du Wi‑Fi vers le réseau client |
| **Page web locale** | Pensée pour le téléphone. En HTTP sur le Wi‑Fi de gestion, en HTTPS sur le réseau client (empreinte du certificat imprimée sur l'étiquette). Mode client : voyants, profils préparés ; mode technicien : identifiant et PIN vérifiés sur le boîtier |
| **Menu SSH** | Compte `tech`, connexion par les clés distribuées par le hub ; menu Réseau, Console, Fichiers, Capture, Scan, Hub et Shell ; `scp`/`sftp` passent ; il n'enferme jamais |
| **Profils réseau sur le boîtier** | Édités et activés depuis la page web ou le menu, traduits en connexions NetworkManager ; retour au profil précédent après 90 s sans lien ni passerelle, même après un redémarrage |
| **Console partagée** | Une console par port, partagée entre le hub, la page web et le menu, un seul détenteur du clavier ; sessions locales enregistrées et remontées au hub |
| **Outils locaux** | Capture (`dumpcap`), scan (`nmap`, trois profils), ping, traceroute, DNS, avec durée, taille et cibles bornées ; voisins CDP/LLDP entendus sur eth0 |
| **Fichiers** | Dossier d'échange des techniciens (page web, `scp`), dépôts TFTP des équipements, captures |
| **Opérations et dépôts TFTP** | Opération préparée sur le hub, démarrée sur place ; pendant qu'elle tourne, le boîtier n'accepte aucune autre action. Les fichiers que les équipements écrivent en TFTP pendant une action qui les attend montent au hub, et sont gardés tant qu'il est injoignable ; hors action, l'écriture TFTP est refusée |
| **Étiquette** | PDF imprimable : nom du boîtier, nom et mot de passe du Wi‑Fi, QR code du Wi‑Fi, adresse, empreinte du certificat |
| **Révocation** | Un boîtier révoqué renomme son identité et les données du hub (rien n'est supprimé), revient à ses réglages d'installation et se réappaire depuis la page web, le menu ou la ligne de commande |
| **Scripts** | Scripts signés vérifiés contre la clé de confiance du boîtier (première clé reçue, puis rotation signée ou acceptée sur place) ; exécutés sous le compte `relais-script`, sans root ni accès direct au port série ; bibliothèque d'aide shell et Python (console, SSH, telnet, dépôt de fichiers) ; lancement depuis la page web ou le menu SSH, hors ligne compris ; scripts locaux non signés pour les techniciens |
| **Mise à jour de l'agent** | Paquet reçu du hub, signature revérifiée en root, installation, puis retour automatique à la version précédente si la nouvelle ne démarre pas |

Documentation complète, en français et en anglais : [`docs/fr/index.md`](docs/fr/index.md). Le boîtier sur place : [`docs/fr/box-usage.md`](docs/fr/box-usage.md).

## Installation

### Hub (Docker)

Prérequis : Docker avec Compose v2, un nom de domaine servi en HTTPS par un proxy inverse qui joint le port 8470 du conteneur, et un port UDP (51820) ouvert vers l'hôte pour le tunnel.

```sh
mkdir relais && cd relais
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.0.0/docker-compose.yml
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.0.0/.env.example
cp .env.example .env && chmod 600 .env
echo "RELAIS_MASTER_KEY=$(openssl rand -base64 32)" >> .env
# éditer .env : RELAIS_PUBLIC_URL, RELAIS_WG_ENDPOINT, RELAIS_AGENT_URL
docker compose up -d
docker compose logs relais-hub | grep "jeton d'installation" | tail -n 1
```

Ouvrir ensuite `https://relais.example.com/setup`, coller le jeton d'installation et suivre l'assistant : premier administrateur, second facteur, réseau du tunnel, Wi-Fi de gestion. L'image `ghcr.io/ops-lorva/relais-hub` est publique.

**Sauvegarder la clé maîtresse hors du serveur.** Sans elle, la bibliothèque, les enregistrements, les scripts et les secrets des réglages ne se relisent plus.

Procédure complète, proxy inverse, sauvegardes, restauration, mises à jour : [`docs/fr/hub-install.md`](docs/fr/hub-install.md).

### Agent (sur le boîtier)

Sur un boîtier Debian 13 ou Raspberry Pi OS 13, en root, avec un code d'appairage créé dans le hub (Boîtiers, Ajouter) :

```sh
curl -fsSL https://raw.githubusercontent.com/Ops-Lorva/relais/agent-1.0.0/deploy/install.sh \
  | sudo sh -s -- --version 1.0.0 --hub https://relais.example.com --code XXXX-XXXX
```

Le script ajoute le dépôt APT signé de Relais (`https://ops-lorva.github.io/relais/apt/`, suite `stable` ; la clé de signature est vérifiée contre une empreinte figée dans le script) et en installe le paquet `relais-agent` avec ses dépendances (NetworkManager, nftables, wireguard-tools, tshark, nmap, OpenSSH…). Il demande le nom d'hôte, le fuseau, le SSH par mot de passe et l'accès à la page web depuis le réseau client, tire le Wi‑Fi de gestion et le mot de passe de `tech`, écrit le certificat et l'étiquette (`/root/relais-etiquette.pdf`), appaire le boîtier et démarre le service. Les mots de passe du Wi‑Fi et de `tech` ne s'affichent qu'une fois, à la fin : les noter. Le relancer met à jour ; une installation de l'agent 0.2 est reprise sans perdre son appairage. Pour que le code n'apparaisse pas dans `ps`, le passer dans `RELAIS_PAIRING_CODE` plutôt que par `--code`. Options non interactives, dépannage : [`docs/fr/box-install.md`](docs/fr/box-install.md).

## Configuration

Le hub lit sa configuration dans l'environnement (`.env` avec Docker Compose).

| Variable | Défaut | Description |
|---|---|---|
| `RELAIS_MASTER_KEY` | — | Clé maîtresse, 32 octets en base64. Obligatoire, sauf si `RELAIS_MASTER_KEY_FILE` est définie |
| `RELAIS_MASTER_KEY_FILE` | — | Fichier contenant la clé maîtresse (secret Docker). Ne pas définir les deux |
| `RELAIS_PUBLIC_URL` | schéma et hôte de `RELAIS_AGENT_URL` s'il est en `https` | URL publique du hub. Obligatoire derrière un proxy : les liens d'invitation et des notifications et la commande d'appairage des boîtiers en dépendent |
| `RELAIS_WEBAUTHN_RP_ID` | hôte de `RELAIS_PUBLIC_URL` | Identifiant des passkeys (nom de domaine). Vide : passkeys désactivées |
| `RELAIS_WG_ENDPOINT` | vide | `hôte:port` UDP public du tunnel, tel que les boîtiers le joignent (DNS direct, ni proxy HTTP ni CDN). Vide : tunnel désactivé, les boîtiers passent par `RELAIS_AGENT_URL` |
| `RELAIS_WG_PORT` | `51820` | Port UDP du tunnel dans le conteneur |
| `RELAIS_HOST_NETWORKS` | vide | Réseaux de l'hôte (CIDR, séparés par des virgules), pour que le réseau de tunnel proposé ne les chevauche pas |
| `RELAIS_AGENT_URL` | `http://relais-hub:8444/agent/v1` | URL de secours donnée aux boîtiers, quand le tunnel ne monte pas ; derrière un proxy, `https://<hub>/agent/v1`. Un boîtier n'essaie jamais une URL de secours en `http://`, sauf appairé avec `--insecure-http` (bancs d'essai) |
| `RELAIS_TRUSTED_PROXIES` | vide | CIDR ou adresses des proxies inverses de confiance, séparés par des virgules. `X-Forwarded-For` n'est lu que venant d'eux, en retenant l'adresse la plus à droite qui n'est pas un proxy de confiance. Vide : l'en-tête est ignoré |
| `RELAIS_AGENT_APT_URL` | `https://ops-lorva.github.io/relais/apt` | Dépôt APT HTTPS dont l'index signé (`InRelease`, puis `Packages`) authentifie les paquets de l'agent récupérés dans les Releases GitHub. À changer seulement pour publier ses propres paquets de l'agent |
| `RELAIS_AGENT_APT_KEY_FILE` | clé officielle, intégrée | Fichier de la clé publique armurée de ce dépôt |
| `RELAIS_COOKIE_SECURE` | `true` | Cookies de session réservés à HTTPS. `false` seulement pour un essai en HTTP |
| `RELAIS_LISTEN` | `:8470` | Écoute de l'interface web et de l'API d'appairage |
| `RELAIS_AGENT_LISTEN` | `:8444` | Écoute des agents, dans le tunnel ; jamais publiée |
| `RELAIS_DATA_DIR` | `/data` | Dossier des données (base, fichiers chiffrés) |
| `RELAIS_BACKUP_DIR` | `/backup` | Archives de sauvegarde (volume à part) ; la clé maîtresse n'y est jamais. Restauration par `relais-hub restore`, voir [`docs/fr/hub-install.md`](docs/fr/hub-install.md) |
| `RELAIS_MAX_UPLOAD` | `4294967296` | Taille maximale d'un envoi dans la bibliothèque, en octets |
| `TZ` | `Europe/Paris` | Fuseau des journaux du conteneur. Les heures affichées suivent le fuseau du hub, réglé dans Réglages › Boîtiers (`Europe/Paris` par défaut) |

Sur le boîtier, l'agent lit `RELAIS_AGENT_STATE_DIR` (l'unité systemd fixe `/var/lib/relais`) : l'endroit où il garde son identité, la configuration du tunnel, la liste des techniciens, les clés SSH, les profils, les fichiers préparés et les réglages reçus. Les valeurs posées par `install.sh` avant rattachement sont dans `/etc/relais/installation.json`.

## Versions

Le hub et l'agent sont publiés séparément, chacun avec son tag :

| Tag | Publie |
|---|---|
| `hub-X.Y.Z` | Image Docker `ghcr.io/ops-lorva/relais-hub:X.Y.Z` |
| `agent-X.Y.Z` | Binaires de l'agent, paquets `relais-agent_X.Y.Z_<arch>.deb` et `SHA256SUMS` dans la Release GitHub |

La version affichée par `relais-hub version` et `relais-agent version` vient du tag, injectée à la compilation (`-ldflags`). Il n'y a pas d'image `latest` : épingler la version dans `docker-compose.yml`.

## Sécurité

- Toutes les données stockées par le hub (bibliothèque, enregistrements, scripts, secrets des réglages) sont chiffrées par la clé maîtresse.
- Les mots de passe sont hachés en argon2id ; les vérifications simultanées sont plafonnées pour borner la mémoire.
- La double authentification est obligatoire ; ouvrir un terminal, télécharger une sauvegarde et les autres actions sensibles demandent un second facteur récent. Le jeton de confirmation d'identité passe par un en-tête ou un champ de formulaire, jamais par l'adresse. Les configurations sauvegardées sont des fichiers sensibles : les télécharger, les envoyer, en déposer ou les déplacer demande cette confirmation et est journalisé.
- Les PIN techniciens (8 à 12 chiffres) ne sont jamais stockés en clair : chaque boîtier reçoit un vérificateur qui ne vaut que pour lui, et limite les essais par identifiant et par poste.
- Connexion, installation et appairage sont limités en débit par adresse cliente (par /64 en IPv6). Derrière un proxy inverse, renseigner `RELAIS_TRUSTED_PROXIES`, sinon tous les clients partagent le compteur du proxy.
- Sur le boîtier, le pare-feu accepte tout depuis le Wi‑Fi de gestion, seulement SSH, TFTP, le HTTP des fichiers et (si le réglage l'ouvre) la page web depuis les adresses privées du réseau client, rien depuis une adresse publique, et ne transfère jamais d'une interface à l'autre.
- Les connexions SSH à un boîtier passent par le compte partagé `tech` et sont remontées au hub de façon anonyme, comme « tech (SSH) » ; seul le mode technicien (identifiant et PIN) nomme la personne.
- Le boîtier n'ouvre que des connexions sortantes ; les agents s'authentifient par un jeton propre à chaque boîtier, délivré à l'appairage, et par le tunnel le hub vérifie en plus que l'adresse source est celle de ce boîtier. Un boîtier révoqué perd aussitôt son jeton et son pair WireGuard.

Qui tient un compte admin du hub tient les boîtiers en root : le modèle de confiance, ce que protège chaque mécanisme et ce qu'il ne protège pas, est dans [`docs/fr/security.md`](docs/fr/security.md). Pour signaler une faille, voir [`SECURITY.md`](SECURITY.md). Merci de ne pas ouvrir de ticket public.

## Développement

```sh
make test    # go vet et go test
make build   # bin/relais-hub
make image   # image Docker étiquetée à la version du hub
make agent   # binaires de l'agent et SHA256SUMS dans bin/
```

`make` passe par `scripts/go`, qui limite la machine à deux compilations simultanées. Go 1.27 ou plus récent.

## Feuille de route

Jalons :

1. **Travail à distance** (livré en 0.4.0) : shell du boîtier et outils locaux lancés depuis le hub, rebond SSH par le hub jusqu'au boîtier, terminaux fermés à la perte d'un droit.
2. **Scripts exécutés** (livré en 0.5.0) : scripts signés lancés sur le boîtier depuis le hub, la page web ou le menu, formulaires générés, coffre d'identifiants, choix de la destination du rapport (bibliothèque ou dossier du site), mise à jour de l'agent pilotée par le hub. Documentation : [`docs/fr/scripts.md`](docs/fr/scripts.md) et [`docs/fr/signing.md`](docs/fr/signing.md).
3. **Équipements et IOS** (livré en 0.6.0) : équipements suivis par numéro de série, historique et comparaison des configurations, opérations préparées, mise à jour IOS assistée.
4. **Retour à l'accès** (livré en 0.7.0) : plus d'inventaire du matériel du client, configurations sauvegardées en fichiers du site, actions de maintenance depuis le terminal, terminal SSH vers une adresse déclarée, identifiants par site, groupes de sites, sauvegardes du hub planifiées, nouvelle navigation.
5. **v1** (livré en 1.0.0) : documentation publique, audit de sécurité, catalogue officiel publié.

## Licence

MIT, voir [`LICENSE`](LICENSE).
