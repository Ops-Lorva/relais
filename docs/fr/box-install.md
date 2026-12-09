[English](../en/box-install.md) · **Français**

# Installer un boîtier

Un boîtier se prépare à l'atelier : système, agent, appairage au hub, vérifications. Il part ensuite chez le client, qui n'a qu'à le brancher. Le boîtier appelle le hub tout seul, sans rien ouvrir sur le réseau du client.

## Matériel

- **Raspberry Pi** 4 ou 5, système 64 bits (`arm64`). Un Pi 3 fonctionne (`armhf` ou `arm64`), plus lentement. Tout PC Debian 13 `amd64` convient aussi.
- Une carte microSD de 16 Go au moins, l'alimentation officielle du modèle, un boîtier.
- Un **adaptateur série USB** par console à joindre, avec le câble console de l'équipement (RJ45 ou USB).
  - Il doit apparaître en `/dev/ttyUSB*` ou `/dev/ttyACM*`.
  - Il doit porter un numéro de série : c'est lui qui garde au port son nom (`console1`…) quand on change de prise USB.
  - Plusieurs adaptateurs passent par un concentrateur USB alimenté.
- Le **Wi‑Fi intégré** (`wlan0`) du Pi : il devient le point d'accès du Wi‑Fi de gestion.
- Un câble Ethernet vers le réseau du client (`eth0`).

## 1. Système

Installez **Raspberry Pi OS Lite 64 bits** (fondé sur Debian 13) ou **Debian 13**, avec SSH activé et un compte d'administration. Branchez le boîtier sur un réseau qui sort sur Internet, puis connectez-vous en SSH.

## 2. Code d'appairage

Dans le hub : **Boîtiers › Ajouter un boîtier**. Donnez un nom (`relais-07`), laissez le site par défaut (« Bureau ») et générez le code. Il a la forme `XXXX-XXXX`, vaut 24 h et ne sert qu'une fois.

Le hub doit être en `https://`. Un boîtier refuse d'appairer un hub en `http://`, où le code et son jeton passeraient en clair. L'option `--insecure-http` est réservée à un banc d'essai.

## 3. Installation de l'agent

Sur le boîtier :

```sh
curl -fsSLO https://raw.githubusercontent.com/Ops-Lorva/relais/agent-1.5.0/deploy/install.sh
RELAIS_PAIRING_CODE=XXXX-XXXX sudo --preserve-env=RELAIS_PAIRING_CODE \
  sh install.sh --version 1.5.0 --hub https://relais.example.com
```

Le code passé par la variable n'apparaît pas dans `ps`. `--code XXXX-XXXX` marche aussi.

Le script :

1. vérifie le système (Debian 13 ou dérivée ; `arm64`, `armhf` ou `amd64`) ;
2. installe `ca-certificates`, `curl` et `gpg` s'ils manquent ;
3. ajoute le **dépôt APT signé** de Relais (`https://ops-lorva.github.io/relais/apt`, suite `stable`), puis installe `relais-agent` et ses dépendances par `apt-get` ;
4. pose quatre questions : nom d'hôte, fuseau, SSH par mot de passe, page web depuis le réseau client ;
5. tire le certificat de la page web locale et l'étiquette `/root/relais-etiquette.pdf` ;
6. appaire le boîtier au hub ;
7. démarre le service ;
8. affiche l'état et, **une seule fois**, le Wi‑Fi d'installation et le mot de passe du compte `tech`.

Notez ces deux secrets avant de fermer le terminal.

Avant d'ajouter le dépôt, le script vérifie que sa clé porte l'empreinte figée dans le script : `C1E6 F249 803D 71AE 53EF 4898 4CD4 9054 80CA DF3A`. Si elle diffère, il s'arrête sans rien installer.

Sans question, pour une série de boîtiers :

```sh
RELAIS_PAIRING_CODE=XXXX-XXXX sudo --preserve-env=RELAIS_PAIRING_CODE \
  sh install.sh --version 1.5.0 --non-interactif \
  --nom-hote relais-07 --fuseau Europe/Paris --ssh-mot-de-passe non --web-reseau-client technicien \
  --hub https://relais.example.com
```

