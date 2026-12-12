<p align="center"><a href="README.md">English</a> · <b>Français</b> · <a href="README.es.md">Español</a></p>

# Relais

**Atteindre à distance les équipements réseau d'un site client (console série, SSH, réseau) grâce à un petit boîtier posé sur place, ou à un agent lite sur un serveur déjà présent.**

Relais est auto-hébergé et se compose de deux pièces : un **hub**, que vous installez sur votre serveur, et un **agent** sur le site du client. L'agent existe sous deux formes : un **boîtier** (Raspberry Pi) que n'importe qui peut brancher, ou l'**agent lite**, installé sur un serveur que le site a déjà, quand on ne peut pas envoyer de boîtier. L'un comme l'autre appelle votre hub, et vos techniciens travaillent depuis leur navigateur. Pas de VPN vers le réseau du client, rien à ouvrir chez lui.

<p align="center"><img src="docs/img/schema-fr.svg" alt="Schéma : le technicien joint le hub en HTTPS ; le boîtier, sur le site client, ouvre un tunnel sortant vers le hub et atteint les consoles et le réseau du client." width="900"></p>

C'est toujours l'agent qui appelle le hub, jamais l'inverse.

## Boîtier ou agent lite

| | Boîtier | Agent lite |
|---|---|---|
| Tourne sur | un Raspberry Pi dédié | un serveur qui a déjà un rôle (amd64, arm64) |
| Lien vers le hub | tunnel WireGuard, HTTPS en secours | HTTPS sortant seulement |
| SSH et telnet vers les équipements du site, shell, outils réseau, voisins | oui | oui |
| Interface web des équipements | oui | oui, rendue par le hub |
| Relevé du réseau pour la documentation du site | oui | oui |
| Console série | oui | non |
| Scripts, serveur de fichiers (TFTP/HTTP), profils réseau, mise à jour automatique | oui | non |
| Wi-Fi de gestion, page locale, modes client et technicien | oui | non |
| Changements sur son hôte | c'est son propre système | aucun : aucun port en écoute, rien demandé à root |

Dans la suite, « boîtier » désigne aussi un serveur qui porte l'agent lite, dans ces limites.

## Ce que l'on fait avec

**Depuis le hub, à distance**

