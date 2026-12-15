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

- **Aperçu** : état, tunnel, site. Carte **Connexions** (consoles et adresses SSH déclarées), carte Prêt à partir, carte Administration (site, Wi‑Fi, révocation).
- **Terminal** : console, shell du boîtier, ou SSH vers une adresse déclarée.
- **Web** : la page web d'un équipement du site, ouverte par le boîtier.
- **Scripts** : scripts publiés vers ce boîtier, exécutions.
- **Outils** : ping, traceroute, DNS, scan, capture, lancés par le boîtier.
- **Réseau** : profils réseau du boîtier, activation.
- **Historique** : sessions, exécutions, journal du boîtier.

Un technicien ne voit que les boîtiers de ses sites. Ouvrir un terminal et les actions sensibles demandent un second facteur récent (selon le réglage « Confirmation d'identité » du hub).

## Terminal

- **Console** : un port par adaptateur série (`console1`…), avec le nom d'hôte lu sur l'invite. La vitesse est détectée seule. Le terminal est partagé : une seule personne a le clavier, les autres regardent et peuvent « prendre la main ».
- **Shell** : un shell sur le boîtier, sous un compte à part (`relais-shell`). Pas de `sudo`, pas d'accès à l'état de l'agent, système en lecture seule. `ping`, `traceroute`, `nmap`, `ssh`, `telnet` vers le réseau du client.
- **SSH vers un équipement** : vers une **adresse déclarée** du boîtier. Le client SSH tourne dans le hub ; ses octets passent par le boîtier. Identifiant : un identifiant du site (ses secrets ne quittent pas le hub), ou saisi à la main.
- **Clé d'hôte** : retenue à la première connexion. Une clé changée est refusée avant toute authentification. Les deux empreintes s'affichent, et il faut le droit « Adresses déclarées » pour accepter la nouvelle. Les algorithmes anciens des vieux IOS sont acceptés en dernier recours, et notés au journal.

Déclarer une adresse SSH demande le droit « SSH et telnet » (le groupe Technicien livré l'a) : Aperçu, Connexions, « Ajouter une adresse SSH », sous élévation. C'est une adresse IP, IPv4 ou IPv6, privée ou publique, que le boîtier joint par son routage (agent 1.7.0 ou plus récent ; un agent plus ancien ne joint que les adresses privées) ; jamais un nom, ni le bouclage, le lien local ou le multicast.

## Web

L'onglet Web ouvre l'interface web d'un équipement du site (switch, pare-feu, point d'accès) sans VPN ni redirection de port. Saisissez son adresse (`192.168.1.1`, `https://10.0.0.2:8443/`), puis « Ouvrir ».

La page ne se charge pas dans votre navigateur. Un Chromium tourne sur le boîtier, et le hub affiche son écran : vous cliquez et tapez comme sur place. « Précédent » et « Recharger » agissent sur ce navigateur.

- **Adresses** : toute adresse IP que joint le boîtier, privée ou publique, en `http` ou `https` ; le routage du boîtier décide (une adresse publique demande l'agent 1.7.0 ou plus). Pas de nom, pas d'identifiants dans l'adresse. Le navigateur ne joint ni le boîtier lui-même, ni ses tunnels, ni la boucle locale, ni le lien-local. Les noms ne sont pas résolus : ce qu'une page charge par nom (polices, scripts d'un CDN) reste dehors.
- **Certificats** : les certificats auto-signés des équipements sont acceptés sans avertissement.
- **Rien n'est gardé** : le navigateur démarre sur un profil vide, jeté à la fermeture avec les mots de passe saisis, les cookies et les téléchargements.
- **Pas de fichiers** quand l'écran est rendu à côté du hub : rien à envoyer à un équipement (firmware) ni à télécharger depuis lui.
- **Un écran à la fois** par boîtier. Il se ferme après 30 minutes sans clavier ni souris, et au plus tard après 8 heures.
- **Boîtier déplacé** : quand le boîtier passe sur un autre site (ou revient au bureau), son écran se ferme aussitôt, avec ses cookies, son stockage et son historique.

Quand l'écran est rendu à côté du hub (`relais-screen`), la barre est celle de l'écran :

- le champ d'adresse montre l'adresse complète de la page, `http://` ou `https://` compris, et suit chaque changement de page (redirection, lien, page qui change elle-même son adresse) ; « Certificat non vérifié » signale une page https dont le navigateur n'a pas pu vérifier le certificat ;
- ←, →, ↻ (✕ pendant un chargement) agissent sur ce navigateur ; une adresse saisie là s'ouvre dans le même écran ;
- **Favoris** liste les favoris du site, les mêmes pour tous les boîtiers et tous les comptes du site, et les adresses de ses fiches d'équipement. « Ajouter cette page » et × demandent le droit « Documenter le site » ;
- **Identifiants** (droit « Voir les mots de passe », sous élévation comme Voir) liste les identifiants du site qui ont un mot de passe, ceux rattachés à l'équipement de la page en premier. Après une confirmation qui nomme l'adresse visée, le hub saisit l'utilisateur et le mot de passe dans le formulaire de connexion de la page. Le hub n'envoie jamais le mot de passe à votre navigateur (une page qui l'affiche, par un bouton « afficher le mot de passe », l'affiche à l'écran) ; le journal note qui, quel identifiant et quelle adresse, jamais la valeur.
- **Journal** : chaque ouverture est écrite au journal du boîtier, avec l'adresse visée. L'écran n'est pas enregistré.

Ouvrir un écran demande un second facteur récent, comme un terminal. Le boîtier doit avoir Chromium et `tigervnc-standalone-server` : le script d'installation les pose. Sur un petit boîtier (1 Go de mémoire), les interfaces lourdes sont lentes ; le navigateur est plafonné à 512 Mo pour ne jamais gêner l'agent.

Chaque session est enregistrée et se relit dans Activité › Sessions.

## Identifiants du site

Site › Identifiants liste les identifiants du site. Leurs valeurs s'affichent en ●●●●.

- **Voir** affiche les valeurs (utilisateur, mot de passe, enable, SNMP, clé SSH privée si elle est gardée), chacune avec un bouton Copier. Ouvert à tout compte qui voit le site, sous élévation.
- **Masquer**, ou 30 secondes, remet les ●●●● et retire les valeurs de la page.
- Chaque affichage est noté au journal : qui, l'identifiant, le site. Jamais la valeur.
- Créer, modifier et retirer un identifiant demandent le droit « Identifiants ». Voir [Groupes de droits](security.md#groupes-de-droits).

**Exporter** télécharge les connexions du site dans un fichier qu'importe le gestionnaire de mots de passe d'un navigateur, pour qu'il remplisse la bonne connexion sur la page web de chaque équipement. Même droit que **Voir** (« Voir les mots de passe »), sous élévation. Choisissez le format :

- Chrome, Edge, Brave, Opera ;
- Firefox ;
- Safari, Mots de passe d'Apple.

Ce que contient le fichier :

- seulement les identifiants qui ont un utilisateur et un mot de passe ; communautés SNMP, clés SSH et mots de passe enable restent dans le hub ;
- une ligne par adresse de chaque fiche d'équipement rattachée à l'identifiant (son adresse, ses interfaces, ses ports), nommée « site – équipement » ;
- par adresse, une ligne par port web que la dernière analyse des ports de son réseau a trouvé ouvert (80, 443, 8080, 8443…) ; aucun connu, `https://` et `http://` ;
- un identifiant rattaché à aucun équipement qui a une adresse est écarté.

Le fichier est construit pour le seul téléchargement et jamais gardé sur le hub. Chaque export est noté au journal (« Exporte les mots de passe pour un navigateur ») : qui, le site, le format, le nombre d'identifiants, de lignes et d'écartés. Jamais une valeur. Les valeurs sont écrites telles quelles : le fichier est fait pour un navigateur, ne l'ouvrez pas dans un tableur, et supprimez-le une fois importé.

Sur la fiche d'un identifiant :

- **Voir** pose les valeurs dans les champs, en clair, sous élévation. **Masquer** les remet en points. Une fois les valeurs posées, un champ vidé est effacé à l'enregistrement.
- Sans « Voir », un champ laissé vide garde sa valeur ; la case « Effacer » la retire.
- **Anciennes valeurs** : chaque valeur remplacée ou effacée y reste, avec la date et l'auteur du changement. « Voir » les affiche, sous élévation ; c'est noté au journal.

Pourquoi c'est ouvert : voir [Sécurité](security.md#modèle-de-confiance).

## Lancer un script

Depuis le terminal (Lancer un script), l'onglet Scripts du boîtier, la section Scripts ou la fiche d'un script. Après « Lancer », le hub ouvre la **page de suivi** de l'exécution (`/executions/{id}`) :

- les étapes passent au vert une à une ;
- la sortie arrive au fil de l'eau. Chaque étape finie y est écrite à son tour : `✓ libellé · message`, ou `✗` en échec ;
- un script arrêté par sa durée maximale finit en échec avec le motif « Durée maximale dépassée (30 min) ».

Écrire un script : [Scripts](scripts.md).

## Sauvegarder une configuration

Depuis la console ou le SSH ouvert, **Sauvegarder la configuration** lance le script publié vers ce boîtier qui porte le rôle `sauvegarde-config` (celui du catalogue officiel). Il dépose la running-config et la startup-config dans **Site › Fichiers › Configurations** :

```
sw-acces-01_2026-12-05_1430.cfg           running-config
sw-acces-01_2026-12-05_1430-startup.cfg   startup-config
```

Ce dossier est **sensible**. Télécharger, envoyer vers un boîtier, déposer ou déplacer un fichier demande une confirmation d'identité. Chaque accès est journalisé.

Un script peut faire écrire la configuration en TFTP sur le boîtier (`copy running-config tftp://…`). **Le TFTP n'est ouvert en écriture que pendant l'action** qui l'attend :

- seulement pour l'équipement visé : l'adresse de la connexion, ou celle que le script donne ;
- sans adresse connue (console), la fenêtre dure 5 minutes et n'admet qu'un dépôt de 8 Mio au plus. Le boîtier le retient jusqu'à la fin de l'action. Il ne le remet au hub que si l'action réussit et que le dépôt vient d'une adresse annoncée ensuite par le script. Sinon il l'écarte et l'action échoue : toute adresse du réseau a pu prendre cette place ;
- un `copy … tftp://` tapé à la main, hors action, est refusé ;
- un dépôt remis au hub est retiré du boîtier une heure plus tard.

## Mettre à jour l'IOS

Relais ne fournit **aucune image IOS**. Chacun apporte les siennes, avec les droits qui vont avec.

1. Déposez l'image dans la Bibliothèque, ou dans les Fichiers du site.
2. Depuis la console ou le SSH ouvert, **Mettre à jour l'IOS**. Le hub propose les scripts publiés vers le boîtier qui prennent une image (`ios-upgrade` du catalogue).
3. Le boîtier télécharge l'image, vérifie ses empreintes et la sert à l'équipement en HTTP (`8069`) ou en TFTP.

Le script vérifie au lancement, sur l'équipement : plateforme, modèle, ROMMON, place sur la flash.

Pour laisser le client la lancer lui-même : une [opération préparée](#opérations-préparées).

## Page locale et PIN

**Sur le Wi‑Fi de gestion**, `http://10.42.0.1` ouvre le **mode client** :

- voyants : alimentation, réseau, hub, câble console ;
- profils réseau préparés ;
- opération préparée, avec son bouton « Démarrer » ;
- réglages en lecture seule.

**Mode technicien** : Connexion, son nom, son **PIN**. Il ouvre Réseau, Console, Fichiers, Outils, Hub et Réglages.

- Chaque technicien règle son PIN dans Mon compte › Accès terrain : 8 à 12 chiffres. Un PIN plus court, d'avant la 1.0, marche encore mais est signalé à changer.
- Le boîtier le vérifie sur place, même sans hub.
- Après cinq échecs, l'identifiant est bloqué quelques minutes depuis ce poste.
- Chaque entrée est remontée au hub, au nom du technicien.

**Clé de sécurité** : une passkey enregistrée dans le hub (Mon compte › Sécurité), une YubiKey par exemple, ouvre le mode technicien sans taper le PIN. Branchez-la sur le boîtier, choisissez « Entrer avec la clé de sécurité » et touchez-la dans les 30 secondes ; le boîtier la vérifie avec la clé publique reçue du hub. La session se ferme quand la clé est retirée depuis plus longtemps que le réglage du hub « Clé de sécurité retirée du boîtier ».

**Sur le réseau du client**, la page n'existe que si le réglage « page web depuis le réseau client » l'ouvre. Elle est en HTTPS seulement, en mode technicien seulement. Le certificat est auto-signé : comparez son empreinte à celle de l'étiquette avant de taper votre PIN.

## Opérations préparées

Une opération préparée laisse le client lancer d'un bouton un script entièrement réglé, typiquement une mise à jour IOS.

1. Scripts › Opérations, « Préparer une opération » (ou « Préparer pour le client » depuis le terminal).
2. Choisissez : boîtier, connexion, script `public: client`, image, identifiant du site, validité (1, 3 ou 7 jours), titre montré au client.
3. Le boîtier reçoit l'opération sans aucun secret et prépare l'image.
4. Le client appuie sur « Démarrer » sur la page locale. Les identifiants partent du hub à ce moment seulement : **le hub doit être joignable**.

Le client ne voit que les étapes, jamais la sortie. Un technicien annule une opération tant qu'elle n'a pas démarré.

## Wi‑Fi de gestion

Le boîtier tient un point d'accès WPA2 sur `wlan0` (`10.42.0.1`, DHCP pour les clients).

- Avant rattachement, c'est le Wi‑Fi tiré à l'installation.
- Ensuite, c'est celui du hub, **le même pour tout le parc** (Réglages › Boîtiers).
- Le Wi‑Fi donne accès à internet quand le boîtier en a un, par sa sortie. Rien n'est transféré vers le réseau du client (adresses privées) : un téléphone n'y voit que le boîtier.

Un admin tire un nouveau mot de passe en un clic. Il coupe le Wi‑Fi pour tout le parc, ou pour un boîtier (carte Administration). Un boîtier révoqué rallume son Wi‑Fi d'installation : c'est le seul accès local pour le rattacher.

## Liaison de secours

Le boîtier joint le hub par le tunnel WireGuard (UDP). Si l'UDP est bloqué chez le client, il passe par le lien de secours : un WebSocket en HTTPS vers `RELAIS_AGENT_URL`.

- En secours, il réessaie le tunnel toutes les 5 minutes.
- Après une coupure d'Internet sur le site, il revient de lui-même au tunnel dès que le réseau revient.
- Tout marche par les deux chemins (consoles, shell, rebond, scripts, fichiers), plus lentement en secours.
- La fiche du boîtier et la page Hub du boîtier disent par où il passe, et pourquoi.

## SSH et rebond

Tous les techniciens entrent sous le compte `tech`, avec la clé SSH publique déposée dans Mon compte › Accès terrain.

- Le hub pousse cette clé aux boîtiers de leurs sites. Il la retire en moins d'une minute quand l'accès se perd.
- `tech` est administrateur par `sudo`.
- `ssh tech@… commande`, `scp` et `sftp` passent sans menu.
- Aucun transfert SSH (`-L`, `-R`, `-D`) n'est permis.

Les empreintes de clé s'affichent abrégées, par exemple `SHA256:RMIffPnaTdv…Zc4MQ`. L'empreinte entière apparaît au survol et part entière à la copie.

### Menu SSH

Une connexion interactive arrive dans un menu. On choisit avec les flèches puis Entrée, ou avec le numéro. `q` revient en arrière ou quitte.

```
 relais-07                                                        v1.0.1

 ● Hub      en ligne · tunnel
 ● Réseau   atelier 192.0.2.20
 ● Console  console1 SW-J5

 Équipement
 ▌1 Console      1 port
  2 Scripts           2
  3 Fichiers

 Réseau
  4 Profils     atelier
  5 Scan
  6 Capture

 Boîtier
  7 Hub
  8 Shell

 ↑↓ Entrée · 1-8 · q quitter
```

En haut, trois lignes d'état : hub, réseau, console. La pastille est verte si tout va bien, orange pour un profil à l'essai, rouge pour un hub hors ligne, un réseau sans adresse ou un équipement muet.

Les entrées :

- **Console** : ports série et leur vitesse. Console partagée : `~m` prend le clavier, `~b` envoie un Break, `~.` quitte.
- **Scripts** : scripts du boîtier, lancés sur place, hub injoignable compris. Aussi : dernières exécutions, dépôt d'un script local, clés en attente.
- **Fichiers** : dossiers Échange, Dépôts (TFTP) et Captures. La commande `scp` pour déposer ou reprendre un fichier.
- **Profils** : adresses, passerelle, voisin CDP/LLDP. Nouveau profil ; activer : depuis la page locale, le profil s'applique tout de suite, sans essai ni retour (agent 1.4.0). Activé depuis le hub, il reste à l'essai : le précédent revient au bout de 90 s si le boîtier ne rejoint pas le hub.
- **Scan** : type de scan et cible (un /22 au plus).
- **Capture** : interface, durée et filtre.
- **Hub** : rattachement et état du lien, avec sa cause. Rattacher à un hub (adresse et code d'appairage).
- **Shell** : un shell `bash`. `exit` revient au menu.

Le menu suit la taille du terminal et se redessine quand elle change. Il reste lisible sans couleur (`NO_COLOR`, `TERM=dumb`) et en ASCII hors locale UTF-8. Un terminal trop petit pour le menu, ou un agent injoignable, reçoit directement le shell.

### Rebond par le hub

À distance :

```sh
ssh -J lea@relais.example.com:2222 tech@relais-07
```

Mon compte › Accès terrain donne l'empreinte du rebond. « Config SSH » y télécharge un `relais.conf`, avec un bloc par boîtier visible :

1. Ajoutez `Include ~/.ssh/relais.conf` en tête de `~/.ssh/config`.
2. Puis `ssh relais-07`.

Y ajouter une clé SSH, et tirer le jeton qui récupère `relais.conf` avec `curl`, redemandent le second facteur. Chaque clé ajoutée envoie un mail à son titulaire.

**Clé du rebond.** Le hub tire sa clé d'hôte Ed25519 au premier démarrage. Il la garde dans sa base, scellée par la clé maîtresse : elle survit à une mise à jour et à une restauration.

Au premier `ssh -J`, comparez l'empreinte `SHA256:…` qu'affiche ssh avec celle de la carte « Rebond SSH » (Mon compte › Accès terrain). Ou, avant :

```sh
ssh-keyscan -p 2222 -t ed25519 relais.example.com 2>/dev/null | ssh-keygen -lf -
```

`relais.conf` porte la clé elle-même (`StrictHostKeyChecking yes`) : aucune question, et une autre clé est refusée.

Une clé qui change sans réinstallation du hub est une alerte, pas une formalité. Ne l'acceptez pas avant d'avoir vérifié la carte. Après un hub réinstallé sans restauration :

- retéléchargez `relais.conf` ;
- pour un `ssh -J` simple : `ssh-keygen -R '[relais.example.com]:2222'`.

## Fichiers vers les équipements

Un fichier de la Bibliothèque se **prépare** sur un boîtier, pour une durée choisie. Le boîtier le vérifie (SHA-512, MD5), puis le sert en lecture seule, sous son nom :

```
copy http://192.168.1.3:8069/c9200.bin flash:
copy tftp://192.168.1.3/startup.cfg flash:
verify /md5 flash:c9200.bin
```

Préférez HTTP pour une image : TFTP s'arrête à 32 Mio en blocs de 512 octets.

Côté boîtier, le dossier d'échange `/srv/relais/echange` (`~tech/echange`) sert aux techniciens (`scp`, page locale).

## Boîtier révoqué

Révoqué depuis le hub (carte Administration), le boîtier :

- perd son tunnel et son jeton ;
- met de côté son identité et ce qu'il avait reçu, sans rien supprimer ;
- revient à ses réglages d'installation ;
- attend un nouvel appairage ([Installer un boîtier](box-install.md#mettre-à-jour-réappairer-retirer)).
