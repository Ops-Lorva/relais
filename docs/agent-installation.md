# Installer l'agent sur un boîtier

Boîtiers pris en charge : Debian 13 ou Raspberry Pi OS 13, en arm64 (Pi 4/5, OS 64 bits), armhf (OS 32 bits) ou amd64. Le Wi‑Fi de gestion demande une interface `wlan0` capable de faire point d'accès (celle du Pi convient).

## En une commande

En root, avec un code d'appairage créé dans le hub (Boîtiers → Ajouter ; valable 24 h, une seule fois) :

```sh
curl -fsSL https://raw.githubusercontent.com/Ops-Lorva/relais/agent-0.7.0/deploy/install.sh \
  | sudo sh -s -- --version 0.7.0 --hub https://relais.example.com --code XXXX-XXXX
```

Au premier passage, le script pose quatre questions au terminal (Entrée garde la valeur proposée) :

| Question | Défaut |
|---|---|
| Nom d'hôte du boîtier, annoncé au hub | celui du système |
| Fuseau horaire | celui du système, sinon `UTC` |
| SSH par mot de passe | non (clé seulement) |
| Page web du boîtier depuis le réseau client, pour les techniciens | oui |

Ces valeurs valent jusqu'au rattachement au hub ; ensuite, les réglages du hub les remplacent. Sans `--hub` ou `--code`, le script propose l'appairage et demande l'URL et le code (masqué à la saisie).

À la fin, il affiche **une seule fois** :

- le nom et le mot de passe du Wi‑Fi de gestion (`Relais-XXXX`, 16 caractères) ;
- le mot de passe du compte `tech` (SSH et `sudo`) ;
- le chemin de l'étiquette à imprimer, `/root/relais-etiquette.pdf`.

Les noter avant de fermer le terminal. Le code d'appairage, lui, n'est jamais affiché.

`--code` reste visible dans `ps` le temps de l'installation. Pour l'éviter, passer le code par la variable `RELAIS_PAIRING_CODE` :

```sh
curl -fsSLO https://raw.githubusercontent.com/Ops-Lorva/relais/agent-0.7.0/deploy/install.sh
RELAIS_PAIRING_CODE=XXXX-XXXX sudo --preserve-env=RELAIS_PAIRING_CODE \
  sh install.sh --version 0.7.0 --hub https://relais.example.com
```

Le script le transmet à l'agent par son entrée standard (`relais-agent appairer --code-stdin`), jamais en argument.

## Ce que fait le script

`deploy/install.sh`, en root, en huit étapes :

