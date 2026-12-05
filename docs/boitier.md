# Le boîtier sur le terrain

Guide du technicien, à partir de l'agent 0.3.0 ; l'accès à distance (shell dans le navigateur, rebond SSH, outils depuis la fiche du boîtier) demande l'agent 0.4.0, le terminal SSH vers un équipement et le nom lu au repos l'agent 0.7.0. Installation : [`agent-installation.md`](agent-installation.md). Connexions, configurations sauvegardées et opérations préparées côté hub : [`connexions-et-configurations.md`](connexions-et-configurations.md).

Le boîtier se joint de trois façons :

| Par | Comment | Pour qui |
|---|---|---|
| Wi‑Fi de gestion | page web `http://10.42.0.1`, SSH `tech@10.42.0.1` | le client (mode client) et les techniciens |
| Réseau client (eth0) | page web `https://<adresse du boîtier>`, SSH | les techniciens seulement |
| Hub | console, fichiers, shell et outils depuis le navigateur ; rebond SSH (`ssh -J`) | les techniciens du site |

## Wi‑Fi de gestion

Le boîtier tient un point d'accès WPA2 sur `wlan0`. Il est à l'adresse `10.42.0.1` et donne une adresse aux clients par DHCP (`10.42.0.0/24`).

- **Avant rattachement au hub** : le Wi‑Fi tiré par `install.sh` (`Relais-XXXX`), imprimé sur l'étiquette. Un technicien peut le changer depuis la page Réseau.
- **Une fois rattaché** : le Wi‑Fi des réglages du hub, le même pour tout le parc. Il est alors en lecture seule sur le boîtier (page web, menu et API locale le refusent). Un administrateur en tire un nouveau mot de passe en un clic sur le hub (Réglages › Boîtiers).

Depuis le Wi‑Fi, tout le boîtier est joignable, mais rien n'est transféré vers le réseau client : un téléphone branché au Wi‑Fi ne voit que le boîtier.

**Désactiver le Wi‑Fi de gestion.** Sur le hub, un administrateur le coupe pour tout le parc (Réglages › Boîtiers, carte « Wi‑Fi de gestion ») ou pour un seul boîtier (fiche du boîtier, onglet Aperçu, carte « Administration » : réglage global, activé ou désactivé). Les deux demandent la revalidation (second facteur) et sont inscrits au journal. Par défaut, il est activé. Coupé, le boîtier :

- ne monte plus le point d'accès ; la connexion `relais-wifi` passe en `autoconnect no` et descend, sans être supprimée (son nom et son mot de passe restent) ;
- éteint la radio Wi‑Fi (`nmcli radio wifi off`), sauf si une autre connexion Wi‑Fi, posée hors de l'agent, est active : la radio vaut pour toutes les interfaces Wi‑Fi ;
- garde ce réglage hors ligne et au redémarrage (dernier réglage reçu, `reglages.json`).

Réactivé, le point d'accès remonte comme avant (radio rallumée). Le boîtier ne se joint plus alors que par le réseau client et le hub : la page Réseau et le menu SSH (Réseau) l'indiquent, la fiche du hub et le tableau d'application des Réglages aussi. Un boîtier au Wi‑Fi coupé reste « prêt à partir ». Révoqué, il rallume son Wi‑Fi d'installation (voir plus bas).

## Étiquette

`install.sh` écrit `/root/relais-etiquette.pdf` : nom du boîtier, nom et mot de passe du Wi‑Fi, QR code pour s'y connecter, adresse `http://10.42.0.1` et empreinte SHA-256 du certificat de la page web (pour vérifier la connexion HTTPS sur eth0).

Après le rattachement, ou quand le hub change le mot de passe du Wi‑Fi, en refaire une (en SSH, compte `tech`) :

```sh
sudo -u relais relais-agent etiquette --pdf - > etiquette.pdf
```

L'étiquette porte le Wi‑Fi même quand le hub l'a désactivé : elle reste valable s'il est réactivé ou si le boîtier est révoqué.

Options : `--format 62x100` (étiquette de 62 × 100 mm) ou `a4` (défaut, avec repères de coupe) ; `--langue fr`, `en` ou `es`. Le PDF porte le mot de passe du Wi‑Fi : ne pas le laisser traîner.

## Page web locale

Elle tient sur un téléphone. Le thème (clair, sombre, auto) et la langue se choisissent dans Réglages ; sinon, la langue du navigateur.

**Sur le Wi‑Fi de gestion**, en HTTP (le WPA2 chiffre déjà) : `http://10.42.0.1`. Sans connexion, c'est le **mode client** :