- **Terminal dans le navigateur** : console série, shell du boîtier, SSH vers une adresse du site. Les sessions console sont enregistrées et relisibles.
- **Interface web des équipements** : la page d'un switch ou d'un pare-feu du site, ouverte dans un navigateur qui tourne sur le hub, à travers le boîtier, et affichée dans le vôtre. Sans VPN, et sans rien garder sur le boîtier.
- **Maintenance depuis le terminal** : sauvegarder la configuration, mettre à jour l'IOS, lancer un script.
- **Scripts signés** : un catalogue officiel ([`relais-library`](https://github.com/Ops-Lorva/relais-library)) et les vôtres, lancés sur le boîtier avec un formulaire généré et un suivi en direct.
- **Outils réseau** : ping, traceroute, DNS, scan, capture, lancés depuis la fiche du boîtier.
- **Sites** : fichiers et configurations sauvegardées du site, identifiants des équipements (chiffrés, consultables sous second facteur, chaque consultation journalisée), accès par site ou par groupe de sites.
- **Documentation du site** : réseaux et Wi-Fi avec leur charge, adresses réservées, équipements et leurs ports avec VLAN natif et VLAN tagués, liens entre ports à travers les panneaux de brassage, vue de la topologie, baies avec vue de face et photos. Saisie à la main ; un relevé du réseau par le boîtier, à la demande ou chaque nuit, aide à la remplir.
- **Comptes client** : invitez un client par e-mail depuis l'onglet Accès d'un site. Il lit la documentation et la topologie des sites qui lui sont accordés, et rien d'autre : ni identifiant, ni boîtier, ni fichier, ni session, ni réglage.
- **Serveur MCP pour les assistants IA** : une clé d'API par utilisateur, qui porte ses droits. L'assistant lit la documentation du site et l'écrit (réseaux, équipements, ports et VLAN, liens, fichiers), et lance des commandes sur les équipements du site à travers le boîtier : celles en lecture seule aussitôt, les autres après l'approbation d'une personne dans le hub, ou directement en mode Go activé par le propriétaire de la clé ; reload, effacement et consorts attendent toujours une personne. Il n'obtient jamais la valeur d'un identifiant. Voir [`docs/fr/mcp.md`](docs/fr/mcp.md).
- **Bibliothèque** : vos documents et images, envoyés vers un boîtier en un clic.
- **Parc** : profils réseau, réglages et mises à jour des boîtiers pilotés depuis le hub.
- **Rebond SSH** : `ssh -J` par le hub jusqu'au boîtier, avec vos clés.

**Sur place, sur le boîtier**

- **Wi-Fi de gestion et page web locale**, pensée pour le téléphone.
- **Mode client** : la personne sur place suit des étapes et démarre une opération préparée (une mise à jour IOS, par exemple) sans rien voir des identifiants.
- **Mode technicien** : identifiant et PIN personnels, vérifiés sur le boîtier même sans hub ; ou, sans PIN, une clé de sécurité (YubiKey) enregistrée comme passkey dans le hub, branchée sur le boîtier et touchée.
- **Menu SSH** : réseau, console, fichiers, scripts, capture, scan.

**Sécurité**

- Second facteur obligatoire (TOTP, passkeys).
- Mot de passe oublié : un lien à usage unique envoyé par e-mail, valable une heure, quand le SMTP et l'URL publique sont réglés.
- Groupes de droits : vous réglez ce que chaque compte peut faire, droit par droit.
- Données du hub chiffrées par une clé maîtresse que vous gardez.
- Scripts et mises à jour de l'agent vérifiés par signature.
- Le boîtier ne garde aucun mot de passe d'équipement.

Le modèle de confiance, ce que chaque mécanisme protège et ce qu'il ne protège pas : [`docs/fr/security.md`](docs/fr/security.md).

## Installation

### 1. Le hub

Il faut Docker avec Compose v2, un nom de domaine servi en HTTPS par un proxy inverse, et un port UDP (51820) ouvert pour le tunnel.

```sh
mkdir relais && cd relais
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.30.2/docker-compose.yml
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.30.2/.env.example
curl -fL --create-dirs -o deploy/hub/screen-seccomp.json https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.30.2/deploy/hub/screen-seccomp.json
cp .env.example .env && chmod 600 .env
echo "RELAIS_MASTER_KEY=$(openssl rand -base64 32)" >> .env
# éditer .env : RELAIS_PUBLIC_URL, RELAIS_WG_ENDPOINT, RELAIS_AGENT_URL
docker compose up -d
docker compose logs relais-hub | grep "jeton d'installation" | tail -n 1
```

Ouvrez `https://relais.example.com/setup`, collez le jeton d'installation et suivez l'assistant.

**Gardez la clé maîtresse hors du serveur.** Sans elle, rien de ce que le hub stocke ne se relit.

Proxy inverse, variables, sauvegardes, restauration : [`docs/fr/hub-install.md`](docs/fr/hub-install.md).

### 2. Un boîtier

Sur Debian 13 ou Raspberry Pi OS 13, avec un code d'appairage créé dans le hub (Boîtiers › Ajouter) :

```sh
curl -fsSL https://raw.githubusercontent.com/Ops-Lorva/relais/agent-1.6.2/deploy/install.sh \
  | sudo sh -s -- --version 1.6.2 --hub https://relais.example.com --code XXXX-XXXX
```

Le script ajoute le dépôt APT signé de Relais et installe le paquet `relais-agent`.

Préparer un boîtier et l'envoyer chez un client : [`docs/fr/box-install.md`](docs/fr/box-install.md).

### 3. Ou l'agent lite, sur un serveur que vous avez déjà

Pour un serveur qui a déjà un rôle (une VM de contrôleur UniFi, par exemple) : amd64 ou arm64, Debian 12 ou 13, Ubuntu 22.04 à 26.04. HTTPS sortant seulement, comptes sans privilèges, aucun port en écoute, et rien de changé sur l'hôte : ni pare-feu, ni réseau, ni nom, ni configuration SSH ; l'installeur ajoute seulement les outils réseau absents (`nmap`, `tshark`, `traceroute`, `iputils-ping`), sauf avec `--no-tools`. Il donne SSH et telnet vers les équipements du site, un shell, les outils réseau et les voisins ; l'interface web des équipements quand le hub la rend ; ni console série, ni scripts, ni profils réseau, ni mise à jour automatique.

Installation : [`docs/fr/lite-install.md`](docs/fr/lite-install.md).

## Documentation

| Je veux… | Page |
|---|---|
| installer mon hub | [Installer le hub](docs/fr/hub-install.md) |
| préparer un boîtier | [Installer un boîtier](docs/fr/box-install.md) |
| travailler sur un site | [Utiliser un boîtier](docs/fr/box-usage.md) |
| documenter un site | [Documenter un site](docs/fr/site-doc.md) |
| brancher un assistant IA | [Clés d'API et serveur MCP](docs/fr/mcp.md) |
| utiliser un serveur que j'ai déjà | [Agent lite](docs/fr/lite-install.md) |
| écrire et publier mes scripts | [Scripts](docs/fr/scripts.md), [Signature](docs/fr/signing.md) |
| comprendre ce que Relais protège | [Sécurité](docs/fr/security.md) |
| mettre à jour | [Mise à jour](docs/fr/upgrade.md) |
| savoir ce qui a été vérifié avant la v1 | [Recette de la 1.0.0](docs/fr/recette-v1.md) |

Pour les contributeurs : [protocole entre l'agent et le hub](docs/protocole-agent.md), [paquet Debian et dépôt APT](docs/paquet-deb.md).

## Versions

Le hub et l'agent sont publiés séparément :

| Tag | Publie |
|---|---|
| `hub-X.Y.Z` | l'image `ghcr.io/ops-lorva/relais-hub:X.Y.Z` |
| `agent-X.Y.Z` | le paquet `relais-agent` (arm64, armhf, amd64), le paquet `relais-agent-lite` (amd64, arm64), les binaires et `relais-sign` |

Il n'y a pas d'image `latest` : épinglez la version dans `docker-compose.yml`. Un agent plus ancien reste utilisable avec un hub plus récent ; mettez le hub à jour d'abord.

## Feuille de route

Hors périmètre : inventaire automatique, autres marques que Cisco dans le catalogue officiel, application mobile.

## Développement

```sh
make test    # go vet et go test
make build   # bin/relais-hub
make image   # image Docker du hub
make agent   # binaires de l'agent
```

Go 1.27 ou plus récent.

## Sécurité et licence

Pour signaler une faille, voir [`SECURITY.md`](SECURITY.md) ; merci de ne pas ouvrir de ticket public.

MIT, voir [`LICENSE`](LICENSE).
