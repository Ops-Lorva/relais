[English](../en/lite-install.md) · **Français**

# Installer l'agent lite sur un serveur existant

L'agent lite (`relais-agent-lite`) fait d'un serveur qui a déjà un rôle, une VM de contrôleur UniFi par exemple, un boîtier Relais sans boîtier. Le hub joint par lui les équipements du site en SSH et en telnet, y ouvre un shell et y lance les outils réseau.

Il **ne change rien à son hôte** : le serveur garde son réseau, son pare-feu, son nom, son heure, son serveur SSH et ses mises à jour tels qu'ils étaient. S'il vous faut des consoles série, un Wi‑Fi de gestion ou des scripts, installez plutôt un vrai boîtier ([Installer un boîtier](box-install.md)).

## Ce qu'il fait, et ce qu'il ne fait pas

| Agent lite | Boîtier complet |
|---|---|
| un seul lien HTTPS sortant vers le hub, pas d'interface WireGuard | tunnel WireGuard `relais0`, HTTPS en secours |
| SSH et telnet vers les équipements du site (adresses privées) | pareil, plus le rebond SSH vers le boîtier lui-même |
| shell du navigateur, sous un compte sans aucun droit (`relais-shell`) | shell du navigateur |
| ping, traceroute, DNS, scans et captures, si les outils sont installés | pareil, outils installés par le paquet |
| voisins CDP/LLDP sur l'interface de la route par défaut | voisins sur `eth0` |
| ni console série, ni Wi‑Fi de gestion, ni profil réseau, ni réglages poussés par le hub, ni PIN de technicien ni clés SSH, ni serveur de fichiers (TFTP/HTTP), ni scripts, ni mise à jour automatique | tout cela |
| n'écoute sur aucun port TCP ou UDP | page locale (80/443), TFTP (69), HTTP (8069) |
| ne demande jamais rien à root | aides root pour le pare-feu, SSH, l'heure et les mises à jour |

Les ordres que l'agent lite ne sert pas reçoivent une erreur, ils ne sont jamais appliqués. L'écran web des équipements demande Chromium et Xvnc déjà présents sur l'hôte et le socket `relais-web`, que le paquet lite ne contient pas : dans cette version, un agent lite n'a pas d'écran web.

Les adresses propres de l'hôte restent hors de portée du hub, comme sur un boîtier : l'interface web du contrôleur lui-même (`https://<hôte>:8443`) ne s'ouvre pas par Relais.

## Prérequis

- **Debian 12 ou 13**, **Ubuntu 22.04, 24.04 ou 26.04**, `amd64` ou `arm64`, avec systemd.
- HTTPS sortant du serveur vers le hub. Rien en entrée.
- Le DNS par le résolveur de systemd (`127.0.0.53`, le défaut sur Ubuntu) ou par un serveur DNS qui n'est pas sur le serveur lui-même : l'agent ne peut rien joindre d'autre en boucle locale.
- Environ 256 Mo de mémoire pour l'agent, 256 Mo de plus par shell ouvert ; l'agent est plafonné à un demi-processeur.

## 1. Code d'appairage

Dans le hub : **Boîtiers › Ajouter un boîtier**, comme pour un boîtier. Le code a la forme `XXXX-XXXX`, vaut 24 h et ne sert qu'une fois. Le hub doit être en `https://`.

## 2. Installation

Sur le serveur, en root :

```sh
curl -fsSLO https://raw.githubusercontent.com/Ops-Lorva/relais/agent-X.Y.Z/deploy/install-lite.sh
RELAIS_PAIRING_CODE=XXXX-XXXX sudo --preserve-env=RELAIS_PAIRING_CODE \
  sh install-lite.sh --version X.Y.Z --hub https://relais.example.com
```

Le script :

- vérifie le système et refuse un hôte où le `relais-agent` complet est installé ;
- télécharge `relais-agent-lite_X.Y.Z_<arch>.deb` depuis la Release GitHub, le vérifie par l'index signé du dépôt APT de Relais et l'installe avec `dpkg`, **sans déclarer de source APT** ;
- écrit `/etc/relais/installation.json` (`"mode": "lite"`) ;
- liste les outils absents, sans les installer ;
- appaire l'agent au hub : le code arrive à l'agent sur son entrée standard, jamais sur sa ligne de commande.

