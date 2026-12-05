# Scripts : contrat entre Relais et un script

Ce document est la référence du format des scripts exécutés par un boîtier Relais (jalon 5) : ce que contient un script, ce qu'il reçoit, ce qu'il peut appeler, ce qu'il doit rendre. Le catalogue `relais-library` y ajoute ses propres conventions (langue, tests, vérificateur) dans son `docs/scripts.md`. Les messages entre le hub et le boîtier sont dans `docs/protocole-agent.md`, § 14 à 17.

## Archive

Une archive `.zip` dont la racine (ou l'unique dossier de premier niveau) contient :

```
relais.yaml     manifeste
run.sh          exécutable (nom donné par « executable », run.sh par défaut)
…               autres fichiers du script
```

Chemins relatifs seulement, sans `..` ni barre oblique inverse. L'archive est signée telle quelle (empreinte SHA-256 du `.zip`, charge `relais-script-v1`) ; un octet changé la fait refuser par le boîtier.

## Manifeste (`relais.yaml`)

Clés : `nom`, `description`, `version`, `public` (`client` ou `technicien`), `besoin` (liste parmi `equipement`, `console`, `reseau`, `aucun`), `parametres`, `etapes`, `duree_max` (durée Go, par exemple `15m` ; 4 h au plus), `executable` (défaut `run.sh`), et, facultatifs, `depose`, `compatibilite`, `notes`, `roles` et `familles` (jalon 6, « Rôles » plus bas).

`depose: true` annonce que le script dépose des fichiers (`relais_deposer`) : le formulaire de lancement ajoute alors le champ « Ranger le résultat dans » (voir plus bas). Sans elle (défaut `false`), le champ n'est pas proposé et la destination reste vide.

Paramètres : `id`, `type`, `libelle`, `aide`, `source`, `filtre`, `dossier`, `visible_si`, `motif`, `requis`, `multiple`, `defaut`, `min`, `max`, `options`. Types : `texte`, `nombre`, `choix`, `case`, `ip`, `reseau`, `vlan`, `interface`, `mot_de_passe`, `identifiant`, `fichier`, `port_console`. Sources : `interfaces`, `vlans` (jalon 6), `script`.

`id` : minuscules, chiffres et `_`, une lettre d'abord, 32 caractères au plus (`^[a-z][a-z0-9_]{0,31}$`) ; il devient la variable `RELAIS_PARAM_<ID>`. Les noms commençant par `_` sont réservés aux champs que Relais ajoute au formulaire : la connexion (`_connexion`) et la destination des fichiers produits (`_destination`, « Ranger le résultat dans »).

`etapes` liste les libellés des étapes, dans l'ordre ; l'étape N (à partir de 1) est annoncée par `@etape N`.

## Où et sous quel compte

Le script tourne sur le boîtier sous le compte `relais-script`, dans l'unité `relais-script@<id>.service` démarrée par l'agent (`relais-script-reseau@<id>.service` pour un script `besoin: [reseau]`, ci-dessous) :

- aucune capacité, `NoNewPrivileges`, système en lecture seule (`ProtectSystem=strict`), `/tmp` privé, aucun périphérique (`PrivateDevices`) : ni port série, ni `/dev/ttyUSB*` ;
- ni l'état de l'agent (`/var/lib/relais` : jeton du boîtier, techniciens, clés), ni sa socket locale (`/run/relais`), ni l'échange des techniciens (`/srv/relais`), ni `/etc/relais` ;
- pas d'accès au tunnel (`relais0`, `RestrictNetworkInterfaces=~relais0`) ; le réseau du client reste joignable, sans capacité (pas de socket brute : un `nmap` fait un scan par connexion) ;
- un script `besoin: [reseau]` tourne dans `relais-script-reseau@<id>.service`, identique avec la seule capacité `CAP_NET_RAW` (sockets brutes, capture sans mode promiscuité) et `NMAP_PRIVILEGED=1` : `nmap -sS`, `-O`, ping ARP ; jamais `CAP_NET_ADMIN` (ni routes, ni interfaces, ni pare-feu du boîtier) ;
- un espace de PID par exécution (`PrivatePIDs=yes`) et les processus des autres comptes cachés (`ProtectProc=invisible`) : toutes les exécutions partagent l'uid `relais-script`, et sans cet espace l'une lirait `/proc/<pid>/environ` d'une autre, donc ses secrets ; `relais-agent executer` y est le PID 1, et le noyau tue ce qui reste quand il se termine ;
- seul endroit inscriptible : le dossier de l'exécution, `/var/lib/relais-script/executions/<id>`, créé par systemd en 0700 `relais-script` (ni l'agent ni le groupe n'y entrent), dossier courant au lancement ; le script y est extrait dans `script/` ; rien n'y est supprimé à la fin ;
- arrêt à `duree_max` (et au plus tard à 4 h) ou sur annulation : SIGTERM à tout le groupe de processus, SIGKILL 10 s après.

La console, SSH, telnet et le dépôt de fichiers passent par l'agent, par la bibliothèque d'aide ci-dessous, avec le jeton de l'exécution.

`RestrictNetworkInterfaces=` repose sur un programme BPF attaché au cgroup de l'unité. Sur un noyau (ou un systemd) sans BPF de cgroup, systemd ignore la directive et l'unité démarre quand même : le tunnel n'est alors plus fermé au script. L'agent le vérifie à son démarrage (cgroup v2, `/sys/fs/cgroup/cgroup.controllers`, et noyau 5.7 au moins) : sinon il le journalise et le signale au hub à chaque connexion (message `erreur`, référence `scripts.reseau`), sans rien bloquer. Le hub montre alors sur la fiche du boîtier, tant qu'il est en ligne, le badge « Isolement réseau des scripts non garanti » (la raison au survol) ; il journalise et publie l'événement `scripts.isolement_reseau` (administrateurs) à la première annonce et à chaque raison nouvelle. Ce contrôle ne voit pas un noyau compilé sans `CONFIG_CGROUP_BPF` : la recette le vérifie sur le boîtier. Si une version de systemd refusait l'unité à cause de cette directive, le repli est un drop-in `/etc/systemd/system/relais-script@.service.d/tunnel.conf` (et de même pour `relais-script-reseau@.service.d/`) contenant `[Service]` puis `RestrictNetworkInterfaces=` : une affectation vide remet la liste à zéro. La directive ne vise que les interfaces présentes au démarrage de l'unité : un tunnel monté pendant l'exécution n'est pas couvert.

## Ce que le script reçoit

Variables d'environnement :

| Variable | Contenu |
|---|---|
| `RELAIS_PARAM_<ID>` | valeur de chaque paramètre (`ID` en majuscules) ; `case` : `true` ou `false` ; `multiple` : valeurs séparées par une espace |
| `RELAIS_PARAM_<ID>_MD5`, `RELAIS_PARAM_<ID>_TAILLE` | pour un `fichier` : empreinte et taille ; le boîtier le sert en TFTP (port 69) et HTTP (port 8069) |
| `RELAIS_<ID>_USER`, `_PASS`, `_ENABLE`, `_CLE_SSH`, `_SNMP` | pour un `identifiant` : champs non vides de l'identifiant choisi ; à ne jamais afficher |
| `RELAIS_CONNEXION` | `console:<port>` (`console:console1`), `ssh:<adresse>`, `telnet:<adresse>`, ou vide |
| `RELAIS_CONSOLE` | le port seul (`console1`) si la connexion est une console, vide sinon |
| `RELAIS_DESTINATION` | destination des fichiers déposés (`site`, `bibliotheque`, `dossier:<id>`, ou vide) |
| `RELAIS_EXECUTION` | identifiant de l'exécution |
| `RELAIS_SOCKET` | socket de l'agent (`/run/relais-script/agent.sock`) |
| `RELAIS_JETON` | jeton de l'exécution, valable pour cette exécution seulement |
| `RELAIS_AIDE` | bibliothèque d'aide en shell à sourcer : `/usr/lib/relais/aide/relais.sh` |
| `RELAIS_AIDE_PY` | bibliothèque d'aide en Python : `/usr/lib/relais/aide/relais.py` (`/usr/lib/relais/aide` est aussi dans `PATH` et `PYTHONPATH`) |
| `PATH` | `/usr/lib/relais/aide:/usr/bin:/bin` |
| `PYTHONPATH` | `/usr/lib/relais/aide` (`import relais`) |
| `LANG` | `C.UTF-8` |

Rien d'autre : l'environnement est reconstruit par l'agent, sans rien du service. Les secrets ne passent que par l'environnement ; le jeton de l'exécution est masqué dans la sortie comme un secret.

Les valeurs d'un `mot_de_passe` et d'un `identifiant` passent du hub au boîtier par le lien de l'agent, restent en mémoire et ne sont données qu'au script ; elles sont effacées à la fin et n'apparaissent ni dans le journal, ni dans l'historique, ni dans les paramètres gardés.

**Où part un identifiant du coffre.** Les identifiants appartiennent à un site (Site › Identifiants ; plus d'identifiant global depuis la 0.7.0). Hors admin, un identifiant du coffre ne s'utilise que vers une **connexion déclarée** du boîtier :

- un de ses ports console ;
- une adresse SSH déclarée à la main sur le boîtier (fiche du boîtier, Aperçu, « Ajouter une adresse SSH »), jusqu'à son retrait.

Rien d'autre ne déclare : un hôte du scan, un voisin CDP/LLDP, une adresse écrite par un script, même en console, le nom d'hôte lu sur l'invite. L'équipement écrit lui-même ce qu'un script lit : s'il suffisait qu'il annonce une adresse pour la déclarer, un équipement compromis branché sur une console attirerait le coffre vers une adresse de l'attaquant. Vers une adresse non déclarée, ou une adresse saisie librement, le technicien saisit l'identifiant **à la main** (utilisateur, mot de passe, enable) ; un choix du coffre y est refusé, par le formulaire puis par le hub au lancement. De même pour un script qui prend un identifiant sans champ « Connexion » (besoin `aucun` ou `reseau`) : il choisit seul où l'envoyer, l'identifiant se saisit donc à la main. L'admin garde la saisie libre avec le coffre. Sans cette règle, un technicien pointerait un script vers un hôte à lui, qui présente `Username:` / `Password:`, et repartirait avec un identifiant qu'il n'a pas le droit de lire. Voir [`connexions-et-configurations.md`](connexions-et-configurations.md).

Un script `besoin: [reseau]` ou `[aucun]` tourne sur le boîtier lui-même et peut aussi être lancé à la main avec des options ; il doit fonctionner sans `RELAIS_AIDE`.

## Ce que le script rend

- **Étapes** : une ligne `@etape N ok|ko message` sur la sortie standard (le catalogue écrit sur le descripteur 3 après `exec 3>&1`) ; `N` est le rang dans `etapes`. Une étape non annoncée reste « en attente » ; une ligne `@etape` mal formée est une ligne de sortie ordinaire.
- **Sortie** : sortie standard et sortie d'erreur, ligne à ligne, montrées en direct au technicien (jamais en mode client) et gardées chiffrées sur le hub.
- **Code de retour** : 0 réussite ; tout autre code est un échec, et la dernière ligne de la sortie d'erreur dit pourquoi (`derniere_erreur`). L'agent pose ses propres codes, négatifs : `-1` annulée, `-2` `duree_max` dépassée, `-3` lancement impossible, `-4` agent arrêté.
- **Lignes structurées** : des lignes `@interface`, `@vlan` et `@alerte` sur la sortie standard renseignent le hub ; elles quittent la sortie lisible, comme `@equipement`, `@voisin`, `@stockage` et `@fichier`, que le hub 0.7.0 ignore (section suivante).
- **Masquage** : avant de quitter l'agent, toute occurrence d'une valeur secrète (et de ses formes échappées courantes), même coupée entre deux lectures, devient `●●●●`. Un script n'écrit jamais un secret.

**Le masquage est un filet de sécurité, pas une garantie.** Il rattrape l'erreur d'un script honnête (un `set -x`, un écho de la commande de connexion), jamais un script qui veut faire sortir un secret : **un script signé peut toujours faire sortir un secret qu'on lui confie.** Ne passent pas le masquage, entre autres : le secret encodé (base64, hexadécimal, caractères espacés, inversé, casse changée) et le secret coupé par un saut de ligne que le script émet lui-même (`S3cr3` puis `t!Pa55` sur la ligne suivante). Ce dernier cas n'est pas fermé : il faudrait retenir chaque ligne jusqu'à la suivante, ce qui fige la sortie en direct (une invite reste cachée tant que l'équipement ne répond pas), et le script le contourne de toute façon en glissant un caractère entre les deux moitiés. À l'inverse, un secret court (`cisco`) masque aussi le texte ordinaire qui le contient. La protection d'un secret tient donc à qui le reçoit : un script signé par l'admin, lancé par une personne autorisée, vers une connexion déclarée (voir « Où part un identifiant du coffre »).

## Lignes structurées

Un script renseigne le hub par des lignes de la sortie standard :

```
@<type> clé=valeur clé="valeur avec espaces" …
```

- `@` en tête de ligne, puis le type, puis des champs `clé=valeur` séparés par des espaces ou tabulations. Clé : minuscules, chiffres et `_`, une lettre d'abord. Une valeur qui contient une espace ou un guillemet s'écrit entre guillemets ; dedans, `\"` et `\\` sont les seuls échappements. Une valeur vide s'écrit `clé=` ou `clé=""`.
- Bornes : 1 Kio par valeur, 32 champs par ligne (clés inconnues comprises), 10 000 lignes par exécution ; ni caractère de contrôle ni UTF-8 invalide.
- Types et clés reconnus (une clé inconnue est écartée, la ligne gardée) :

| Type | Clés |
|---|---|
| `equipement` | `serie`, `nom`, `modele`, `version`, `plateforme`, `rommon`, `adresse`, `mode` (`install` ou `bundle`) |
| `interface` | `nom`, `etat`, `mode`, `vlan`, `poe`, `description` |
| `vlan` | `id` (1 à 4094), `nom` |
| `voisin` | `nom`, `modele`, `adresse`, `port_local`, `port_distant`, `protocole` |
| `stockage` | `fs`, `total`, `libre` (octets) |
| `fichier` | `fs`, `nom`, `taille` (octets), `etat` (`en_service`, `inactif` ou `autre`) |
| `alerte` | `niveau`, `message` |

Ce qu'en fait le hub 0.7.0, qui ne tient aucun inventaire :

- `@interface` et `@vlan` d'une lecture lancée par « Lire » (rôle `inventaire`, ci-dessous) remplissent les listes du formulaire de lancement, pour cette connexion, gardées en mémoire 15 min, jamais en base ;
- `@alerte` publie l'événement « Console sans réponse après redémarrage » (`equipement.non_revenu`) ;
- `@equipement`, `@voisin`, `@stockage` et `@fichier` sont reçues et ignorées, sans erreur : un script écrit pour la 0.6 reste valable.

Exemples :

```
@equipement serie=FOC1234X567 nom=sw-accueil modele=WS-C2960X-24PS-L version=15.2(7)E9 mode=bundle
@interface nom=Gi1/0/1 etat=up mode=acces vlan=10 poe=oui description="Bureau 12, prise B"
@stockage fs=flash: total=122185728 libre=61437952
@fichier fs=flash: nom=c2960x-universalk9-mz.152-7.E9.bin taille=26476544 etat=en_service
@alerte niveau=critique message="équipement non revenu après 20 min"
```

L'agent retire de la sortie lisible (suivi en direct, sortie gardée, historique du boîtier) toute ligne qui commence par `@` suivi d'un de ces types, bien formée ou non. Une ligne mal formée (guillemet non fermé, échappement inconnu, clé en double, valeur hors liste ou non numérique, bornes dépassées) est ignorée et comptée, comme les lignes au-delà de 10 000. Une ligne qui commence par `@` sans type connu (`@ 10:00`) reste une ligne lisible, et `@etape` garde son rôle. Les lignes passent le masquage comme le reste de la sortie, puis partent au hub à la fin de l'exécution (`execution.donnees`, protocole § 17), avant sa fin. Seule la sortie standard est lue : une ligne `@` sur la sortie d'erreur reste lisible. Les valeurs sont du texte : le hub les échappe à l'affichage.

## Rôles

`roles` désigne ce que le hub demande à un script ; `familles` les familles d'équipements visées. Deux listes fermées, validées aussi par l'agent (un rôle inconnu rendrait le script invalide sur un boîtier en 0.6.1) :

- `roles` : `inventaire`, `inventaire-stockage`, `sauvegarde-config` ;
- `familles` : `cisco-ios`, `cisco-iosxe` (exigée dès qu'il y a un rôle).

```yaml
roles: [sauvegarde-config]
familles: [cisco-ios, cisco-iosxe]
```

Le hub prend le script **publié vers ce boîtier** de plus haute version qui porte le rôle : jamais un script non publié. Il ne lance jamais un script de lui-même : chaque lancement part d'un humain.

| Rôle | Usage depuis la 0.7.0 |
|---|---|
| `sauvegarde-config` | « Sauvegarder la configuration » de l'onglet Terminal : le script dépose la running-config et la startup-config (`relais_deposer --type running|startup`), rangées en fichiers du site (« Dépôt typé », plus bas) |
| `inventaire` | « Lire » d'un formulaire de lancement : le script lit les interfaces et les VLAN de la connexion choisie (`@interface`, `@vlan`) pour proposer des listes ; sans lecture, le champ reste libre et validé (format d'interface, VLAN 1 à 4094). Bouton masqué sans script de ce rôle publié vers le boîtier |
| `inventaire-stockage` | gardé dans la liste fermée ; le hub ne s'en sert plus. Pour libérer la flash, publier un script de nettoyage et le lancer comme un autre |

**« Mettre à jour l'IOS ».** Cette action du terminal ne passe pas par un rôle : elle propose les scripts publiés vers le boîtier qui ont un paramètre `image` de type `fichier` (`ios-upgrade` présélectionné s'il y est). Le panneau montre le formulaire du script, sur la connexion ouverte ; l'image se choisit dans la Bibliothèque. Les contrôles (plateforme et modèle de l'image, ROMMON, place sur la flash) sont faits par le script, au lancement : le hub n'en fait aucun. Pour une opération préparée, un paramètre `modeles` laissé vide est prérempli avec la liste de compatibilité du fichier de la Bibliothèque.

