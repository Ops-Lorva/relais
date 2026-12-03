# Installer l'agent sur un boîtier

```sh
curl -fsSL https://raw.githubusercontent.com/Ops-Lorva/relais/agent-0.2.0/deploy/install.sh \
  | sudo sh -s -- --version 0.2.0 --hub https://relais.example.com --code XXXX-XXXX
```

Le code se crée dans le hub (Boîtiers → Ajouter) ; valable 24 h, une seule fois. Sans `--hub` ou `--code`, le script les demande au terminal (le code n'est pas affiché à la saisie).

`--code` reste visible dans `ps` le temps de l'installation. Pour l'éviter, passer le code par la variable `RELAIS_PAIRING_CODE` :

```sh
curl -fsSLO https://raw.githubusercontent.com/Ops-Lorva/relais/agent-0.2.0/deploy/install.sh
RELAIS_PAIRING_CODE=XXXX-XXXX sudo --preserve-env=RELAIS_PAIRING_CODE \
  sh install.sh --version 0.2.0 --hub https://relais.example.com
```

Le script le transmet ensuite à l'agent par son entrée standard (`relais-agent appairer --code-stdin`), jamais en argument.

Les binaires et `SHA256SUMS` viennent de la Release GitHub publique `agent-X.Y.Z` : aucun jeton n'est nécessaire.

Boîtiers pris en charge : Debian 13 ou Raspberry Pi OS 13, en arm64 (Pi 4/5, OS 64 bits), armhf (OS 32 bits) ou amd64.

## Ce que fait le script

`deploy/install.sh`, en root :

1. vérifie le système, l'architecture et la présence de systemd ;
2. installe `ca-certificates`, `curl` et `wireguard-tools` s'ils manquent (`apt-get` non interactif), charge le module `wireguard` et le déclare dans `/etc/modules-load.d/relais.conf` ; sans module dans le noyau, il le signale et continue ;
3. télécharge le binaire de la dernière Release `agent-X.Y.Z` et `SHA256SUMS`, vérifie la somme (arrêt si elle ne correspond pas), l'installe dans `/usr/local/bin/relais-agent` ;
4. crée l'utilisateur système `relais` (groupe `dialout`), le dossier d'état `/var/lib/relais` (0700), l'unité `relais-agent.service`, le groupe `relais-tech` et la règle sudo `/etc/sudoers.d/relais-agent` (si `sudo` est installé) ;
5. appaire le boîtier, le code passant à l'agent par son entrée standard ;
6. active et démarre le service ;
7. affiche l'état : service, version, ID du boîtier, dernières lignes du journal.

Il se relance sans risque : il met le binaire à jour, redémarre le service seulement si quelque chose a changé, et ne réappaire pas un boîtier déjà appairé. Il ne supprime jamais `/var/lib/relais`. Le code d'appairage n'apparaît ni dans la sortie ni dans le journal.

## Options

| Option | Effet |
|---|---|
| `--hub <url>` | URL du hub |
| `--code <code>` | code d'appairage ; défaut : la variable `RELAIS_PAIRING_CODE` (invisible dans `ps`) |
| `--nom-hote <nom>` | nom d'hôte annoncé au hub (défaut : celui du système) |
| `--version <X.Y.Z>` | version de l'agent (défaut : dernière Release `agent-*`, jamais une `hub-*`) |
| `--technicien <compte>` | ajoute ce compte du boîtier au groupe `relais-tech`, qui peut lancer `relais-agent technicien` (voir plus bas) |
| `--binaire <fichier>` | installe un binaire local au lieu de le télécharger (hors ligne, tests) |
| `--sans-appairage` | installe sans appairer ; le service est activé et démarrera une fois le boîtier appairé |
| `--reappairer` | appaire de nouveau un boîtier déjà appairé (révoqué, jeton perdu) |
| `--sans-systemd` | n'active pas le service (conteneur, chroot) ; détecté tout seul si systemd est absent |
| `--desinstaller` | arrête et désactive le service, retire le binaire, l'unité, `/etc/modules-load.d/relais.conf` et la règle sudo `/etc/sudoers.d/relais-agent` ; garde `/var/lib/relais`, l'utilisateur `relais` et le groupe `relais-tech` |

Le script peut aussi être téléchargé puis lancé :

```sh
curl -fsSLO https://raw.githubusercontent.com/Ops-Lorva/relais/agent-0.2.0/deploy/install.sh
sudo sh install.sh --version 0.2.0 --hub https://relais.example.com --code XXXX-XXXX
```

Mise à jour de l'agent : relancer la même commande, sans `--hub` ni `--code`.

`jeton refusé, réappairage nécessaire` dans le journal : le boîtier a été révoqué ou le jeton perdu. Créer un nouveau code dans le hub, puis :

```sh
sudo sh install.sh --reappairer --hub https://relais.example.com --code XXXX-XXXX
```

Un nouvel appairage garde les IDs des ports.

## Diagnostic

```sh
systemctl status relais-agent
journalctl -u relais-agent -f
sudo -u relais RELAIS_AGENT_STATE_DIR=/var/lib/relais relais-agent ports
```

`ports` liste les adaptateurs USB série vus (`/dev/serial/by-id`, `ttyUSB*`, `ttyACM*`) et leur ID `consoleN`. Un ID reste attaché au même adaptateur, même rebranché sur un autre port USB. Vitesse fixe : 9600 bauds, 8N1.

Identité et jeton : `/var/lib/relais/agent.json` (0600). Réglages reçus du hub : `/var/lib/relais/reglages.json` (stockés, pas encore appliqués).

## Agent 0.2 : tunnel, fichiers et mode technicien

Ce qui suit vaut à partir de l'agent `0.2.0`, publié avec le hub 0.2 ; l'agent 0.1 n'en fait rien.

### Tunnel WireGuard

L'agent monte l'interface `relais0` dans le noyau du boîtier et joint le hub par ce tunnel. Il faut le module `wireguard` (inclus dans Raspberry Pi OS 13 et Debian 13) ; `install.sh` le charge et le déclare au démarrage, et installe `wireguard-tools` pour le diagnostic :

```sh
sudo wg show relais0
```

Un « latest handshake » récent prouve que le hub répond. Le tunnel survit à un redémarrage de l'agent.

Sans module (noyau qui ne l'a pas, conteneur) ou si l'UDP ne passe pas, l'agent joint le hub par son URL publique, comme l'agent 0.1, et réessaie le tunnel toutes les 5 minutes. La cause s'affiche dans la fiche du boîtier.

### Capacités de l'unité

L'agent reste l'utilisateur `relais`, non root. L'unité lui donne deux capacités, et aucune autre :

| Capacité | Pour |
|---|---|
| `CAP_NET_ADMIN` | configurer l'interface `relais0` |
| `CAP_NET_BIND_SERVICE` | écouter sur les ports 69/udp (TFTP) et 8069/tcp (HTTP) |

Après une mise à jour manuelle du binaire, reprendre l'unité de `deploy/relais-agent.service` puis `sudo systemctl daemon-reload && sudo systemctl restart relais-agent`.

### Fichiers de la bibliothèque vers l'équipement

Dans le hub, la page d'un fichier de la bibliothèque le prépare sur un boîtier pour une durée choisie (la « fenêtre »). L'agent le télécharge par le tunnel, vérifie son SHA-512 et son MD5, puis le sert aux équipements branchés au boîtier :

| Port | Protocole | Usage |
|---|---|---|
| 69/udp | TFTP | lecture des fichiers préparés ; écriture dans `depots/` |
| 8069/tcp | HTTP | lecture seule (GET, HEAD, reprise), sans listing |

Hors de la fenêtre, ou pour un nom inconnu, les deux répondent « introuvable » : TFTP n'a aucune authentification, et une configuration porte des secrets. Les deux ports sont fermés côté tunnel : une requête arrivée par `relais0` est ignorée.

Depuis la console de l'équipement (IOS, IOS-XE), avec l'adresse du boîtier sur le réseau de l'équipement :

```
copy tftp://<ip boîtier>/<fichier> flash:
copy http://<ip boîtier>:8069/<fichier> flash:
verify /md5 flash:<fichier>
```

Comparer le MD5 affiché à celui de la page du fichier dans le hub. Pour une image système, préférer HTTP : plus rapide, et sans limite de taille, alors que TFTP s'arrête à 65 535 blocs (32 Mio en blocs de 512 octets, 512 Mio si l'équipement négocie des blocs de 8 Kio).

Dans `/var/lib/relais` :

| Dossier | Contenu |
|---|---|
| `fichiers/` | fichiers préparés, gardés après la fenêtre mais plus servis ; un fichier dont l'empreinte ne correspond pas n'est jamais servi |
| `depots/` | fichiers écrits par les équipements en TFTP (`copy running-config tftp://…`), 64 Mio au plus chacun ; le nom est réduit à `[A-Za-z0-9._-]`, et un dépôt n'écrase jamais un fichier existant (suffixe horodaté) |

### Mode technicien

Sur le boîtier, un technicien donne son identifiant puis son PIN personnel, définis dans son profil sur le hub. Pour le permettre à un compte du boîtier (en SSH ou au clavier) :

```sh
sudo sh install.sh --technicien <compte>
```

Le compte rejoint le groupe `relais-tech`, que la règle `/etc/sudoers.d/relais-agent` autorise à lancer, sous l'utilisateur `relais` et jamais en root, ces deux commandes seulement :

```sh
sudo -u relais relais-agent technicien          # identifiant, puis PIN sans écho
sudo -u relais relais-agent technicien --liste  # techniciens reçus du hub
```

Le paquet `sudo` est requis (`apt-get install sudo`, puis relancer `install.sh`) ; sans lui, seul root peut entrer en mode technicien.

Le PIN est vérifié sur le boîtier contre la seule empreinte de cet identifiant ; après des échecs répétés, l'identifiant puis le boîtier se bloquent quelques minutes. Les fichiers d'état, dans `/var/lib/relais` (0600) :

| Fichier | Contenu |
|---|---|
| `techniciens.json` | techniciens autorisés sur ce site : identifiant, sel et empreinte du PIN (jamais le PIN) ; mis à jour par le hub |
| `evenements.jsonl` | entrées, sorties et refus du mode technicien, une ligne JSON par événement ; remontés au hub, gardés ici tant que le hub n'est pas joignable |

### Désinstallation

`install.sh --desinstaller` retire aussi `/etc/modules-load.d/relais.conf` et la règle sudo `/etc/sudoers.d/relais-agent`. Il garde `/var/lib/relais` (appairage, fichiers, dépôts), l'utilisateur `relais` et le groupe `relais-tech`.

## Installation manuelle

Ce que fait le script, pas à pas.

### 1. Binaire

Les binaires de chaque version sont publiés, avec `SHA256SUMS`, dans les [Releases GitHub](https://github.com/Ops-Lorva/relais/releases) du dépôt, sous le tag `agent-X.Y.Z` : `relais-agent-linux-arm64`, `relais-agent-linux-armv7`, `relais-agent-linux-amd64`. La version de l'agent est indépendante de celle du hub (tags `hub-X.Y.Z`). `make agent` produit les mêmes dans `bin/`.

```sh
V=0.2.0
for f in relais-agent-linux-arm64 SHA256SUMS; do
  curl -fLO "https://github.com/Ops-Lorva/relais/releases/download/agent-$V/$f"
done
```

```sh
sha256sum -c SHA256SUMS --ignore-missing
sudo install -m 0755 relais-agent-linux-arm64 /usr/local/bin/relais-agent
relais-agent version
```

### 2. Utilisateur et dossier d'état

```sh
sudo useradd --system --user-group --home-dir /var/lib/relais --no-create-home --shell /usr/sbin/nologin --groups dialout relais
sudo install -d -o relais -g relais -m 0700 /var/lib/relais
```

### 3. Appairage

```sh
sudo -u relais RELAIS_AGENT_STATE_DIR=/var/lib/relais relais-agent appairer --hub https://relais.example.com --code-stdin
```

Le code est lu sur l'entrée standard (ou dans `RELAIS_PAIRING_CODE`) ; `--code XXXX-XXXX` marche aussi, mais reste visible dans `ps`. Option : `--nom-hote <nom>` (par défaut le nom d'hôte du système).

### 4. Module WireGuard

À partir de l'agent 0.2 :

```sh
sudo apt-get install wireguard-tools
sudo modprobe wireguard
echo wireguard | sudo tee /etc/modules-load.d/relais.conf
```

### 5. Service

```sh
sudo install -m 0644 deploy/relais-agent.service /etc/systemd/system/relais-agent.service
sudo systemctl daemon-reload
sudo systemctl enable --now relais-agent
journalctl -u relais-agent -f
```

Depuis l'agent 0.2, l'unité porte `AmbientCapabilities=CAP_NET_ADMIN CAP_NET_BIND_SERVICE` (tunnel, ports 69 et 8069). Tant que `/var/lib/relais/agent.json` n'existe pas, l'unité ne démarre pas (`ConditionPathExists`). Après un appairage fait à la main : `sudo systemctl restart relais-agent`.

## Tester le script

```sh
make agent && deploy/test-install.sh
```

Lance `shellcheck` puis un conteneur `debian:trixie` jetable (sans systemd) : installation depuis `bin/`, module wireguard, règle sudo, relance, somme fausse refusée, code jamais affiché ni passé en argument (y compris par `RELAIS_PAIRING_CODE`), désinstallation qui garde `/var/lib/relais`.