- quatre voyants : alimentation, réseau, hub, câble console par port ;
- les profils réseau préparés par le hub, avec « Activer » (retour automatique à 90 s, voir plus bas) et « Confirmer » ;
- l'opération préparée par un technicien, s'il y en a une, avec « Démarrer » (voir « Opération préparée » plus bas) ;
- Réglages, en lecture seule ;
- Hub : état du lien, et, sur un boîtier non rattaché, le formulaire d'appairage (URL du hub et code).

**Sur le réseau client (eth0)**, en HTTPS seulement (`http://` redirige vers `https://`), et seulement si le réglage « page web depuis le réseau client » est sur `technicien`. Le mode client n'y est pas servi : la page demande d'abord la connexion technicien. Le certificat est auto-signé : comparer l'empreinte que montre le navigateur à celle de l'étiquette avant de taper son PIN. Accès depuis une adresse privée uniquement.

## Opération préparée

Une opération préparée permet au client de lancer lui-même, d'un bouton, un script qu'un technicien a tout réglé sur le hub (une mise à jour IOS par exemple). Le technicien choisit le boîtier, la connexion, le script, l'image, l'identifiant et la durée de validité (voir [`connexions-et-configurations.md`](connexions-et-configurations.md)) ; le boîtier reçoit l'opération et prépare l'image.

Sur la page web locale, en mode client, le client voit le titre de l'opération et « Démarrer ». Il ne choisit rien et ne voit aucun paramètre : il démarre l'opération telle qu'elle a été préparée, puis suit les étapes en voyants jusqu'à la ligne finale (« Terminé. » ou « Échec : contactez votre technicien. »). La page se recharge seule pendant l'exécution.

- **Hub requis au lancement.** Le boîtier garde l'opération sans aucun secret : les identifiants partent du hub au moment où le client appuie sur « Démarrer ». Sans hub joignable, rien ne démarre (« Hub injoignable : rien n'a démarré. Réessayez quand le voyant Hub est vert. »). Si le hub ne répond pas dans la minute, l'opération redevient prête et le client peut réessayer.
- **7 jours au plus.** Le technicien choisit 1, 3 ou 7 jours ; le boîtier n'en garde jamais plus de 7. Passé ce délai, l'opération disparaît de la page, et l'image n'est plus servie.
- **Une à la fois.** Tant qu'une opération est démarrée ou en cours, le client ne peut ni en démarrer une autre, ni lancer un script, ni activer un profil réseau. Un technicien connecté garde la main.
- **Préparation.** L'opération ne se démarre qu'une fois l'image téléchargée et vérifiée sur le boîtier (« Préparation en cours. »).
- **Annulation.** Un technicien peut annuler l'opération sur le hub tant qu'elle n'est pas lancée ; elle disparaît alors du boîtier, à sa prochaine connexion s'il était hors ligne.
- Le boîtier refuse toute exécution « client » venue du hub qui n'est pas exactement l'opération démarrée (protocole, § 17).

Une opération finie reste affichée 24 h. Le démarrage est noté au journal du boîtier, au nom du technicien connecté, sinon du client.

## Mode technicien

Chaque technicien a un identifiant court et un PIN personnel, définis sur le hub dans Mon compte › Accès terrain. Un nouveau PIN fait 8 à 12 chiffres ; un PIN plus court, choisi avant cette règle, reste accepté, mais le compte est invité à le changer et l'admin le voit (« PIN court ») dans la liste des utilisateurs. Le boîtier reçoit la liste des techniciens qui ont accès à son site et vérifie le PIN sur place, même sans hub.

