[English](../en/box-usage.md) · **Français**

# Utiliser un boîtier

Un boîtier se joint de trois façons :

| Par | Comment | Pour qui |
|---|---|---|
| le hub | fiche du boîtier dans le navigateur ; rebond `ssh -J` | les techniciens du site, de partout |
| le Wi‑Fi de gestion | page `http://10.42.0.1`, SSH `tech@10.42.0.1` | le client (mode client) et les techniciens sur place |
| le réseau du client (`eth0`) | page `https://<adresse du boîtier>`, SSH | les techniciens, depuis une adresse privée |

## Fiche du boîtier

Boîtiers › un boîtier. Onglets :

| Onglet | Contenu |
|---|---|
| Aperçu | état, tunnel, site, carte **Connexions** (consoles et adresses SSH déclarées), Prêt à partir, Administration (site, Wi‑Fi, révocation) |
| Terminal | console, shell du boîtier, ou SSH vers une adresse déclarée |
| Scripts | scripts publiés vers ce boîtier, exécutions |
| Outils | ping, traceroute, DNS, scan, capture, lancés par le boîtier |
| Réseau | profils réseau du boîtier, activation |
| Historique | sessions, exécutions, journal du boîtier |

Un technicien ne voit que les boîtiers de ses sites. Ouvrir un terminal et les actions sensibles demandent un second facteur récent (moins de 15 minutes).

## Terminal