## `--lister` (source: script)

Pour un champ `source: script`, Relais appelle `run.sh --lister <id du champ>` dans les mêmes conditions, sans paramètres ni secrets, 10 s au plus. Le script écrit une valeur JSON par ligne : une chaîne, ou `{ "valeur": "…", "libelle": "…", "groupe": "…" }`. Code non nul : la liste est vide et l'erreur montrée.

## Bibliothèque d'aide

`relais.sh` (à sourcer : `. "$RELAIS_AIDE"`) et `relais.py` (`import relais`) exposent les mêmes fonctions ; chacune appelle `relais-agent aide <commande>`, qui joint l'agent par `RELAIS_SOCKET` avec `RELAIS_JETON`. Une session vers l'équipement par exécution, tenue par l'agent ; la console est prise au clavier pour la durée de l'exécution, sous l'identité `script:<id de l'exécution>` (c'est elle qui apparaît comme porteuse du clavier), et enregistrée comme une session.

| Shell | Python | `relais-agent aide` | Rôle |
|---|---|---|---|
| `relais_connect [ID]` | `connect(id=None)` | `connect [ID]` | ouvre la session vers `RELAIS_CONNEXION` ; avec `ID`, s'authentifie avec `RELAIS_<ID>_*` puis passe en mode privilégié : `enable` jusqu'à l'invite `#` (console, SSH, telnet) |
| `relais_envoyer LIGNE` | `envoyer(ligne)` | `envoyer LIGNE` | envoie une ligne (retour chariot ajouté) |
| `relais_envoyer_secret LIGNE` | `envoyer_secret(ligne)` | `envoyer-secret` (ligne lue sur l'entrée standard) | envoie une ligne qui contient un secret, jamais en argument ni dans la sortie ; son écho est masqué |
| `relais_attendre_invite [MOTIF] [DÉLAI]` | `attendre_invite(motif=None, delai=60)` | `attendre-invite [MOTIF] [DÉLAI]` | écrit ce que l'équipement a envoyé jusqu'à l'invite (ERE, défaut `[>#] *$`, `--More--` paginé seul) ; code 1 au délai dépassé |
| `relais_console_login [ID]` | `console_login(id="acces")` | `console-login [ID]` | `Username:`, `Password:`, `>`, `enable` ; échec net « identifiant refusé par l'équipement » |
| `relais_break` | `break_()` | `break` | break série (console seulement) |
| `relais_ip_vers ADRESSE` | `ip_vers(adresse)` | `ip-vers ADRESSE` | écrit l'adresse du boîtier côté de l'équipement (pour TFTP ou HTTP) |
| `relais_deposer [--type T] FICHIER [NOM]` | `deposer(chemin, nom=None, type=None)` | `deposer [--type T] FICHIER [NOM]` | envoie un fichier du dossier de l'exécution au hub (ci-dessous) |
| `relais_fin` | `fin()` | `fin` | ferme la session (sinon fermée à la fin de l'exécution) |

Codes de retour de `relais-agent aide` : 0 succès ; 1 échec attendu (délai dépassé, identifiant refusé, connexion impossible), message sur la sortie d'erreur ; 2 usage ; 3 jeton refusé ou exécution finie.

En Python, un code non nul lève `relais.Erreur` (sous-classe d'`Exception`) : `code` (1, 2 ou 3 ci-dessus), le message de `relais-agent` comme texte, et `sortie`, ce que la commande avait écrit avant d'échouer. Le message est aussi recopié sur la sortie d'erreur du script. Un script qui laisse l'exception remonter se termine en échec, et sa dernière ligne d'erreur devient `derniere_erreur`.

`connect` sans `ID` ouvre la session sans s'authentifier ; elle est permise en console et en telnet (le script conduit lui-même la connexion). En SSH, `connect` sans identifiant échoue avec le code 1 (« SSH : identifiant requis ») : la connexion SSH s'authentifie toujours, avec le mot de passe ou la clé de l'identifiant. Avec `ID`, un identifiant absent ou refusé par l'équipement échoue aussi avec le code 1.

SSH : mot de passe ou clé de l'identifiant ; clé d'hôte notée au premier contact (`known_hosts` du boîtier) puis comparée : une clé changée est refusée. Telnet : RFC 854 minimal, seules les options echo et suppress-go-ahead sont acceptées.

## Fichiers produits : `relais_deposer`

`relais_deposer FICHIER [NOM]` envoie au hub un fichier écrit dans le dossier de l'exécution (rapport `.md`, capture, configuration sauvegardée), 64 Mio au plus, sous `NOM` (défaut : le nom du fichier). Le hub le garde chiffré, rattaché à l'exécution, téléchargeable depuis sa page, puis en range une copie selon la destination choisie au lancement (« Ranger le résultat dans », `RELAIS_DESTINATION`) :

- `site` : dossier du site du boîtier (Site › Fichiers) ;
- `bibliotheque` : dossier par défaut de la bibliothèque ;
- `dossier:<id>` : un dossier choisi, de la bibliothèque ou du site ;
- vide : nulle part ailleurs que l'exécution.

Une exécution lancée depuis le hub choisit parmi ces quatre destinations, dans la limite de ses droits : `site` exige que le boîtier ait un site ; `dossier:<id>` vise un dossier de l'arbre du site du boîtier ou le dossier des résultats, et, pour un administrateur seulement, tout autre dossier de la bibliothèque. Une exécution **locale** (page web ou menu du boîtier, sans compte du hub) ne peut choisir que `site` ou `bibliotheque`, ou aucune : `dossier:<id>` est refusé. `bibliotheque` range dans le dossier du réglage `dossier_resultats`, ou, à défaut, dans un dossier « Résultats » créé au premier usage à la racine de la bibliothèque.

**Dépôt typé.** `relais_deposer --type running|startup|autre FICHIER [NOM]` (Python : `deposer(chemin, nom=None, type=None)`) marque le fichier comme une configuration (en-tête `X-Relais-Type`) : le hub la range, en plus de l'exécution, dans **Site › Fichiers › Configurations** du site du boîtier, sous `<nom d'hôte>_<AAAA-MM-JJ>_<HHMM>.cfg` (startup suffixé `-startup`, autre `-autre`, doublon `-2`, `-3`…), quelle que soit la destination choisie. Le nom d'hôte vient de la ligne `hostname` du fichier, sinon du nom affiché de la connexion, sinon `config` ; l'heure est celle du fuseau du hub. Ce dossier est sensible : téléchargement, envoi vers un boîtier, dépôt et déplacement sous confirmation d'identité, chaque accès journalisé. Le téléchargement depuis la page de l'exécution suit la même règle. Un boîtier sans site garde la configuration attachée à l'exécution seulement. Sans `--type`, rien ne change. Un autre type est une erreur d'usage (code 2). Le type suit le fichier gardé hors ligne et part à la reprise.

```sh
relais_deposer --type running cfg.txt running.txt
```

```python
relais.deposer("cfg.txt", "startup.txt", type="startup")
```

Les dépôts TFTP des équipements sur le boîtier remontent au hub de la même façon, sans exécution, le type déduit du nom (`startup` ; `run`, `confg`, `config` ou `.cfg` pour running ; sinon autre) (protocole § 17). Voir [`connexions-et-configurations.md`](connexions-et-configurations.md).

Le formulaire de lancement (hub, page locale, menu SSH) propose le dossier du site s'il existe, sinon la bibliothèque. Le rangement suit les droits de qui a lancé ; refusé, le fichier reste attaché à l'exécution. Hors ligne (hub injoignable), l'agent garde le fichier dans son état et le dépose à la reprise, sans perte ; un dépôt refusé par le hub est mis de côté, jamais supprimé. Le script ne choisit pas la destination : il dépose, Relais range.

## Mode client

En mode client (sans technicien), seuls les scripts `public: client` sans paramètre de type `fichier`, `identifiant` ou `mot_de_passe` sont proposés et lançables. Le client voit les étapes en voyants, jamais la sortie brute.

Une **opération préparée** va plus loin : un technicien choisit sur le hub le script `public: client`, sa connexion, son fichier et son identifiant ; le boîtier la garde (sans aucun secret) jusqu'à son échéance, et le client la lance d'un bouton. Les identifiants partent du hub au lancement seulement : le hub doit alors être joignable. L'exécution part du hub, d'origine `client` (protocole § 17).

Ce que le script reçoit d'une opération préparée :

- le fichier choisi dans son premier paramètre `fichier` (nom, `_MD5`, `_TAILLE`, comme au lancement depuis le hub) ;
- l'identifiant choisi dans son premier paramètre `identifiant` ;
- l'accord pour libérer la flash dans le paramètre `liberer_flash` de type `case`, s'il en a un (`true` ou `false`) ;
- la liste des modèles visés dans le paramètre `modeles`, s'il en a un : la saisie du technicien, sinon la liste de compatibilité du fichier ;
- la valeur `defaut` du manifeste pour tout autre paramètre. Un paramètre `requis` sans défaut empêche de préparer l'opération.

## Scripts locaux

Un technicien peut déposer un script (`.zip`) sur un boîtier, par la page web locale ou le menu (`relais-agent script deposer <zip>` documenté dans l'aide du menu). Un script local n'est pas signé, reste sur ce boîtier, est toujours `public: technicien` et porte le badge « local, non signé ».
