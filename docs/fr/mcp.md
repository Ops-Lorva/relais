[English](../en/mcp.md) · **Français**

# Clés d'API et serveur MCP

Le hub sert le protocole MCP (Model Context Protocol) sur `/mcp`. Une IA branchée dessus lit la documentation des sites que voit le compte de sa clé : sites, réseaux, équipements, ports, topologie, baies, liste des fichiers. Avec les droits voulus, elle documente aussi réseaux, équipements, ports, câbles et fichiers, comme les pages du site, et lance des commandes sur les équipements d'un site à travers son boîtier (voir [Commandes sur les équipements](#commandes-sur-les-équipements)). Elle ne supprime rien.

Une clé porte les droits et les sites de son compte, rien de plus. Ce qui n'en sort jamais :

- les valeurs des identifiants : une fiche d'équipement donne le **nom** de son identifiant, pas l'utilisateur ni le mot de passe, même pour un compte qui a le droit « Voir les mots de passe » ;
- les mots de passe des Wi‑Fi : aucun outil ne les rend ;
- le contenu des fichiers : leur nom, leur dossier, leur taille et leur date seulement ;
- les relevés de réseau : un réseau rend ses adresses documentées et réservées.

Un outil d'écriture ne fait que rattacher un identifiant existant par son id ; il n'en pose jamais la valeur.

## Le droit

Créer une clé et s'en servir demandent le droit **« Clés d'API (IA, MCP) »** (`api.cles`). Le groupe Administrateur l'a ; le groupe Technicien livré ne l'a pas. Cochez-le dans le groupe voulu (Réglages › Utilisateurs › Groupes de droits). Voir [Groupes de droits](security.md#groupes-de-droits).

Sans ce droit, la section n'apparaît pas dans le profil, et une clé déjà créée est refusée (`403`).

## Créer une clé

1. Mon compte › Accès terrain, carte **Clés d'API**.
2. « Créer une clé », nommez-la (le poste ou l'outil qui s'en servira). Le second facteur est redemandé.
3. La clé, `rls_…`, s'affiche **une seule fois**. Le hub n'en garde qu'une empreinte : perdue, elle se révoque et se remplace.

Un compte peut avoir plusieurs clés. La carte donne, pour chacune, sa date de création et de dernière utilisation, et le bouton « Révoquer ». La création et la révocation sont écrites au journal ; chaque appel d'outil aussi (« Lit la documentation par clé d'API », avec l'outil et ses arguments ; « Écrit la documentation par clé d'API », avec l'outil et sa cible, jamais le contenu d'un fichier), à côté de l'entrée qu'écrit la page elle-même.

À la création, une clé peut recevoir une expiration de 30, 90 ou 365 jours ; par défaut elle n'expire pas. La carte affiche la date d'expiration. Une clé révoquée ou expirée, ou celle d'un compte désactivé, est refusée aussitôt (`401`), et le mode Go d'une clé expirée s'arrête. Désactiver un compte révoque ses clés ; elles ne reviennent pas à la réactivation.

## Brancher un client MCP

- Adresse : `https://relais.example.com/mcp` (rappelée sur la carte).
- Transport : HTTP (« Streamable HTTP »), `POST` seulement, réponses en JSON. Sans session.
- Authentification : en-tête `Authorization: Bearer rls_…`.
- Versions du protocole : `2026-07-28`, et `2025-11-25`, `2025-06-18`, `2025-03-26`.

Format courant des fichiers de configuration des clients MCP :

```json
{
  "mcpServers": {
    "relais": {
      "type": "http",
      "url": "https://relais.example.com/mcp",
      "headers": { "Authorization": "Bearer rls_votre_cle" }
    }
  }
}
```

Gardez la clé hors des dépôts de code : elle ouvre vos sites avec les droits de son compte.

Le hub borne les appels à 120 par minute et par adresse (`429` au-delà).

## Outils