Relancé, il ne change rien de ce qui est déjà en place.

| Option | Effet |
|---|---|
| `--version X.Y.Z` | version de l'agent (défaut : la dernière) |
| `--deb <fichier>` | installe un paquet local (hors ligne) |
| `--apt-source` | déclare le dépôt APT de Relais et installe par `apt`, pour les mises à jour suivantes par `apt-get install relais-agent-lite` |
| `--hostname <nom>` | nom annoncé au hub (le nom du serveur n'est jamais changé) |
| `--no-pair`, `--repair` | sans appairage, ou nouvel appairage |
| `--uninstall` | purge le paquet |

### Ce qui arrive sur le serveur

- le paquet : `/usr/bin/relais-agent` et trois unités, `relais-agent-lite.service`, `relais-shell.socket` et `relais-shell@.service` ;
- deux comptes système sans shell ni mot de passe, dans aucun autre groupe : `relais` (l'agent) et `relais-shell` (le shell du navigateur) ;
- `/var/lib/relais` (état, jeton, captures) et `/etc/relais/installation.json` ;
- deux unités activées : `relais-agent-lite.service` et `relais-shell.socket`.

Rien d'autre : aucun fichier sous `/etc/ssh`, `/etc/sudoers.d`, `/etc/apt` (sans `--apt-source`), polkit, udev ou `modules-load.d`, aucun autre service rechargé.

### Outils

Installez ceux que vous voulez avec le gestionnaire de paquets du serveur ; l'agent les trouve à son prochain démarrage et le dit au hub :

```sh
sudo apt-get install nmap tshark traceroute iputils-ping
sudo systemctl restart relais-agent-lite
```

## 3. Vérifications

Dans le hub, le boîtier apparaît en ligne. Ouvrez-y un shell, une session SSH vers un équipement du site, un ping. Sur le serveur :

```sh
systemctl status relais-agent-lite
journalctl -u relais-agent-lite -f
```

## Mise à jour et retrait

- Mise à jour : relancer `install-lite.sh --version X.Y.Z`, ou `apt-get install relais-agent-lite` si la source APT a été déclarée. Le hub ne met jamais à jour un agent lite.
- Retrait : `sh install-lite.sh --uninstall`. Il purge le paquet, l'état, `/etc/relais` et les deux comptes, seulement si le paquet les a créés. Révoquez ensuite le boîtier dans le hub.

## Vérifier que le serveur n'a pas bougé

`deploy/tests/host-snapshot.sh` prend, en lecture seule, un instantané de ce que l'agent ne doit pas changer : adresses, routes et règles, nftables et iptables, ports en écoute, nom d'hôte et heure, `sshd -T`, unités activées et services lancés, paquets, sysctl, comptes et groupes, dossiers de SSH, sudo, APT, polkit, udev et modules, modules chargés, et fichiers de `/etc` modifiés depuis le premier instantané.

```sh
sudo sh host-snapshot.sh before /root/snap   # avant install-lite.sh
sudo sh host-snapshot.sh after /root/snap    # après installation, appairage, redémarrage
sh host-snapshot.sh diff /root/snap
```

Différences attendues après l'installation : le paquet, les comptes et groupes `relais` et `relais-shell`, les deux unités activées, `/etc/relais` et `/var/lib/relais`. Après `--uninstall` : aucune, hors journal de dpkg.

## Limites

- Avec `CAP_NET_RAW` (par défaut), l'agent peut capturer le trafic du serveur lui-même quand un utilisateur qui a le droit aux outils demande une capture. Pour y renoncer (plus de voisins LLDP/CDP, de scans SYN ni de captures) :

  ```sh
  sudo systemctl edit relais-agent-lite
  # [Service]
  # AmbientCapabilities=
  # CapabilityBoundingSet=
  ```

- Les plafonds de mémoire, de processeur et la boucle locale reposent sur les cgroups de systemd ; sur un systemd ancien, les directives de durcissement inconnues sont ignorées avec un avertissement dans le journal.

Voir aussi : [Sécurité](security.md#agent-lite-sur-un-hôte-partagé).