1. **Système** : Debian 13 (ou dérivée), architecture, systemd.
2. **Outils** : installe `ca-certificates`, `curl` et `gpg` (et `gpgv` avec `--source release`) s'ils manquent.
3. **Paquet** : récupère la clé de signature du dépôt APT (`https://ops-lorva.github.io/relais/apt/`, suite `stable`), vérifie qu'elle porte l'empreinte figée dans le script (arrêt sinon, rien n'est installé), déclare le dépôt (`/etc/apt/sources.list.d/relais.sources`, clé `/etc/apt/keyrings/relais.asc`), puis installe `relais-agent` par `apt-get` avec ses dépendances ; `--version` épingle la version. Avec `--source release`, il prend à la place le `.deb` de la Release GitHub `agent-<version>` et l'authentifie par l'index signé du dépôt APT : `InRelease` vérifié par la clé à l'empreinte figée, puis `Packages`, qui donne l'empreinte et la taille du paquet (arrêt si le paquet n'y est pas ou diffère ; le `SHA256SUMS` de la Release, non signé, n'est pas lu). Charge le module `wireguard` ; sans lui, le boîtier passe par l'URL publique du hub. Le contenu du paquet est décrit dans [`paquet-deb.md`](paquet-deb.md).
4. **Réglages** : nom d'hôte (et `127.0.1.1` dans `/etc/hosts`), valeurs d'avant rattachement dans `/etc/relais/installation.json` (0640 `root:relais`), Wi‑Fi de gestion et mot de passe de `tech` tirés s'ils n'existent pas.
5. **Certificat et étiquette** : certificat de la page web locale (`/var/lib/relais/web/cert.pem`), étiquette PDF `/root/relais-etiquette.pdf`.
6. **Appairage**, le code passant par l'entrée standard.
7. **Services** : redémarre l'agent si l'appairage ou les réglages ont changé.
8. **État** : version, boîtier, service, dernières lignes du journal, secrets à noter.

Sans `--version`, le dépôt APT donne sa dernière version ; avec `--source release`, le script prend la dernière Release `agent-*` (jamais une `hub-*`).

Le script se relance sans risque : il met le paquet à jour, garde les secrets et les réglages (sauf options contraires), ne réappaire pas un boîtier déjà appairé et ne supprime jamais `/var/lib/relais`.

## Options

`sh install.sh --help` les liste toutes.

| Option | Effet |
|---|---|
| `--hub <url>` | URL du hub |
| `--code <code>` | code d'appairage ; défaut : la variable `RELAIS_PAIRING_CODE` (invisible dans `ps`) |
| `--version <X.Y.Z>` | version de l'agent (défaut : la dernière du dépôt APT, ou de la Release avec `--source release`) |
| `--deb <fichier>` | installe ce paquet local, sans téléchargement (hors ligne, essais) |
| `--source apt\|release` | origine du paquet : `apt` (défaut, dépôt signé) ou `release` (paquet de la Release GitHub, authentifié par l'index signé du dépôt APT) |
| `--nom-hote <nom>` | nom d'hôte du boîtier (minuscules, chiffres, tirets) |
| `--fuseau <Zone/Ville>` | fuseau horaire (`Europe/Paris`, `UTC`…) |
| `--ssh-mot-de-passe oui\|non` | SSH par mot de passe avant rattachement (défaut : non) |
| `--web-reseau-client technicien\|non` | page web locale depuis le réseau client, en mode technicien (défaut : `technicien`) |
| `--technicien <compte>` | ajoute un compte existant du boîtier au groupe `relais-tech` (mode technicien par `sudo -u relais relais-agent technicien`) |
| `--sans-appairage` | installe sans appairer |
| `--reappairer` | appaire de nouveau un boîtier déjà appairé (révoqué, jeton perdu) |
| `--insecure-http` | accepte un hub en `http://` (banc d'essai, `localhost`) ; ou `RELAIS_INSECURE_HTTP=1`. Sans elle, une URL du hub en `http://` est refusée à l'appairage, et une URL de secours en `http://` n'est jamais essayée : le code d'appairage et le jeton du boîtier passeraient en clair. L'URL du tunnel, en `http://` dans le réseau du tunnel, reste admise (WireGuard la chiffre). L'option est gardée dans `agent.json` ; pour un boîtier déjà appairé, `RELAIS_INSECURE_HTTP=1` dans l'environnement de `relais-agent.service` en tient lieu |
| `--non-interactif` | aucune question : options, sinon valeurs gardées ou par défaut |
| `--sans-systemd` | ne touche pas aux services (conteneur, chroot) ; détecté tout seul si systemd est absent |
| `--desinstaller` | retire le paquet ; garde `/var/lib/relais`, `/etc/relais`, `/srv/relais` et les comptes |

Installation sans question, pour préparer des boîtiers à la chaîne :

```sh
sudo sh install.sh --version 0.7.0 --non-interactif \
  --nom-hote relais-07 --fuseau Europe/Paris --ssh-mot-de-passe non --web-reseau-client technicien \
  --hub https://relais.example.com --code XXXX-XXXX
```

Hors ligne, avec le paquet copié sur le boîtier :

```sh
sudo sh install.sh --deb relais-agent_0.7.0_arm64.deb --sans-appairage
```

Un paquet donné par `--deb` n'est pas vérifié par une somme : vérifier soi-même `SHA256SUMS` avant de le copier.

## Mise à jour

Relancer la commande avec la nouvelle version, sans `--hub` ni `--code` :

```sh
curl -fsSL https://raw.githubusercontent.com/Ops-Lorva/relais/agent-0.7.0/deploy/install.sh \
  | sudo sh -s -- --version 0.7.0
```

Depuis la 0.5.0, la mise à jour part aussi du hub (Réglages › Boîtiers, carte « Agent »). Un boîtier resté en 0.6.1 reste utilisable avec un hub 0.7.0 (console, shell, scripts, outils, tunnel, rebond, opérations) ; ce qui demande l'agent 0.7.0 (terminal SSH vers une adresse déclarée, nom d'hôte lu au repos) affiche « Agent à mettre à jour » sur le hub.

## Reprise d'une installation de l'agent 0.2

Une installation faite à la main ou par l'`install.sh` de l'agent 0.2 (binaire `/usr/local/bin/relais-agent`, unité `/etc/systemd/system/relais-agent.service`, règle `/etc/sudoers.d/relais-agent`) est reprise par le paquet : ces fichiers sont renommés en `.avant-paquet`, rien n'est supprimé. `/var/lib/relais` est gardé tel quel : le boîtier garde son appairage, ses IDs de ports et ses fichiers. Il suffit de lancer la commande de mise à jour ci-dessus ; le script pose alors les réglages d'avant rattachement, le Wi‑Fi de gestion, le mot de passe de `tech` et l'étiquette.

## Réappairer

`jeton refusé, réappairage nécessaire` ou `boîtier révoqué par le hub` dans le journal : créer un nouveau code dans le hub, puis :

```sh
sudo sh install.sh --reappairer --hub https://relais.example.com --code XXXX-XXXX
```

Un boîtier révoqué se réappaire aussi depuis la page web locale ou le menu SSH (voir [`boitier.md`](boitier.md)). Un nouvel appairage garde les IDs des ports.

## Désinstaller

```sh
sudo sh install.sh --desinstaller
```

Retire le paquet. Garde `/var/lib/relais` (identité, appairage, fichiers), `/etc/relais`, `/srv/relais` et les comptes `relais`, `tech` et `relais-script` : une réinstallation reprend le même appairage.

## Dépannage

```sh
systemctl status relais-agent
journalctl -u relais-agent -f
```

**Tunnel.** Un « latest handshake » récent prouve que le hub répond :

```sh
sudo wg show relais0
```

Sans module `wireguard` ou si l'UDP sortant est bloqué, l'agent passe par l'URL publique du hub et réessaie le tunnel toutes les 5 minutes. La cause (`udp_bloque`, `noyau`, `config`) s'affiche dans la fiche du boîtier sur le hub et sur la page Hub du boîtier.

**Réglages appliqués.** Le pare-feu, le SSH par mot de passe, le fuseau et le NTP sont appliqués par une aide root à usage unique, `relais-systeme.service`, lancée quand l'agent dépose une demande :

```sh
journalctl -u relais-systeme
sudo cat /var/lib/relais/systeme/resultat.json
sudo nft list table inet relais
```

Le hub affiche aussi, boîtier par boîtier, si les réglages sont appliqués ou l'erreur rencontrée.

**Ports série.**

```sh
sudo -u relais relais-agent ports
```

Liste les adaptateurs USB série vus et leur ID `consoleN`. Un ID reste attaché au même adaptateur, même rebranché sur un autre port USB. Les adaptateurs ont aussi un lien stable `/dev/relais/<numéro de série>`.

**Réseau.** Les connexions NetworkManager de Relais sont préfixées `relais-` :

```sh
nmcli connection show
```

## Ports ouverts sur le boîtier

Pare-feu de la table `inet relais` (politique `drop` en entrée, aucun transfert) :

| Arrivée | Ouvert |
|---|---|
| Wi‑Fi de gestion (`wlan0`, `10.42.0.0/24`) | tout |
| Réseau client (eth0, VLAN), depuis une adresse privée (RFC 1918, `fc00::/7`) | ping, SSH (22), TFTP (69/udp), HTTP des fichiers (8069) ; page web (80 redirigé vers 443) si le réglage l'ouvre aux techniciens |
| Réseau client, depuis une adresse publique | rien |
| Tunnel (`relais0`) | SSH (22) |

Aucun paquet n'est transféré d'une interface à l'autre, en particulier du Wi‑Fi de gestion vers le réseau client.

## Fichiers du boîtier

| Chemin | Contenu |
|---|---|
| `/etc/relais/installation.json` | réglages d'avant rattachement, écrits par `install.sh` (dont le Wi‑Fi de gestion) |
| `/var/lib/relais/agent.json` | identité et jeton du boîtier (0600) |
| `/var/lib/relais/reglages.json` | réglages reçus du hub |
| `/var/lib/relais/techniciens.json`, `cles_ssh.json` | techniciens et clés SSH reçus du hub |
| `/var/lib/relais/profils.json` | profils réseau du boîtier et modèles de son site |
| `/var/lib/relais/fichiers/`, `depots/` | fichiers préparés par le hub ; fichiers écrits par les équipements en TFTP |
| `/var/lib/relais/captures/`, `scans/`, `sessions/` | captures, scans, sessions de console locales (remontées au hub) |
| `/var/lib/relais/web/` | certificat de la page web locale (0600) |
| `/srv/relais/echange/` | dossier d'échange des techniciens (`~tech/echange`) |
| `/root/relais-etiquette.pdf` | étiquette tirée à l'installation |

## Tester le script

```sh
make agent && deploy/tests/install-conteneur.sh
```

Lance `shellcheck`, puis un conteneur `debian:trixie` jetable : construction des paquets, installation, reprise d'une installation manuelle, relance sans changement, somme fausse refusée, code jamais affiché ni passé en argument, retrait et purge qui gardent l'état. Détails dans [`paquet-deb.md`](paquet-deb.md).
