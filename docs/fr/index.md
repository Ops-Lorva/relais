[English](../en/index.md) · **Français**

# Documentation de Relais 1.0

Relais donne à un technicien, depuis son navigateur, l'accès aux équipements réseau d'un site client (console série, SSH, réseau). Il passe par un petit boîtier posé sur place. Deux pièces :

- le **hub** (`relais-hub`) : un conteneur Docker sur un serveur que vous tenez. Interface web, comptes, sites, bibliothèque de fichiers, scripts, enregistrements.
- l'**agent** (`relais-agent`) : un paquet Debian installé sur le boîtier (Raspberry Pi). Il appelle le hub, jamais l'inverse, et relaie les consoles USB branchées sur lui.

<p align="center"><img src="../img/schema-fr.svg" alt="Schéma : le technicien joint le hub en HTTPS ; le boîtier, sur le site client, ouvre un tunnel sortant vers le hub et atteint les consoles et le réseau du client." width="900"></p>

## Par où commencer

| Je veux… | Page |
|---|---|
| installer mon hub | [Installer le hub](hub-install.md) |
| préparer un boîtier et l'envoyer chez un client | [Installer un boîtier](box-install.md) |
| se servir d'un serveur existant (contrôleur UniFi…) comme boîtier, sans le changer | [Installer l'agent lite](lite-install.md) |
| travailler sur un site à travers un boîtier | [Utiliser un boîtier](box-usage.md) |
| documenter un site : réseaux, équipements, baies | [Documenter un site](site-doc.md) |
| donner à une IA la lecture de la documentation des sites | [Clés d'API et serveur MCP](mcp.md) |
| écrire et publier mes propres scripts | [Scripts](scripts.md), puis [Signature](signing.md) |
| savoir ce que Relais protège, et ce qu'il ne protège pas | [Sécurité](security.md) |
| passer à la 1.0.1, ou d'une 0.x à la 1.0 | [Mise à jour](upgrade.md) |
| savoir ce qui a été vérifié avant la 1.0.0 | [Recette de la 1.0.0](recette-v1.md) |

Pour un premier déploiement : le hub, puis un boîtier à l'atelier, puis un script.

## Références pour les contributeurs

- [Protocole entre l'agent et le hub](../protocole-agent.md)
- [Paquet Debian de l'agent et dépôt APT](../paquet-deb.md)

## Conventions

Dans les exemples :

- `relais.example.com` est le hub ;
- `192.0.2.0/24` et `198.51.100.0/24` (adresses de documentation) sont des adresses publiques ;
- `192.168.1.0/24` est le réseau d'un client.

Remplacez-les par les vôtres.