| Outil | Arguments | Rend |
|---|---|---|
| `list_sites` | — | les sites visibles, avec leur id |
| `get_site_overview` | `site_id` | adresse, contact, notes, compteurs, boîtiers et leur état en ligne |
| `list_networks` | `site_id` | réseaux : VLAN, sous-réseau, passerelle, plage DHCP, `automatic_survey` (heure, boîtier) s'il est réglé |
| `get_network` | `site_id`, `network_id` | le réseau, son `automatic_survey`, sa charge, ses adresses documentées et réservées |
| `list_equipment` | `site_id`, `type` et `query` facultatifs | équipements, filtrés par type ou par texte (nom, marque, modèle, numéro de série, adresse IP ou MAC) |
| `get_equipment` | `site_id`, `equipment_id` | la fiche : adresses, interfaces, baie, nom de l'identifiant, ports documentés (libellé, mode, réseau natif, réseaux tagués, équipement et port en face), emplacements d'un panneau modulaire, noms de ports comme `D-07` |
| `get_topology` | `site_id` | liens entre équipements d'infrastructure, panneaux traversés, extrémités nommées, nombre de clients |
| `list_racks` | `site_id` | baies : hauteur, unités occupées, nombre d'équipements |
| `list_web_bookmarks` | `site_id` | favoris web de l'onglet Web : nom, adresse ; listé et servi seulement avec le droit de l'onglet Web |
| `list_files` | `site_id` | fichiers du site : nom, dossier, taille, date |
| `list_credentials` | `site_id` | identifiants du coffre du site : id, nom, portée, champs renseignés ; jamais une valeur |

Un site que le compte ne voit pas répond comme un site inexistant (« site not found »).

### Écriture

Chaque outil d'écriture demande le droit de la page correspondante, vérifié après le site : « Documenter le site » (`site.documenter`), et pour `upload_file` « Fichiers du site » (`fichiers.site`) sur un site où le compte peut agir. Sans lui : « forbidden ». La validation est celle des formulaires ; une saisie refusée rend son message. Chaque outil rend l'objet écrit, comme l'outil de lecture correspondant.

| Outil | Arguments | Fait |
|---|---|---|
| `create_network` | `site_id`, `name`, `vlan`, `subnet`, `gateway`, `dhcp_start`, `dhcp_end`, `note` facultatifs | documente un réseau |
| `update_network` | `site_id`, `network_id`, les champs à changer, `automatic_survey` facultatif (`time` HH:MM ou vide pour jamais, `box_id`) | un champ omis reste, une chaîne vide l'efface ; `automatic_survey` demande le droit « Outils réseau et captures » |
| `create_equipment` | `site_id`, `name`, `type`, `brand`, `model`, `serial`, `address`, `mac`, `note`, `port_count`, `credential_id`, `interfaces`, `slots` facultatifs | documente un équipement ; un modèle du catalogue donne marque, ports et connecteurs |
| `update_equipment` | `site_id`, `equipment_id`, les champs à changer, `slots`, `rack_id`, `position_u`, `height_u` | changer de modèle garde les ports documentés ; `rack_id` 0 le sort de sa baie ; `slots` (`name`, `previous_name`, `port_count`, `medium`, `destination`) remplace les emplacements d'un panneau, et un emplacement garde ses câbles sous son nom ou `previous_name` |
| `update_ports` | `site_id`, `equipment_id`, `ports` (`number` ou `name`, `label`, `mode`, `native_network_id`, `tagged_network_ids`, `connector`, `medium`, `address`), `interfaces`, `primary_address` facultatifs | un lot de ports d'un équipement ; les autres ports et les câbles restent |
| `link_ports` | `site_id`, `equipment_id`, `port` ou `port_name`, `side` facultatif, puis `to_equipment_id` et `to_port` ou `to_port_name` (`to_side` facultatif), ou `to_text` | un câble, noté aux deux bouts ; un panneau a une face `rear` ; le port d'un panneau modulaire se nomme comme `D-07` |
| `unlink_ports` | `site_id`, `equipment_id`, `port` ou `port_name`, `side` facultatif | retire le câble aux deux bouts |
| `upload_file` | `site_id`, `name`, `content` ou `content_base64`, `folder` facultatif (`results`, `plans`) | dépose un fichier, 512 Kio au plus |

Le dossier `configs` demande une élévation de session (second facteur redemandé), qu'une clé ne peut pas donner : `upload_file` le refuse. Rien ne se supprime par MCP : ni équipement, ni réseau, ni baie, ni fichier, ni site.

## Commandes sur les équipements

L'IA lance des lignes de commande sur un équipement d'un site, dans une session SSH ou telnet que le hub ouvre à travers le boîtier du site. Lancer des commandes demande, en plus de `api.cles`, le droit « SSH et telnet » (`ssh.declare`) sur un site où le compte peut agir.

