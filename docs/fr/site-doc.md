[English](../en/site-doc.md) · **Français**

# Documenter un site

Chaque site garde sa documentation, saisie à la main : réseaux, Wi‑Fi, équipements, baies. Quatre onglets de la fiche du site : **Réseaux**, **Équipements**, **Topologie**, **Baies**.

Tout compte qui voit le site la lit. Créer, modifier et retirer demandent le droit « Documenter le site », que le groupe Technicien a. Voir [Groupes de droits](security.md#groupes-de-droits).

Rien ne se remplit seul. Le relevé d'un réseau se lance à la demande, ou chaque nuit si vous le planifiez ; un relevé planifié ne fait que rafraîchir ce qui est vu, et vous choisissez ce qui devient une fiche.

## Réseaux

Un réseau : nom, VLAN, sous-réseau, passerelle, plage DHCP, note. Un Wi‑Fi : SSID, réseau, sécurité, mot de passe, note. Le mot de passe se saisit dans la fenêtre du Wi‑Fi et se garde chiffré ; la fenêtre ne le réaffiche jamais : laissé vide, l'actuel reste, **Effacer** le retire. Un Wi‑Fi ouvert n'en a pas. Dans la liste, **Voir** le révèle avec un bouton **Copier**, comme les valeurs d'un identifiant : droit « Voir les mots de passe », second facteur redemandé, note au journal (« Révèle le mot de passe du Wi-Fi », avec le SSID et le site). L'export avec les identifiants l'ajoute à la feuille Identifiants.

La liste donne la **charge** de chaque réseau : adresses prises sur adresses utilisables.

Un clic sur un réseau ouvre sa page :

- chaque adresse du sous-réseau en case, un /24 à la fois avec des flèches vers les suivants, jusqu'à un /22 : passerelle, équipement, réservée, vue par un relevé, plage DHCP, libre ;
- **Réserver** une adresse avec un libellé ; un clic sur une case libre préremplit l'adresse. **Libérer** la rend ;
- deux listes : **Relevé** (adresses vues, pas encore documentées) et **Documentées**.

### Relevé

« Relever par <boîtier> » lance un scan de découverte du sous-réseau par un boîtier en ligne du site. C'est l'outil de scan de la fiche du boîtier : même suivi, même droit (« Outils réseau et captures »), un /22 au plus.

Au retour :

- les adresses vues et non documentées sont listées avec leur adresse MAC, le fabricant et le nom lus ;
- cochez celles à garder, puis **Créer les fiches cochées**. Le bouton d'une ligne crée la sienne. Le type se déduit du fabricant quand il ne fait qu'une sorte d'équipement (des caméras, par exemple) ; sinon la fiche est créée en « Autre » ;
- ce que vous ne cochez pas reste dans la liste ;
- les adresses documentées disent si le relevé les a vues.

Quand le scanner du boîtier ne connaît pas un fabricant, le hub le lit dans le registre public des préfixes MAC, qu'il télécharge (`RELAIS_OUI_URL`). Aucune adresse MAC ne sort du hub.

Le boîtier ne lit les adresses MAC que sur le réseau où il est branché. Sur un réseau joint à travers un routeur, il ne voit que les adresses qui répondent. À partir de l'agent 1.1.1, le boîtier relève aussi un réseau privé joint par sa passerelle par défaut ; avant, il lui fallait une patte ou une route vers ce réseau.

Une adresse vue avec l'adresse MAC d'une fiche existante est rattachée à cette fiche : un routeur présent dans plusieurs réseaux ne se documente qu'une fois. L'adresse du boîtier qui a mené le relevé est reconnue et ne se propose pas.

« Analyser les ports par <boîtier> » lance un scan des cent ports TCP les plus courants sur le même sous-réseau, deux minutes environ par /24. Les ports ouverts s'affichent dans la liste du relevé et sur la fiche de l'équipement. À la création d'une fiche, un flux RTSP (554) donne le type Caméra, un partage de fichiers ou un bureau à distance (445, 3389) le type Serveur.

### Relevé automatique

La ligne **Relevé automatique** de la page d'un réseau le règle : **Jamais** (par défaut) ou **Chaque nuit**, à une heure du fuseau du hub (Réglages), par un boîtier du site. Même droit que le bouton, mêmes limites (IPv4, un /22 au plus). Seul le scan de découverte se lance : il met à jour les adresses vues et absentes et la liste **Relevé**, ne crée aucune fiche et n'analyse jamais les ports.

Les boîtiers proposés sont ceux du site capables du scan. Un boîtier lite ne l'est que si nmap est installé sur son hôte (voir [Installation lite](lite-install.md)) ; il est proposé tant qu'il est en ligne et l'annonce.

Chaque passage est noté dans l'activité, par le système. Boîtier hors ligne ou occupé, relevé du réseau déjà en cours : la nuit est sautée et notée comme telle ; elle n'est pas rattrapée ensuite, ni après un redémarrage du hub.

À partir de l'agent 1.2.0, le boîtier demande aussi son nom à chaque hôte du réseau où il est branché, en mDNS : une question par hôte sur son port 5353, rien en multidiffusion. Le nom d'hôte remplit le nom de la fiche, et le nom que l'équipement annonce (souvent son modèle) le champ Modèle.

L'agent 1.3.0 pose trois questions de plus, toujours une par hôte et en unicast : la découverte ONVIF (UDP 3702) pour les caméras et encodeurs, la découverte des caméras qui écoutent sur UDP 37020, et SNMP v2c avec la communauté `public` (sysName et sysDescr) pour les switches et routeurs qui l'ont laissé ouvert. Avec un hub 1.5.0, la fiche créée depuis le relevé reçoit le type reconnu (caméra, switch), la marque sous son nom d'usage et le modèle.

Un équipement présent dans plusieurs réseaux n'a qu'une fiche. Sous le formulaire, le tableau des interfaces reçoit une ligne par interface (`Vlan100`, `Gi1/0/1`, `LAN`…) avec son adresse ; le réseau se déduit de l'adresse, et chaque interface occupe son adresse dans le plan de ce réseau. Le champ « Adresse » reste l'adresse de gestion ; laissé vide, il prend celle de la première interface.

## Équipements

Une fiche : nom, type, marque, modèle, numéro de série, adresse IP, adresse MAC, nombre de ports, identifiant du coffre, note. Le réseau se déduit de l'adresse.

Chaque port a un libellé, un réseau et ce qui y est branché :

- le port d'un autre équipement du site. Le lien se pose des deux côtés ;
- ou un texte libre.

Un **panneau de brassage** a deux faces par port : l'avant (vers le switch) et l'arrière (vers la prise ou l'équipement au bout).

Le support se choisit par port : RJ45, fibre simplex (un brin) ou fibre duplex (une paire).

Hors panneau, chaque port porte aussi son type (RJ45 ou SFP) et son profil : accès, ou trunk avec le réseau choisi pour natif. Les réseaux **Tagués** se cochent sur la fiche ; le réseau natif et les réseaux d'un autre site n'y sont pas gardés.

Un panneau **modulaire** se compose d'emplacements, comme un tiroir optique : sous **Emplacements** sur sa fiche, chaque emplacement a un nom court (`A`, `B`…) et est vide ou porte une cassette, avec son nombre de ports, leur support et la destination de son câble (le local où il part). **+ Emplacement(s)** en ajoute une série : 3 emplacements à partir de `A` avec 6 ports fibre duplex chacun donnent `A`, `B`, `C` ; une cassette de 0 port est un emplacement vide. Les ports du panneau sont ceux de ses cassettes, nommés comme sur place : `A-1` à `A-6`, `D-01` à `D-12` (le numéro complété à la taille de la cassette). Ils sont listés sous leur cassette, en prennent le support, et se choisissent par ce nom pour brasser un autre équipement ; l'export les nomme de même. Un panneau plat qui reçoit ses premiers emplacements garde ses ports par numéro.

Réduire le nombre de ports, réduire ou retirer une cassette, ou retirer un équipement défait les liens des ports qui disparaissent. Renommer ou déplacer un emplacement les garde.

## Topologie

L'onglet Topologie dessine l'infrastructure du site (pare-feu, routeurs, switchs, points d'accès) d'après les liens documentés sur les ports : un arbre par groupe d'équipements reliés, avec les ports de chaque lien, son support et les panneaux traversés. Les autres équipements sont comptés comme clients sur l'appareil où ils sont branchés. Un bout nommé en texte libre s'affiche au-dessus de son équipement ; un lien hors de l'arbre (boucle, double lien) est noté sur l'équipement. L'infrastructure sans aucun lien est listée à part. Rien n'est détecté : la vue ne montre que ce que disent les fiches.

## Baies

Une baie : nom, hauteur en U, emplacement, note.

- **Créer en série** : un nombre de baies, une hauteur, un préfixe et un premier numéro. 32 baies de 24U avec le préfixe `IDF-` donnent `IDF-01` à `IDF-32`.
- La page d'une baie montre sa **vue de face**, sa charge en U et ses photos.
- Un clic sur un U libre préremplit le placement : l'équipement, l'unité du bas, la hauteur en U. La croix sort l'équipement de la baie.
- **Photos** : JPEG, PNG ou WebP, 20 Mo au plus. Elles sont chiffrées sur le disque du hub et comprises dans ses sauvegardes.

Retirer une baie garde ses équipements, hors baie.