- **Console** : un port par adaptateur série (`console1`…), avec le nom d'hôte lu sur l'invite. Le terminal est partagé : une seule personne a le clavier, les autres regardent et peuvent « prendre la main ». La vitesse est détectée seule.
- **Shell** : un shell sur le boîtier, sous un compte à part (`relais-shell`) : pas de `sudo`, pas d'accès à l'état de l'agent, système en lecture seule ; `ping`, `traceroute`, `nmap`, `ssh`, `telnet` vers le réseau du client.
- **SSH vers un équipement** : vers une **adresse déclarée** du boîtier. Seul un admin la déclare (Aperçu, Connexions, « Ajouter une adresse SSH », sous élévation) : une IPv4 privée (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`), jamais un nom ni une adresse publique. Le client SSH tourne dans le hub, ses octets passent par le boîtier. Identifiant : un identifiant du site (ses secrets ne quittent pas le hub), ou saisi à la main.
- **Clé d'hôte** : retenue à la première connexion. Une clé changée est refusée avant toute authentification, les deux empreintes s'affichent, et seul un admin accepte la nouvelle. Les algorithmes anciens des vieux IOS sont acceptés en dernier recours, et notés au journal.

Chaque session est enregistrée et se relit dans Activité › Sessions.

## Sauvegarder une configuration

Depuis la console ou le SSH ouvert, **Sauvegarder la configuration** lance le script publié vers ce boîtier qui porte le rôle `sauvegarde-config` (celui du catalogue officiel, voir [Scripts](scripts.md)). Il dépose la running-config et la startup-config, rangées dans **Site › Fichiers › Configurations** :

```
sw-acces-01_2026-12-05_1430.cfg           running-config
sw-acces-01_2026-12-05_1430-startup.cfg   startup-config
```

Ce dossier est **sensible** : télécharger, envoyer vers un boîtier, déposer ou déplacer un fichier demande une confirmation d'identité, et chaque accès est journalisé.

Un script peut faire écrire la configuration en TFTP sur le boîtier (`copy running-config tftp://…`). **Le TFTP n'est ouvert en écriture que pendant l'action** qui l'attend, et seulement à l'équipement visé (adresse de la connexion, ou celle que le script donne). Sans adresse connue (console), la fenêtre dure 5 minutes et n'admet qu'un dépôt, de 8 Mio au plus, retenu sur le boîtier jusqu'à la fin de l'action : il n'est remis au hub que si l'action réussit, et s'il vient d'une des adresses que le script annonce ensuite ; sinon il est écarté et l'action échoue (toute adresse du réseau a pu prendre cette place). Un `copy … tftp://` tapé à la main, hors action, est refusé. Un dépôt remis au hub est retiré du boîtier une heure plus tard.

## Mettre à jour l'IOS

Relais ne fournit **aucune image IOS** : chacun apporte les siennes, avec les droits qui vont avec. Déposez l'image dans la Bibliothèque (ou les Fichiers du site), puis, depuis la console ou le SSH ouvert, **Mettre à jour l'IOS** : le hub propose les scripts publiés vers le boîtier qui prennent une image (`ios-upgrade` du catalogue). Le boîtier télécharge l'image, vérifie ses empreintes et la sert à l'équipement en HTTP (`8069`) ou TFTP. Plateforme, modèle, ROMMON et place sur la flash sont vérifiés par le script, sur l'équipement, au lancement.

Pour laisser le client la lancer lui-même : une opération préparée (plus bas).

## Page locale et PIN

**Sur le Wi‑Fi de gestion**, `http://10.42.0.1` ouvre le **mode client** : voyants (alimentation, réseau, hub, câble console), profils réseau préparés, opération préparée avec son bouton « Démarrer », réglages en lecture seule.

**Mode technicien** : Connexion, son nom, son **PIN**. Chaque technicien règle son PIN dans Mon compte › Accès terrain : 8 à 12 chiffres (un PIN plus court, d'avant la 1.0, marche encore mais est signalé à changer). Le boîtier le vérifie sur place, même sans hub ; après cinq échecs, l'identifiant est bloqué quelques minutes depuis ce poste. Le mode technicien ouvre Réseau, Console, Fichiers, Outils, Hub et Réglages ; chaque entrée est remontée au hub, au nom du technicien.

**Sur le réseau du client**, la page est en HTTPS seulement, en mode technicien seulement, et seulement si le réglage « page web depuis le réseau client » l'ouvre. Le certificat est auto-signé : comparez son empreinte à celle de l'étiquette avant de taper votre PIN.

## Opérations préparées

Une opération préparée laisse le client lancer d'un bouton un script entièrement réglé, typiquement une mise à jour IOS. Scripts › Opérations, « Préparer une opération » (ou « Préparer pour le client » depuis le terminal) : boîtier, connexion, script `public: client`, image, identifiant du site, validité (1, 3 ou 7 jours), titre montré au client.

Le boîtier reçoit l'opération sans aucun secret et prépare l'image. Le client appuie sur « Démarrer » sur la page locale ; les identifiants partent du hub à ce moment seulement, donc **le hub doit être joignable**. Le client ne voit que les étapes, jamais la sortie. Un technicien annule une opération tant qu'elle n'a pas démarré.

## Wi‑Fi de gestion

Le boîtier tient un point d'accès WPA2 sur `wlan0` (`10.42.0.1`, DHCP pour les clients). Avant rattachement, c'est le Wi‑Fi tiré à l'installation ; ensuite, celui du hub, **le même pour tout le parc** (Réglages › Boîtiers). Rien n'est transféré du Wi‑Fi vers le réseau du client : un téléphone n'y voit que le boîtier.

Un admin tire un nouveau mot de passe en un clic, et coupe le Wi‑Fi pour tout le parc ou pour un boîtier (carte Administration). Un boîtier révoqué rallume son Wi‑Fi d'installation, seul accès local pour le rattacher.

## Liaison de secours

Le boîtier joint le hub par le tunnel WireGuard (UDP). Si l'UDP est bloqué chez le client, il passe par le lien de secours, un WebSocket en HTTPS vers `RELAIS_AGENT_URL`, et réessaie le tunnel toutes les 5 minutes. Tout marche par les deux (consoles, shell, rebond, scripts, fichiers), plus lentement en secours. La fiche du boîtier et la page Hub du boîtier disent par où il passe, et pourquoi.

## SSH et rebond

Tous les techniciens entrent sous le compte `tech`, avec la clé SSH publique déposée dans Mon compte › Accès terrain ; le hub la pousse aux boîtiers de leurs sites et la retire en moins d'une minute quand l'accès se perd. `tech` est administrateur par `sudo`. La connexion arrive dans un menu (flèches puis Entrée, ou le numéro) ; `ssh tech@… commande`, `scp` et `sftp` passent sans menu. Aucun transfert SSH (`-L`, `-R`, `-D`) n'est permis.

| Entrée | Contenu |
|---|---|
| Réseau | adresses, passerelle, voisin CDP/LLDP ; profils : nouveau, activer à l'essai (le précédent revient au bout de 90 s sans confirmation), confirmer |
| Console | ports série et leur vitesse ; console partagée : `~m` prend le clavier, `~b` envoie un Break, `~.` quitte |
| Fichiers | dossiers Échange, Dépôts (TFTP) et Captures ; la commande `scp` pour déposer ou reprendre un fichier |
| Capture, Scan | interface, durée et filtre ; type de scan et cible (un /22 au plus) |
| Hub | rattachement et état du lien avec sa cause ; rattacher à un hub (adresse et code d'appairage) |
| Shell | un shell `bash` ; `exit` revient au menu |
| Scripts | scripts du boîtier, lancés sur place (hub injoignable compris) |

Un terminal trop petit pour le menu (ou l'agent injoignable) reçoit directement le shell.

À distance, par le rebond du hub :

```sh
ssh -J lea@relais.example.com:2222 tech@relais-07
```

Mon compte › Accès terrain donne l'empreinte du rebond, et « Config SSH » télécharge un `relais.conf` avec un bloc par boîtier visible (`Include ~/.ssh/relais.conf` en tête de `~/.ssh/config`, puis `ssh relais-07`).

**Clé du rebond.** Le hub tire sa clé d'hôte Ed25519 au premier démarrage et la garde, scellée par la clé maîtresse, dans sa base : elle survit à une mise à jour et à une restauration. Au premier `ssh -J`, comparez l'empreinte `SHA256:…` qu'affiche ssh avec celle de la carte « Rebond SSH » (Mon compte › Accès terrain), ou avant :

```sh
ssh-keyscan -p 2222 -t ed25519 relais.example.com 2>/dev/null | ssh-keygen -lf -
```

`relais.conf` porte la clé elle-même (`StrictHostKeyChecking yes`) : aucune question, et une autre clé est refusée. Une clé qui change sans réinstallation du hub est une alerte, pas une formalité : ne l'acceptez pas avant d'avoir vérifié la carte. Après un hub réinstallé sans restauration, retéléchargez `relais.conf` (et `ssh-keygen -R '[relais.example.com]:2222'` pour un `ssh -J` simple).

## Fichiers vers les équipements

Un fichier de la Bibliothèque se **prépare** sur un boîtier pour une durée choisie ; le boîtier le vérifie (SHA-512, MD5) puis le sert, en lecture seule, sous son nom :

```
copy http://192.168.1.3:8069/c9200.bin flash:
copy tftp://192.168.1.3/startup.cfg flash:
verify /md5 flash:c9200.bin
```

Préférez HTTP pour une image : TFTP s'arrête à 32 Mio en blocs de 512 octets. Côté boîtier, le dossier d'échange `/srv/relais/echange` (`~tech/echange`) sert aux techniciens (`scp`, page locale).

## Boîtier révoqué

Révoqué depuis le hub (carte Administration), le boîtier perd son tunnel et son jeton, met de côté son identité et ce qu'il avait reçu (sans rien supprimer), revient à ses réglages d'installation et attend un nouvel appairage ([Installer un boîtier](box-install.md)).