| Outil | Arguments | Rend |
|---|---|---|
| `list_command_targets` | `site_id` | les équipements qu'un boîtier atteint : adresse, connexion (adresse `ssh:` ou `telnet:` déclarée sur le boîtier), boîtier et son état, plateforme et id de l'identifiant de la connexion, et une note quand ils manquent |
| `run_commands` | `site_id`, `equipment_id`, `commands` (1 à 20 lignes, ASCII imprimable, 512 caractères chacune), `box_id`, `protocol` (`ssh`, `telnet`), `include` (filtre RE2 appliqué par le hub à la sortie), `timeout_seconds` (1 à 120, 30 par défaut), `wait_seconds` (0 à 50, 20 par défaut), `purpose` (montré à qui approuve), `accept_prompts` facultatifs | la demande : `outcome` `ran` (sortie nettoyée de chaque commande), `waiting_for_approval` (raison de chaque ligne, lien `approve_at`, `expires_at`), `refused`, `expired`, `cancelled` ou `failed` (code d'erreur et son sens) |
| `get_command_result` | `request_id`, `wait_seconds` facultatif | la même, en attendant la fin |
| `list_command_requests` | `site_id`, `status` facultatifs | les demandes de la clé, les plus récentes d'abord |
| `cancel_command_request` | `request_id` | annule une demande encore en attente |
| `get_command_mode` | — | `approval` ou `go`, avec `go_until` |

Une clé ne voit que ses propres demandes. L'adresse de l'équipement doit avoir été déclarée sur le boîtier par une personne (page du boîtier, adresse SSH ou telnet). Sur la page du boîtier, sous second facteur, cette personne fixe aussi la **plateforme** de la connexion (IOS et IOS-XE, NX-OS, ArubaOS-Switch, AOS-CX, Comware, Linux, ou aucune) et son **identifiant**, dans le périmètre du boîtier ; la plateforme déduite de la fiche de l'équipement est seulement présélectionnée. Chaque changement est écrit au journal. La fiche de l'équipement, qu'une clé peut modifier, ne fait que désigner la connexion par son adresse : sa marque, son modèle, son type et son identifiant ne décident de rien. Une connexion sans identifiant est refusée ; les valeurs de l'identifiant n'arrivent jamais à l'IA.

### Trois classes

Chaque ligne est classée pour la plateforme fixée sur la connexion. Sans plateforme, toute ligne est toujours humaine. Le lot prend la classe de sa ligne la plus dangereuse.

- **Lecture seule** : passe aussitôt. Un verbe de lecture connu (`show`, `display`, `dir`, `ping`, `traceroute` ; sous Linux une courte liste de formes exactes comme `uptime`, `ip addr`, `systemctl status <unité> --no-pager`) avec ses arguments dans la forme permise. `show running-config` et `display current-configuration` en entier sont en lecture seule : leur sortie est nettoyée. Pas en lecture seule : lire un fichier, un tube sur l'équipement, toute commande inconnue. Les alias ne sont pas lus.
- **Approbation** : tout le reste sur une plateforme réseau (mode configuration, sauvegarde de la configuration courante, copie locale, `clear`, `debug`, privilège, rebond vers un autre hôte…). Attend une personne, sauf si la clé est en mode Go. Sous Linux, cette classe est une liste blanche : seules les commandes d'inspection (`cat`, `head`, `tail`, `grep`, `ls`, `stat`, `wc`, `du`, `df`, `lsblk`, `uptime`, `uname`, `id`, `who`, `whoami`, `free`, `ps`, `top -b -n`, `nproc`, `hostname`, `date`, `dmesg`, les formes d'affichage de `ip`, `ss`, `ping -c`, `traceroute`, `dig`, `nslookup`, `journalctl`, `systemctl status`/`is-active`/`list-units`…, `docker ps`/`logs`), chacune avec une liste explicite d'options (options longues écrites en entier, le verbe en premier), et des chemins seulement absolus et propres : `/var/log` et ses noms ordinaires (les journaux sont nettoyés comme toute sortie), quelques fichiers du noyau (`/proc/meminfo`, `/proc/loadavg`, `/proc/net/dev`…, `/sys/class/net/<interface>/operstate`, `speed`, `carrier`, `address`, `mtu`) et quelques fichiers de `/etc` sans secret (`os-release`, `hostname`, `hosts`, `resolv.conf`, `timezone`, `issue`) ; jamais un chemin relatif, un fichier caché, `/tmp`, les fichiers d'un processus sous `/proc` ou un nom de clé privée.
- **Toujours humaine** : une personne l'approuve dans le hub, mode Go ou non.
  - Redémarrage et image de démarrage : `reload`, `boot`, `boot-loader`, `bootrom`, `config-register`, `install`, une image copiée vers une banque primaire ou secondaire.
  - Effacement : `write erase`, `erase`, `format`, `delete`, `reset saved-configuration`.
  - Remplacement de la configuration : `configure replace`, `rollback`, `checkpoint rollback`/`auto`, `configuration replace` ; l'écrasement de la configuration sauvegardée depuis une autre source (`copy <fichier> startup-config`, `startup saved-configuration`, `startup-default`). Sauvegarder la configuration courante (`write memory`, `copy running-config startup-config`, `save`) est une ligne à approuver.
  - Transferts : une copie qui nomme un lieu réseau où que ce soit (schéma, URL, partage, adresse, `user@hôte`), les verbes de transfert par leur seul nom (`backup`, `restore`, `export`, `import`, `upload`, `download`, `transfer`, `archive`, `tftp-server`), une sortie envoyée vers un fichier ou un serveur (`| redirect`, `| append`, `| tee`, `>`).
  - Les sorties qui impriment des secrets (`secret_show`) : `show tech-support`, `show snmp community`, RADIUS, TACACS, trousseaux de clés, FHRP, et `show running-config` restreint à une section AAA, SNMP, TACACS, RADIUS, HSRP, VRRP, clé, crypto, sans-fil, utilisateur ou ligne. Une IA ne lit jamais un secret : la page de la demande la marque « La sortie peut contenir des secrets ».
  - Le port de switch où le boîtier est branché (voir plus bas), et toute ligne d'une connexion sans plateforme.
  - Une **commande programmée** : qui programme ou déclenche d'autres commandes (EEM `event manager`, `kron`, `scheduler`, `alias`, `cli alias` et `cli var` de NX-OS, `macro`, `tclsh`, `guestshell`, `run`, `bash`, `archive` avec rollback, `revert`, une plage horaire, une variable `$(…)`…), avec toute ligne inconnue qui la suit dans le lot. Une ligne dont le mot de commande est inconnu, suivie plus loin d'un autre mot inconnu, est retenue aussi (elle a pu le définir).
  - Sous Linux : la syntaxe shell (guillemets, expansions, redirections, enchaînements), un shell ou un interpréteur, `alias`, `source`, `export` et les autres définitions avec toutes les lignes qui les suivent, et toute commande ou option hors de la liste blanche d'inspection.

