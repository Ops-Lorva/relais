[English](../en/index.md) · **Français**

# Documentation de Relais 1.0

Relais donne à un technicien, depuis son navigateur, l'accès à l'équipement réseau d'un site client (console série, SSH, réseau) par un petit boîtier posé sur place. Deux pièces :

- le **hub** (`relais-hub`), un conteneur Docker sur un serveur que vous tenez : interface web, comptes, sites, bibliothèque de fichiers, scripts, enregistrements ;
- l'**agent** (`relais-agent`), un paquet Debian installé sur le boîtier (Raspberry Pi) : il appelle le hub, jamais l'inverse, et relaie les consoles USB branchées sur lui.

## Par où commencer

| Je veux… | Page |
|---|---|
| installer mon hub | [Installer le hub](hub-install.md) |
| préparer un boîtier et l'envoyer chez un client | [Installer un boîtier](box-install.md) |
| travailler sur un site à travers un boîtier | [Utiliser un boîtier](box-usage.md) |
| écrire et publier mes propres scripts | [Scripts](scripts.md), puis [Signature](signing.md) |
| savoir ce que Relais protège, et ce qu'il ne protège pas | [Sécurité](security.md) |
| passer d'une 0.6 ou d'une 0.7 à la 1.0 | [Mise à jour](upgrade.md) |
| savoir ce qui a été vérifié avant la 1.0.0 | [Recette de la 1.0.0](recette-v1.md) |

Ordre conseillé pour un premier déploiement : hub, puis un boîtier à l'atelier, puis un script.

## Références pour les contributeurs

- [Protocole entre l'agent et le hub](../protocole-agent.md)
- [Paquet Debian de l'agent et dépôt APT](../paquet-deb.md)

## Conventions

Les exemples utilisent `relais.example.com` pour le hub, `192.0.2.0/24` et `198.51.100.0/24` (adresses de documentation) pour les adresses publiques, et `192.168.1.0/24` pour le réseau d'un client. Remplacez-les par les vôtres.