`sh install.sh --help` liste toutes les options. Le script se relance sans risque : il met le paquet à jour, garde secrets, réglages et appairage, et ne supprime jamais `/var/lib/relais`.

Autres sources du paquet :

- `--source release` : le `.deb` de la Release GitHub `agent-<version>`. Il est authentifié par l'index signé du même dépôt APT ; le `SHA256SUMS` de la Release, non signé, n'est pas lu.
- `--deb fichier.deb` : un paquet local, sans vérification. Prenez-le sur une machine où le dépôt est déclaré, qui le vérifie : `apt-get download relais-agent=1.0.1`.

## 4. Préparation à l'atelier

Sur le boîtier :

```sh
systemctl status relais-agent
sudo wg show relais0          # un « latest handshake » récent : le tunnel répond
sudo -u relais relais-agent ports
```

Dans le hub :

1. **Rangez le boîtier dans le site du client.** Créez le site dans Sites s'il n'existe pas. Puis, sur la fiche du boîtier, carte Administration : choisir le site, « Déplacer ». Le site par défaut est ouvert à tous les techniciens ; dans le site du client, seuls ses techniciens entrent.
2. **Réseau du site** : un modèle dans Site › Profils réseau, ou un profil dans l'onglet Réseau du boîtier. Choisissez ensuite le **profil prévu à l'arrivée**. Au premier démarrage sans lien au hub, le boîtier l'essaie ; s'il échoue, il revient en DHCP sur `eth0`.
3. **Consoles** : branchez un équipement de test et ouvrez-le dans l'onglet Terminal.
4. Carte **Prêt à partir** : elle dit « oui » quand tout est en place, sinon ce qui manque. Il faut :
   - un tunnel actif ;
   - un site client (pas le site par défaut) ;
   - un profil réseau et un profil prévu à l'arrivée ;
   - les réglages du hub appliqués.

Imprimez l'étiquette : nom, Wi‑Fi, QR code, empreinte du certificat. Une fois le boîtier rattaché, elle doit porter le Wi‑Fi de gestion du hub. Refaites-la, en SSH :

```sh
sudo -u relais relais-agent etiquette --pdf - > etiquette.pdf
```

## 5. Envoi chez le client

1. Le client branche l'alimentation, l'Ethernet et les câbles console. Rien à ouvrir chez lui : le boîtier sort en UDP vers le port du tunnel (`51820` par défaut). Si l'UDP est bloqué, il sort en HTTPS (`443`) vers `RELAIS_AGENT_URL`.
2. Le boîtier apparaît en ligne dans le hub, dans le site du client.

## Mettre à jour, réappairer, retirer

- **Mettre à jour** : depuis le hub (Réglages › Boîtiers, carte « Agent »), ou en relançant `install.sh --version X.Y.Z` sans `--hub`. Voir [Mise à jour](upgrade.md).
- **Réappairer** (boîtier révoqué, jeton perdu) : un nouveau code dans le hub, puis :

  ```sh
  RELAIS_PAIRING_CODE=XXXX-XXXX sudo --preserve-env=RELAIS_PAIRING_CODE \
    sh install.sh --reappairer --hub https://relais.example.com
  ```

  Un code passé par `--code` est visible dans `ps` pendant l'appairage. On réappaire aussi depuis la page web locale (Hub) ou le menu SSH (Hub).
- **Retirer** : `sudo sh install.sh --desinstaller` retire le paquet. Il garde `/var/lib/relais` (identité, appairage), `/etc/relais`, `/srv/relais` et les comptes.

## Dépannage

```sh
journalctl -u relais-agent -f                  # journal de l'agent
journalctl -u relais-systeme                   # réglages système appliqués (pare-feu, SSH, fuseau)
sudo nft list table inet relais                # pare-feu du boîtier
nmcli connection show                          # connexions relais-… de NetworkManager
```

Sans module `wireguard`, ou si l'UDP sortant est bloqué, l'agent passe par le lien de secours et réessaie le tunnel toutes les 5 minutes. La cause (`udp_bloque`, `noyau`, `config`) s'affiche sur la fiche du boîtier.

Suite : [Utiliser un boîtier](box-usage.md).