**Sur la page web** : Connexion, choisir son nom, taper son PIN. Un identifiant inconnu et un mauvais PIN reçoivent le même refus ; après cinq échecs, l'identifiant est bloqué depuis ce poste quelques minutes (compte à rebours affiché, délai doublé à chaque nouvel échec), et un poste qui essaie de nombreux identifiants l'est aussi. Depuis un autre poste, le même technicien n'est jamais bloqué, seulement ralenti : après cinq échecs sur son identifiant, toutes adresses confondues, il attend au plus une minute entre deux essais ; un attaquant qui change d'adresse ne fait donc pas plus de 65 essais par heure sur un identifiant. Si les échecs se multiplient sur le boîtier (20 dans l'heure), tout essai attend 30 secondes après le dernier échec : le boîtier ralentit, il n'est jamais verrouillé pour tous. Une connexion réussie n'efface que les échecs de ce technicien depuis ce poste. La session dure 30 minutes après la dernière action et ne vaut que sur l'interface où elle a été ouverte.

Pages du mode technicien :

| Page | Contenu |
|---|---|
| Réseau | profil actif et son état, liste des profils, éditeur, activer et confirmer ; adresses ; voisins CDP/LLDP vus sur eth0 (switch, port, adresse de gestion, modèle) ; Wi‑Fi de gestion |
| Console | terminal sur un port série, partagé (voir plus bas) |
| Fichiers | dossier d'échange (envoi et téléchargement), dépôts TFTP et captures (téléchargement) |
| Outils | capture, scan, ping, traceroute, DNS, avec la sortie en direct |
| Hub | état du lien : tunnel, URL de secours, cause d'une panne |
| Réglages | réglages du hub en lecture seule, thème, langue |

Chaque entrée, sortie et refus du mode technicien est remonté au hub (gardé en file tant que le hub n'est pas joignable), au nom du technicien. Le PIN n'est jamais transmis.

**En SSH**, depuis le shell : `sudo -u relais relais-agent technicien` (identifiant, puis PIN sans écho) inscrit l'entrée du technicien au journal du hub, à son nom. `--liste` affiche les techniciens reçus.

## Menu SSH

```sh
ssh tech@10.42.0.1
```

Tous les techniciens se connectent avec le compte `tech`, par la clé SSH publique déposée sur le hub (Mon compte › Accès terrain). Le hub distribue aux boîtiers les clés des utilisateurs actifs qui voient le site ; une clé retirée, ou un utilisateur désactivé ou retiré du site, perd l'accès en moins d'une minute quand le boîtier est en ligne. Hors ligne, les dernières clés reçues restent valables. Le mot de passe de `tech` (affiché par `install.sh`) ne sert que si le SSH par mot de passe est autorisé (réglage du hub, ou option d'installation avant rattachement). `tech` est administrateur par `sudo`, sans mot de passe.

**L'identité SSH est anonyme.** Le boîtier ne peut pas savoir, de façon fiable, quelle clé a ouvert la session : la connexion est remontée au hub comme « tech (SSH) », avec l'adresse d'origine. Seul le mode technicien (identifiant et PIN) nomme la personne.

La connexion arrive dans le menu : Réseau, Console, Fichiers, Capture, Scan, Hub, Shell. Flèches puis Entrée, ou le numéro.

| Entrée | Contenu |
|---|---|
| Réseau | profil actif, adresses, passerelle, voisin ; activer ou confirmer un profil ; nouveau profil (choix par listes, adresses vérifiées) |
| Console | choix du port, puis le terminal |
| Fichiers | contenu des dossiers d'échange, dépôts et captures |
| Capture, Scan | les outils de la page web ; le résultat reste affiché (voir plus bas) |
| Hub | état du lien ; appairage d'un boîtier non rattaché |
| Shell | `bash` de `tech` |

Après une capture ou un scan, le résultat reste à l'écran, suivi du chemin du fichier gardé (`/var/lib/relais/captures/…` ou `/var/lib/relais/scans/…`, XML de nmap). On revient au menu en tapant `exit`, `q` ou `quitter` puis Entrée ; toute autre saisie, une touche isolée ou la molette de la souris ne font que rappeler la consigne. Un résultat plus haut que l'écran se parcourt en tapant `p` puis Entrée : flèches haut et bas ligne à ligne, Espace page suivante, `b` page précédente, `q` ramène à la consigne.

Les autres écrans de plusieurs lignes (Fichiers, état du Hub) suivent la même règle : `exit` pour revenir, `p` pour parcourir. Un message d'une ligne (confirmation, erreur) se ferme par Entrée seulement.

Le menu n'enferme jamais :

- `q` quitte le menu et ferme la session ;
- Shell ouvre `bash` ; `exit` ramène au menu ;
- une commande passée à `ssh` est exécutée telle quelle, sans menu : `ssh tech@10.42.0.1 uptime`, `scp`, `sftp`, `rsync` ;
- sans terminal, avec un terminal de moins de 40 × 12, ou si le service du boîtier ne répond pas, on arrive directement dans le shell ;
- Ctrl-C ne tue pas le menu.

Le compte `tech` n'a aucun transfert SSH : ni `-L`, `-R` ou `-D` (pas de SOCKS vers le réseau du client), ni tunnel (`-w`), ni X11, ni agent, ni socket Unix. Le rebond par le hub (`ssh -J`) n'en dépend pas. Pour joindre un équipement, passer par le menu, le shell (`ssh`, `telnet` depuis le boîtier) ou le terminal SSH du hub.

La langue suit `LANG` du poste du technicien (français, anglais, espagnol), l'anglais sinon.

## Profils réseau

Un profil décrit le réseau du boîtier sur un site : pour chaque interface, DHCP, adresses fixes (plusieurs possibles) ou aucune adresse ; VLAN ; routes ; passerelle ; DNS ; MTU ; vitesse et duplex. Le boîtier en fait des connexions NetworkManager nommées `relais-…` et ne touche à aucune autre.

Les profils se préparent sur le hub (modèles du site, profils propres au boîtier) ou sur le boîtier (page Réseau, menu). Un profil modifié sur le boîtier remonte au hub et devient un profil de ce boîtier ; les modèles du site ne sont jamais modifiés par un boîtier.

**Retour automatique à 90 s.** Activer un profil note le précédent, puis essaie le nouveau. Si, dans les 90 s, il n'y a ni lien ni passerelle joignable (le lien seul pour un profil sans passerelle), le boîtier revient au profil précédent et le signale au hub. Selon d'où vient l'activation :

- depuis le hub : le profil est confirmé quand le boîtier rejoint le hub par ce nouveau profil ;
- depuis le boîtier (page web, menu) : « Confirmer » avant la fin des 90 s, sinon retour.

Un essai interrompu par une coupure de courant compte comme un échec : au redémarrage, le boîtier revient au profil précédent.

**Profil prévu.** Le hub peut choisir le profil à activer à l'arrivée sur le site. Au premier démarrage sans lien au hub, le boîtier l'essaie (avec le même retour), puis, s'il échoue, se met en DHCP sur eth0.

## Console partagée

Une console série s'ouvre depuis le hub, la page web locale ou le menu. Tous voient le même terminal ; une seule personne a le clavier. La première arrivée le prend ; les autres sont en lecture seule et peuvent le prendre (page web : « Prendre la main » ; menu : `~m`). Le Break est réservé à qui a le clavier.

Dans le menu, en début de ligne : `~.` quitte la console, `~b` envoie un Break, `~m` prend la main, `~~` envoie un `~`.

La vitesse de chaque console est détectée seule (9600, puis 115200, 19200, 38400, 57600 bauds) quand personne n'y est connecté, et gardée pour ce port.

Une session ouverte sur le boîtier est enregistrée sur place, puis remontée au hub dès que le lien est là. Elle apparaît dans Activité › Sessions et dans l'historique du boîtier, avec l'origine « boîtier » et l'identifiant du technicien (`tech` pour une session du menu SSH).

## Accès à distance

Depuis le hub, un technicien qui a le droit sur le site du boîtier peut l'atteindre sans être sur place, tant que le boîtier est en ligne. Tout passe par le lien agent du boîtier : le tunnel WireGuard, ou, quand l'UDP est bloqué chez le client, le lien de secours (WebSocket en HTTPS, à l'URL de secours des réglages). Rien à ouvrir côté client, et le débit en secours est celui d'un WebSocket.

### Rebond SSH

Le hub écoute en TCP sur le port 2222 (`RELAIS_SSH_LISTEN`, voir [`INSTALL.md`](../INSTALL.md)) ; on le joint par le nom de l'URL publique du hub, ou par celui de `RELAIS_SSH_HOST` quand l'URL publique passe par un proxy HTTP ou un CDN, qui ne transporte pas SSH. Il ne donne ni shell ni commande : il relaie seulement une connexion vers le SSH du boîtier (port 22), qu'il désigne par son nom (sans tenir compte de la casse) ou par son adresse de tunnel. Le chiffrement reste de bout en bout entre le poste et le boîtier.

La carte « Rebond SSH » de Mon compte › Accès terrain (`/account/field`) donne l'empreinte de la clé du hub, la ligne `known_hosts` à copier et un exemple de `~/.ssh/config`, avec le nom et le port à utiliser (ceux de `RELAIS_SSH_HOST` s'il est défini). Sans configuration :

```sh
ssh -J lea@relais.example.com:2222 tech@nom-du-boitier
scp -J lea@relais.example.com:2222 config.txt tech@nom-du-boitier:echange/
```

- Le nom d'utilisateur du rebond est l'identifiant court du compte, ou l'adresse e-mail ; la clé est l'une des clés actives du compte. Le second facteur n'est pas redemandé : la clé est le facteur.
- Il faut un compte actif, un droit sur le site où se trouve le boîtier, et un boîtier en ligne.
- Le hub journalise l'ouverture, la fermeture et le volume échangé, jamais le contenu.
- Au-delà du rebond, c'est le boîtier qui décide : compte `tech`, clés distribuées par le hub, menu SSH, `sudo` pour l'administration (voir plus haut).
- Un technicien qui perd l'accès (boîtier déplacé vers un autre site, droit retiré, compte désactivé, clé retirée) voit ses rebonds ouverts fermés aussitôt.

**Fichier de config SSH.** Le lien « Config SSH » de Mon compte › Accès terrain télécharge `relais.conf` : un bloc `relais-hub` (adresse publiée, port, identifiant) et un bloc par boîtier visible (`Host <nom>`, compte `tech`, `ProxyJump relais-hub`). Il suffit ensuite de `ssh <nom-du-boitier>`. Le fichier sert aussi de `known_hosts` pour le hub (sa dernière ligne porte la clé du hub) : aucune question à la première connexion, et une clé du hub qui changerait est refusée. Il doit donc être enregistré sous `~/.ssh/relais.conf`, et inclus en tête de `~/.ssh/config` :

```
Include ~/.ssh/relais.conf
```

Un boîtier dont le nom contient un caractère que `ssh_config` n'accepte pas (espace, `*`, `?`, `!`…) y figure sous un nom nettoyé, joint par son adresse de tunnel. Pour le tenir à jour sans navigateur, créer un jeton dans Mon compte › Accès terrain (affiché une seule fois, révocable, il ne sert qu'à lire ce fichier) :

```sh
curl -fsH "Authorization: Bearer <jeton>" https://relais.example.com/ssh-config -o ~/.ssh/relais.conf
```

Le fichier suit les droits du moment : un boîtier ajouté apparaît au téléchargement suivant, un site retiré en fait disparaître les boîtiers, un compte désactivé perd son jeton. Les lectures par jeton sont limitées (10 par minute et par adresse) et journalisées avec le numéro du jeton.

### Shell dans le navigateur

Fiche du boîtier, onglet Terminal, choix « Shell » : un terminal sur le boîtier, sans SSH ni clé. Il demande un second facteur récent ; la session est enregistrée et relue dans Activité › Sessions, comme une console. Trois shells à la fois au plus par boîtier.

Il tourne sous un compte à part, `relais-shell`, ni sous `tech` ni sous le compte de l'agent (`relais`) : l'agent se connecte au socket `/run/relais-shell/shell.sock` (réservé au groupe `relais`), et systemd lance pour chaque shell une instance de `relais-shell@.service`.

- **aucun accès à l'état de l'agent** : `relais-shell` n'est ni du groupe `relais` ni de `relais-tech` ; `/var/lib/relais` (jeton du boîtier, réglages, empreintes des PIN) et `/run/relais` lui sont inaccessibles, de même que le dossier d'échange `/srv/relais/echange` et les captures du boîtier (`/var/lib/relais/captures`) : les récupérer par Fichiers ou par le hub ;
- **pas de `sudo`** (`NoNewPrivileges`) : pour administrer le boîtier en root, passer par le rebond SSH en `tech` ;
- **bac à sable systemd** : le système est en lecture seule, `/home` inaccessible ; l'écriture n'est possible que dans `/var/lib/relais-shell` (dossier de départ) et un `/tmp` privé à chaque shell ;
- **capacités réseau** `CAP_NET_RAW` et `CAP_NET_BIND_SERVICE`, héritées par les commandes lancées : `ping`, `traceroute`, `nmap`, `tshark`/`dumpcap`, `ssh` et `telnet` vers les équipements du client ; jamais `CAP_NET_ADMIN` : ni pare-feu (garde du Wi-Fi comprise), ni interfaces, ni routes du boîtier (`nft`, `ip link set` échouent).

Le shell ne reçoit rien de l'environnement du service (jetons, variables `RELAIS_*`).

### Terminal SSH vers un équipement

Fiche du boîtier, onglet Terminal, sur une adresse SSH déclarée du boîtier (agent 0.7.0 ; un agent plus ancien affiche « Agent à mettre à jour » et rien n'est tenté). Le client SSH tourne dans le hub ; ses octets passent par le boîtier, qui joint l'adresse. Réservé aux techniciens du site (et aux admins ; un boîtier sans site : admins seulement), avec un second facteur récent, comme le shell. Une adresse non déclarée ou le boîtier d'un autre site : rien ne s'ouvre.

- **Identifiant** : un identifiant du site, choisi par son nom ; ses secrets restent dans le hub, jamais envoyés au navigateur. Ou « Saisie à la main » : le hub demande l'utilisateur, puis, une fois la clé d'hôte vérifiée, le mot de passe sans écho ; rien de saisi n'est gardé.
- **Clé d'hôte** : retenue à la première connexion. Si l'équipement en présente une autre, la connexion est refusée avant toute authentification et l'onglet affiche les deux empreintes ; seul un admin, avec un second facteur récent, accepte la nouvelle (« Accepter la nouvelle clé »).
- **Algorithmes anciens** : les vieux IOS n'offrent que `diffie-hellman-group14-sha1`, `ssh-rsa` et `aes128-cbc`. Le terminal SSH les accepte en dernier recours, après tous les algorithmes sûrs ; rien de plus ancien. Le bastion et les autres liaisons du produit ne les acceptent pas.
- **Session** : à elle seule, jamais partagée ; enregistrée (sortie de l'équipement seulement : un mot de passe tapé à une invite qui ne l'affiche pas n'y figure pas), relue dans les sessions et l'historique du boîtier. Le journal garde qui, quel boîtier, quelle adresse, quel identifiant par son nom, l'ouverture et la fermeture, la clé retenue ou changée, et l'usage d'algorithmes anciens.

### Outils depuis la fiche

L'onglet Outils de la fiche du boîtier lance les mêmes outils que la page Outils locale (voir ci-dessous), avec leurs limites. La sortie se suit en direct dans le navigateur.

- Une **capture** terminée est téléversée par le boîtier au hub, qui la garde chiffrée ; elle se télécharge depuis la fiche (téléchargement journalisé).
- Un **scan** est gardé chiffré sur le hub. Le dernier scan d'un boîtier alimente les cibles proposées par le hub.
- Sans lien au hub, rien n'est perdu : la capture reste sur le boîtier, et son dépôt est retenté un temps.

## Outils

Depuis la page Outils (et Capture, Scan dans le menu ; depuis le hub, l'onglet Outils de la fiche du boîtier, avec les mêmes limites) :

| Outil | Limites |
|---|---|
| Capture (`dumpcap`) | une à la fois ; interface au choix (hors tunnel), filtre au format tcpdump vérifié avant le lancement, 15 min (900 s) et 200 Mio au plus ; refusée si la place libre tombe sous 10 % |
| Scan (`nmap`) | un à la fois ; trois profils : découverte d'hôtes, ports courants, SSH et Telnet ; cible d'un /22 au plus, dans un réseau du boîtier |
| Ping | 20 paquets au plus |
| Traceroute | 20 sauts au plus |
| DNS | serveur au choix parmi ceux du profil et ceux de secours du hub |

Les cibles proposées viennent de la passerelle, des voisins CDP/LLDP et du dernier scan. Les captures se téléchargent depuis Fichiers (`/var/lib/relais/captures`). Une capture déposée sur le hub (200 Mio au plus) reste sur le boîtier, renommée `.pcapng.envoye` : elle n'est jamais supprimée. Chaque action est notée au journal du boîtier (`journalctl -u relais-agent`).

## Scripts

Un script est une archive signée par l'admin (voir [`signature.md`](signature.md)) qui pilote une console, un équipement en SSH ou en telnet, ou le réseau client, et rend des étapes et un résultat. Format et contrat : [`scripts.md`](scripts.md).

> **État.** Livré en 0.5.0 : le moteur du boîtier, son isolement, la bibliothèque d'aide, la publication et le lancement depuis le hub, les écrans « Scripts » de la page web et du menu, et l'acceptation d'une clé de publication depuis ces écrans.

**Un compte dédié.** Un script ne tourne jamais sous `relais` (l'agent) ni sous `tech` : l'agent le lance sous le compte système `relais-script`, sans mot de passe ni shell, dans une unité systemd par exécution (`relais-script@<id>.service`, ou `relais-script-reseau@<id>.service` pour un script qui a besoin du réseau brut).

**Ce qu'un script peut faire :**

- écrire dans le dossier de son exécution (`/var/lib/relais-script/executions/<id>`) et dans un `/tmp` qui lui est propre ;
- joindre le réseau client (connexions TCP et UDP ordinaires) ; un script `besoin: reseau` dispose en plus des sockets brutes (`nmap -sS`, `-O`, ARP), rien d'autre ;
- parler à la console, en SSH ou en telnet à un équipement, et déposer des fichiers, **par l'agent** (bibliothèque d'aide, avec un jeton valable pour cette seule exécution) ;
- tourner jusqu'à la `duree_max` de son manifeste (4 h au plus), puis être arrêté.

**Ce qu'un script ne peut pas faire :**

- lire l'état de l'agent (`/var/lib/relais` : jeton du boîtier, techniciens, clés SSH, clés de confiance), sa socket locale, l'échange des techniciens ou `/etc/relais` ;
- ouvrir un port série (`/dev/ttyUSB*`) : la console passe par l'agent ;
- voir les processus des autres comptes ni ceux d'une autre exécution (chaque exécution a son espace de processus) ;
- écrire ailleurs que dans le dossier de son exécution, élever ses droits (aucune capacité, `NoNewPrivileges`) ni changer routes, interfaces ou pare-feu ;
- emprunter le tunnel vers le hub, tant que le noyau le permet (`RestrictNetworkInterfaces`, voir [`scripts.md`](scripts.md) pour le repli).

Les exécutions partagent l'uid `relais-script` : l'isolement entre elles tient aux dossiers en `0700`, aux espaces de processus séparés et au fait que les scripts publiés sont signés par l'admin.

Les mots de passe et identifiants d'un lancement ne sont donnés qu'au script, en mémoire ; ils sont masqués dans la sortie avant qu'elle quitte l'agent et n'apparaissent ni dans le journal ni dans l'historique.

**Script local.** Un technicien peut déposer sur le boîtier un script qui n'est pas publié, en SSH :

```sh
relais-agent script deposer mon-script.zip
```

Il reste sur ce boîtier, n'est jamais proposé en mode client et porte le badge « local, non signé ». Une exécution locale range ses résultats dans le dossier du site ou celui des résultats de la bibliothèque, ou nulle part.

**Clé de publication.** Le boîtier garde la première clé reçue ; une clé nouvelle n'est acceptée que signée par une clé déjà de confiance, ou par un technicien sur le boîtier, après comparaison de l'empreinte `SHA256:…` avec celle du hub. Voir [`signature.md`](signature.md).

**Dépendance.** La bibliothèque d'aide existe en shell et en Python : le paquet `relais-agent` dépend de `python3-minimal`, installé avec lui.

**Mise à jour de l'agent depuis le hub.** Depuis la 0.5.0, le hub propose une version signée ; le boîtier la vérifie, l'installe et revient seul à la version précédente si la nouvelle ne se signale pas saine en 120 s. La mise à jour manuelle reste possible comme dans [`agent-installation.md`](agent-installation.md).

**Clés de la mise à jour, gardées par root.** Le paquet de l'agent est installé en root, par `relais-agent maj appliquer`. Cette aide ne vérifie la signature qu'avec **sa propre copie** des clés de confiance, `/var/lib/relais-maj/confiance.json` (dossier `0755 root:root`, fichier `0644`), jamais avec `confiance.json` de l'agent, qui appartient au compte `relais`. Un compte `relais` compromis ne peut donc pas y glisser sa clé pour faire installer un paquet en root. Root reprend une clé de l'agent dans trois cas seulement :

- à son premier passage, si sa copie est vide : les clés de l'agent à ce moment, telles quelles (`relais-maj-confiance.path` fait ce passage dès que la première clé arrive) ;
- une rotation signée par une clé qu'il a déjà ;
- une clé acceptée par un technicien **en root**, depuis le compte `tech` :

```sh
sudo relais-agent maj accepter SHA256:…
```

Accepter une clé sur la page web ou dans le menu suffit pour les scripts, pas pour les mises à jour de l'agent : ces écrans tournent sous `relais`. Voir [`signature.md`](signature.md), « Mise à jour de l'agent ».

## Fichiers

| Dossier | Contenu |
|---|---|
| Échange | `/srv/relais/echange`, aussi `~tech/echange` : fichiers déposés par les techniciens (page web, `scp`), 2 Gio au plus chacun |
| Dépôts | fichiers écrits par les équipements en TFTP (`copy running-config tftp://…`) |
| Captures | captures du boîtier |

```sh
scp config.txt tech@10.42.0.1:echange/
scp tech@10.42.0.1:echange/config.txt .
```

Un nom de fichier est réduit à `[A-Za-z0-9._-]`, et un fichier existant n'est jamais écrasé.

**Dépôts remontés au hub.** Un fichier écrit en TFTP par un équipement (`copy running-config tftp://192.0.2.3/sw-etage2-confg`) est envoyé au hub dès la fin du transfert, ou à la reprise si le hub est injoignable. Le hub le range en configuration sauvegardée, dans Site › Fichiers › Configurations du site du boîtier, nommée d'après le `hostname` du fichier et la date (voir [`connexions-et-configurations.md`](connexions-et-configurations.md)). Sur le boîtier, le fichier reste dans Dépôts, renommé :

- `sw-etage2-confg.envoye` : reçu par le hub ;
- `sw-etage2-confg.refuse` : refusé par le hub (trop gros, empreinte fausse) ; il n'est pas renvoyé.

Rien n'est supprimé ; un nom déjà pris devient `sw-etage2-confg.1.envoye`. Un transfert interrompu (`.incomplet`) n'est pas envoyé.

**Fenêtre des dépôts.** Le boîtier n'accepte une écriture TFTP que pendant une exécution en cours : script lancé du hub, sauvegarde de configuration, opération préparée lancée de la page locale. La fenêtre s'ouvre au lancement et se ferme à la fin de l'exécution. Elle n'admet que l'équipement visé quand son adresse est connue : celle de la connexion SSH ou telnet, ou celle que le script passe à `relais_ip_vers` (une sauvegarde par la console lit l'adresse de l'équipement et la donne ainsi). Sans adresse connue, la fenêtre dure 5 minutes au plus et n'admet qu'un dépôt. Hors fenêtre, l'écriture est refusée (erreur TFTP 2, accès interdit), rien n'est écrit, et le journal de l'agent en garde une ligne par minute au plus. Un `copy running-config tftp://…` tapé à la main sur un équipement, sans exécution en cours, est donc refusé.

**Limites des dépôts.** Dans une fenêtre, le boîtier refuse encore une écriture (erreur TFTP, rien n'est écrit) au-delà de 32 dépôts pas encore remontés au hub, de 256 Mio dans Dépôts (fichiers envoyés compris), de 6 écritures par minute depuis une même adresse ou de 4 écritures simultanées. Le dépôt est rangé sur le hub avec l'exécution qui l'attendait. Un dépôt d'un agent 0.7, qui accepte toute écriture, porte sur le hub la puce « Déposé par le réseau » : aucune action ne l'a demandé.

Les lectures TFTP suivent déjà la même règle : un fichier n'est servi que s'il a été préparé depuis le hub, sous son nom, jusqu'à la fin de la durée choisie.

Les fichiers de la bibliothèque du hub se préparent sur un boîtier pour une durée choisie. Le boîtier les vérifie (SHA-512 et MD5) puis les sert aux équipements, sur le réseau client :

| Port | Protocole | Usage |
|---|---|---|
| 69/udp | TFTP | lecture des fichiers préparés ; écriture dans les dépôts pendant une exécution qui l'attend (64 Mio au plus par fichier, limites ci-dessus) |
| 8069/tcp | HTTP | lecture seule, sans listing |

Depuis la console de l'équipement (IOS, IOS-XE), avec l'adresse du boîtier sur le réseau de l'équipement :

```
copy http://192.0.2.3:8069/c9200.bin flash:
copy tftp://192.0.2.3/startup.cfg flash:
verify /md5 flash:c9200.bin
```

Comparer le MD5 à celui de la page du fichier sur le hub. Pour une image système, préférer HTTP : TFTP s'arrête à 65 535 blocs (32 Mio en blocs de 512 octets). Hors de la durée choisie, ou pour un nom inconnu, les deux répondent « introuvable ».

## Boîtier révoqué

Quand un administrateur révoque le boîtier sur le hub, le boîtier :

- perd son tunnel et sa connexion au hub ;
- renomme, sans rien supprimer, son identité (`agent.json`), la liste des techniciens, les clés SSH et les réglages reçus du hub en `<nom>.revoque-<date>` ;
- revient aux réglages d'installation, dont le Wi‑Fi de gestion d'origine (celui de l'étiquette imprimée à l'installation), rallumé même si le hub l'avait désactivé : c'est le seul accès local pour le rattacher ;
- repasse en « non rattaché » et attend un nouvel appairage.

Sans liste de techniciens ni clés, le mode technicien et le SSH par clé ne fonctionnent plus ; le SSH par mot de passe reste possible si l'installation l'autorise. Le reste du boîtier (Wi‑Fi, mode client, profils, fichiers) continue en local.

Pour le rattacher de nouveau, créer un code dans le hub, puis au choix : page web (Hub, sur le Wi‑Fi de gestion), menu SSH (Hub → Rattacher à un hub), ou en root :

```sh
sudo sh install.sh --reappairer --hub https://relais.example.com --code XXXX-XXXX
```
