# Installer l'agent sur un boîtier

```sh
curl -fsSL https://raw.githubusercontent.com/Ops-Lorva/relais/main/deploy/install.sh \
  | sudo sh -s -- --hub https://relais.example.com --code XXXX-XXXX
```

Le code se crée dans le hub (Boîtiers → Ajouter) ; valable 24 h, une seule fois. Sans `--hub` ou `--code`, le script les demande au terminal (le code n'est pas affiché à la saisie).

Les binaires et `SHA256SUMS` viennent de la Release GitHub publique `agent-X.Y.Z` : aucun jeton n'est nécessaire.

Boîtiers pris en charge : Debian 13 ou Raspberry Pi OS 13, en arm64 (Pi 4/5, OS 64 bits), armhf (OS 32 bits) ou amd64.

## Ce que fait le script

`deploy/install.sh`, en root :

1. vérifie le système, l'architecture et la présence de systemd ;
2. installe `ca-certificates` et `curl` s'ils manquent (`apt-get` non interactif) ;
3. télécharge le binaire de la dernière Release `agent-X.Y.Z` et `SHA256SUMS`, vérifie la somme (arrêt si elle ne correspond pas), l'installe dans `/usr/local/bin/relais-agent` ;
4. crée l'utilisateur système `relais` (groupe `dialout`), le dossier d'état `/var/lib/relais` (0700) et l'unité `relais-agent.service` ;
5. appaire le boîtier ;
6. active et démarre le service ;
7. affiche l'état : service, version, ID du boîtier, dernières lignes du journal.

Il se relance sans risque : il met le binaire à jour, redémarre le service seulement si quelque chose a changé, et ne réappaire pas un boîtier déjà appairé. Il ne supprime jamais `/var/lib/relais`. Le code d'appairage n'apparaît ni dans la sortie ni dans le journal.

## Options

| Option | Effet |
|---|---|
| `--hub <url>` | URL du hub |
| `--code <code>` | code d'appairage |
| `--nom-hote <nom>` | nom d'hôte annoncé au hub (défaut : celui du système) |
| `--version <X.Y.Z>` | version de l'agent (défaut : dernière Release `agent-*`, jamais une `hub-*`) |
| `--binaire <fichier>` | installe un binaire local au lieu de le télécharger (hors ligne, tests) |
| `--sans-appairage` | installe sans appairer ; le service est activé et démarrera une fois le boîtier appairé |
| `--reappairer` | appaire de nouveau un boîtier déjà appairé (révoqué, jeton perdu) |
| `--sans-systemd` | n'active pas le service (conteneur, chroot) ; détecté tout seul si systemd est absent |
| `--desinstaller` | arrête et désactive le service, retire le binaire et l'unité ; garde `/var/lib/relais` et l'utilisateur |

Le script peut aussi être téléchargé puis lancé :

```sh
curl -fsSLO https://raw.githubusercontent.com/Ops-Lorva/relais/main/deploy/install.sh
sudo sh install.sh --hub https://relais.example.com --code XXXX-XXXX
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

## Agent 0.2 : tunnel WireGuard et mode technicien

Ce qui suit vaut à partir de l'agent `0.2.0`, publié avec le hub 0.2 ; l'agent 0.1 n'en fait rien.

**Module WireGuard.** L'agent monte l'interface `relais0` dans le noyau du boîtier. Le module doit être chargeable (inclus dans Raspberry Pi OS 13 et Debian 13) :

```sh
sudo modprobe wireguard
echo wireguard | sudo tee /etc/modules-load.d/relais.conf
```

**Unité systemd.** L'agent reste l'utilisateur `relais`, non root ; la nouvelle unité lui donne seulement la capacité réseau nécessaire pour configurer `relais0` (`AmbientCapabilities=CAP_NET_ADMIN`). Après une mise à jour manuelle du binaire, reprendre l'unité de `deploy/relais-agent.service` puis `sudo systemctl daemon-reload && sudo systemctl restart relais-agent`.

**Diagnostic du tunnel.** Le tunnel survit à un redémarrage de l'agent :

```sh
sudo wg show relais0
```

Un « handshake » récent prouve que le hub répond. Si le tunnel ne monte pas (UDP bloqué, module absent), l'agent joint le hub par l'URL publique de secours et réessaie le tunnel toutes les 5 minutes ; la cause s'affiche dans la fiche du boîtier.

**Mode technicien.** Sur le boîtier, un technicien donne son identifiant puis son PIN personnel (défini dans son profil, sur le hub) :

```sh
sudo -u relais RELAIS_AGENT_STATE_DIR=/var/lib/relais relais-agent technicien
```

Le PIN est vérifié sur le boîtier contre sa seule empreinte ; après des échecs répétés, l'identifiant puis le boîtier se bloquent quelques minutes. Les fichiers d'état, dans `/var/lib/relais` (0600) :

| Fichier | Contenu |
|---|---|
| `techniciens.json` | techniciens autorisés sur ce site : identifiant, sel et empreinte du PIN (jamais le PIN) ; mis à jour par le hub |
| `evenements.jsonl` | entrées, sorties et refus du mode technicien, une ligne JSON par événement ; remontés au hub, gardés ici tant que le hub n'est pas joignable |

## Installation manuelle

Ce que fait le script, pas à pas.

### 1. Binaire

Les binaires de chaque version sont publiés, avec `SHA256SUMS`, dans les [Releases GitHub](https://github.com/Ops-Lorva/relais/releases) du dépôt, sous le tag `agent-X.Y.Z` : `relais-agent-linux-arm64`, `relais-agent-linux-armv7`, `relais-agent-linux-amd64`. La version de l'agent est indépendante de celle du hub (tags `hub-X.Y.Z`). `make agent` produit les mêmes dans `bin/`.

```sh
V=0.1.0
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
sudo -u relais RELAIS_AGENT_STATE_DIR=/var/lib/relais relais-agent appairer --hub https://relais.example.com --code XXXX-XXXX
```

Option : `--nom-hote <nom>` (par défaut le nom d'hôte du système).

### 4. Module WireGuard

À partir de l'agent 0.2 :

```sh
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

Depuis l'agent 0.2, l'unité porte `AmbientCapabilities=CAP_NET_ADMIN` (tunnel). Tant que `/var/lib/relais/agent.json` n'existe pas, l'unité ne démarre pas (`ConditionPathExists`). Après un appairage fait à la main : `sudo systemctl restart relais-agent`.

## Tester le script

```sh
make agent && deploy/test-install.sh
```

Lance `shellcheck` puis un conteneur `debian:trixie` jetable (sans systemd) : installation depuis `bin/`, relance, somme fausse refusée, code jamais affiché, désinstallation qui garde `/var/lib/relais`.