Les mots dangereux sont aussi cherchés entre guillemets et après un `do`. Le port du boîtier vient de ses voisins CDP/LLDP : quand l'un d'eux est à l'adresse de la connexion déclarée, la ligne qui touche ce port est toujours humaine, y compris les formes ArubaOS-Switch et Comware qui nomment des ports sans entrer dans une interface (`vlan 10 untagged 5`, `spanning-tree 5 …`, `port GE1/0/1 to GE1/0/8`…). Sur un switch que le hub ne reconnaît pas comme voisin du boîtier, toute ligne qui nomme un port ou une plage de ports demande une personne, de même que supprimer un VLAN ou l'éteindre, car le hub ne connaît pas le VLAN du boîtier. Avec un voisin connu, supprimer ou éteindre le VLAN du boîtier n'est pas vu.

### Mode approbation et mode Go

Le **mode approbation** est le mode par défaut. Une demande qui attend une personne apparaît dans Activité › Demandes, et la notification « Demande de commandes à approuver » peut l'annoncer. Qui voit le site, peut y agir et a `ssh.declare` l'approuve ou la refuse, l'approbation sous second facteur ; le propriétaire de la clé peut approuver les siennes. Une demande non tranchée en 15 minutes expire. Un compte a 5 demandes en attente au plus ; une clé fait 30 demandes par 10 minutes au plus, et la notification part une fois par minute au plus par clé et par site.

La page de la demande montre les lignes de commande nettoyées, et signale une ligne qui contient une valeur masquée. « Afficher les commandes exactes », sous second facteur, les montre telles que l'IA les a tapées, et s'écrit au journal. N'approuvez que ce que vous avez lu : une valeur masquée peut cacher un changement. Le motif est toujours montré nettoyé.

Le **mode Go** s'active par le propriétaire de la clé, depuis le hub seulement : Mon compte › Accès terrain, carte Clés d'API, « Activer le mode Go », pour 1, 4, 8 (par défaut) ou 24 heures. Le second facteur est redemandé, sauf si la session a été ouverte par passkey récemment. Jusqu'à son terme, affiché sur la carte, les lots à approuver passent sans personne ; les lignes toujours humaines attendent encore. Il se coupe à tout moment ; il s'arrête seul. Une demande faite en mode Go qui part après son terme repasse en approbation. L'IA est invitée à demander à son propre utilisateur avant tout changement qui peut couper l'accès ou perdre de la configuration.

La liste toujours humaine protège des erreurs d'un assistant bien intentionné. Elle est bâtie à partir de commandes connues sur des plateformes connues et ne peut pas être prouvée complète : n'activez le mode Go que pour un assistant et une session de confiance, pour une durée limitée. Le mode approbation est celui où rien d'autre que la lecture seule ne passe sans une personne.

Le mode Go passe sans le hub, entre autres : les comptes et l'AAA (`username`, `local-user`, `aaa`), les lignes vty (`line vty`, `user-interface`), les communautés SNMP en écriture, les serveurs HTTP et SCP de l'équipement (`ip http server`, `ip scp server`, `feature scp-server`), les changements de routage et de spanning-tree, l'adresse de management, et la suppression d'un VLAN quand le voisin du boîtier est connu.

Tout est revérifié au lancement : clé, compte, droits, boîtier, adresse, connexion déclarée, sa plateforme et son identifiant, classe. Un changement fait échouer la demande.

### Questions de l'équipement

Aucune ligne d'un lot n'est envoyée comme réponse à une question de l'équipement. Avec `accept_prompts` (faux par défaut), une fois le lot approuvé par une personne ou en mode Go, le hub répond aux confirmations (`[confirm]` : Entrée, `[y/n]` : y, `[yes/no]` : yes) et accepte une valeur par défaut entre crochets (`Destination filename [startup-config]?`) par Entrée ; chaque question répondue est rendue avec la commande et écrite au journal. Sans lui, toute question fait échouer la demande (`confirm_prompt`). Une question qui parle de mot de passe, phrase secrète, secret, clé, login ou nom d'utilisateur (en anglais : password, passphrase, secret, key, login, username), et une question que le hub ne reconnaît pas, ne reçoivent jamais de réponse : la demande échoue et la session se ferme. `accept_prompts` ne dispense jamais un lot de son approbation.

### Connexion

- **Clé d'hôte** : jamais acceptée au premier contact par une IA. Une personne doit s'être connectée une fois à l'adresse depuis l'onglet Terminal, ou avoir accepté sa nouvelle clé ; sinon la demande échoue (`host_key`).
- **Telnet** : une adresse se déclare en telnet sur la page du boîtier, comme une adresse SSH (port 23 par défaut). Le telnet vers Linux ou Comware est refusé.
- Deux exécutions à la fois par boîtier, une par connexion ; 5 minutes par demande au plus, 64 Kio de sortie par commande, 256 Kio par demande.

### Ce qui est gardé

- **Les sorties** sont nettoyées avant d'être stockées ou rendues : les valeurs de tous les identifiants du périmètre du boîtier (site, boîtier, ports du boîtier) et leurs formes échappées usuelles, puis les motifs des configurations qui portent un secret (mots de passe, secrets, clés, communautés SNMP, empreintes, clés privées). Un identifiant dans une URL, un en-tête `Authorization`, `mysql -p…` sont masqués ; après une commande qui liste les communautés SNMP, la première colonne de chaque ligne est masquée. Limites : une syntaxe que les motifs ne connaissent pas, un secret encodé (base64, vidage hexadécimal) ou coupé par un saut de ligne passe.
- **Les lignes de commande** sont nettoyées de même pour les pages et le journal ; les lignes telles que tapées sont scellées en base.
- **L'enregistrement de session** : brut, comme une session SSH d'une personne, dans Activité › Sessions.
- **Le journal** : la demande (nombre de lignes, classe, mode d'exécution, `accept_prompts`), chaque approbation ou refus, chaque commande lancée et chaque question répondue, nettoyés.

Sur une cible Linux, la liste toujours humaine protège d'une erreur honnête ; ce n'est pas une frontière de sécurité. Un chemin est lu tel que tapé : un lien symbolique sous `/var/log` peut mener ailleurs. Donnez à l'IA un compte Linux qui a les droits nécessaires, pas plus.
