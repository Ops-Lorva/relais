# Protocole boîtier ↔ hub (version 1)

Référence du lien entre l'agent d'un boîtier et le hub. Le code partagé est `internal/agentproto` ; ce document et ce paquet doivent rester d'accord.

C'est toujours le **boîtier qui appelle le hub**. Le lien agent passe dans le tunnel WireGuard servi par le hub lui-même (§ 6) : un WebSocket en clair, chiffré par le tunnel. Si le tunnel ne monte pas, ou si le hub n'a pas de tunnel (`RELAIS_WG_ENDPOINT` vide), le boîtier passe par l'URL publique du hub (`url_secours`, en HTTPS).

Tous les champs JSON sont en `snake_case` français. Les heures sont en secondes Unix UTC.

## 1. Appairage

`POST /api/v1/pairing` sur le **port web** du hub (`:8470`, seule API exposée sur Internet avec la page web). Limité en débit.

Requête (`agentproto.DemandeAppairage`) :

```json
{
  "code": "K7Q4-9MZT",
  "nom_hote": "relais-04",
  "cle_wg_publique": "<clé publique WireGuard, base64>",
  "version_agent": "0.1.0",
  "arch": "arm64"
}
```

Le hub normalise le code (`agentproto.NormaliserCode` : majuscules, sans espaces ni tirets) et le compare à `codes_appairage.code_hash` (SHA-256 hex). Un code sert une seule fois et expire au bout de 24 h.

Réponse 200 (`agentproto.ReponseAppairage`) :

```json
{
  "boitier_id": 4,
  "nom": "Relais-04",
  "jeton_agent": "<32 octets aléatoires, base64url>",
  "ip_tunnel": "10.77.0.2",
  "reseau_tunnel": "10.77.0.0/24",
  "url_agent": "http://10.77.0.1:8444/agent/v1",
  "url_secours": "https://relais.example.com/agent/v1",
  "wireguard": { "cle_publique": "…", "point_acces": "hub.example.test", "port": 51820, "ips_autorisees": ["10.77.0.1/32"] }
}
```

- `wireguard` (`agentproto.ConfigWG`) : pair WireGuard du hub. `null` si le hub n'a pas de tunnel ; `url_agent` vaut alors l'URL de secours.
- `url_agent` : `/agent/v1` dans le tunnel, `http://<première adresse du réseau>:8444/agent/v1`.
- `url_secours` : `/agent/v1` par l'URL publique du hub (`RELAIS_AGENT_URL`).

Refus (code inconnu, expiré ou déjà utilisé) : 403 `{"erreur":"code refusé"}`, même corps dans tous les cas. Trop de demandes : 429.

Le boîtier conserve `boitier_id`, `nom`, `url_agent`, `url_secours`, `jeton_agent` et la configuration du tunnel (fichier local en 0600). Le hub ne garde que le hash du jeton.

## 2. Connexion

`GET /agent/v1` en WebSocket, sur le **port agents** du hub (`:8444`) comme sur le **port web** (`:8470`), pour les boîtiers qui passent par l'URL publique. Même gestionnaire, mêmes règles. En-tête :

```
Authorization: Bearer <jeton_agent>
```

Jeton refusé : 401, avant l'ouverture du WebSocket. Le corps distingue la révocation :

- boîtier révoqué (jeton connu, `revoque_le` renseigné) : `Content-Type: application/json`, corps `{"erreur":"revoque"}`. L'agent renomme alors son état (`agent.json`, les listes et les réglages reçus du hub) en `<nom>.revoque-<date>`, redemande au système les valeurs d'installation et repasse en attente d'appairage ;
- jeton absent ou inconnu, règle de source non respectée : 401 en texte, sans `revoque`. L'agent garde son état et réessaie.

La même réponse vaut pour `GET /agent/v1/files/{id}` (§ 8) et `POST /agent/v1/sessions` (§ 11).

**Règle de source** : une connexion qui arrive **par le tunnel** doit venir de l'adresse de tunnel du boîtier qui porte le jeton ; sinon 401. Le hub n'utilise alors que l'adresse de la connexion, jamais `X-Forwarded-For`. Une connexion par l'URL publique n'est pas soumise à cette règle.

Un boîtier révoqué perd son pair WireGuard et sa connexion est fermée tout de suite.

Une seule connexion par boîtier : une nouvelle connexion du même boîtier **remplace** l'ancienne, que le hub ferme (« connexion remplacée »).

## 3. Trames

- **Texte** : un message de contrôle JSON, `agentproto.Message` :

  ```json
  { "type": "flux.ouvrir", "data": { … } }
  ```

  `data` est absent quand le message n'a pas de données.

- **Binaire** : un morceau de flux de terminal. 4 octets big-endian = numéro de canal, puis la charge (`agentproto.EncoderTrame` / `DecoderTrame`). Une trame de moins de 4 octets est une erreur.

Un message, texte ou binaire, fait **au plus 512 Kio**, dans les deux sens (limite de lecture du hub et de l'agent). Le hub découpe ses écritures de flux en trames d'au plus 32 Kio ; l'agent lit le port par blocs de 4 Kio.

## 4. Cycle

1. Le boîtier envoie `bonjour` **dans les 10 s** qui suivent l'ouverture ; sinon le hub ferme la connexion. Un premier message qui n'est pas `bonjour` ferme avec « bonjour attendu » ; une `version_proto` autre que 1, avec « version de protocole non prise en charge ».
2. Le hub répond `bienvenue`. Il appelle ensuite les crochets `SurConnexion` (hors de la boucle de lecture) ; c'est l'un d'eux, posé par `internal/reglages`, qui envoie les réglages courants (`reglages`). Rien ne garantit donc l'ordre de `reglages` par rapport aux premiers messages suivants.
3. Le boîtier envoie `etat` **toutes les 30 s**, et tout de suite quand son état change.
4. Le hub et le boîtier envoient chacun un **ping WebSocket toutes les 20 s**. Un ping du hub sans réponse en 10 s coupe la connexion ; un ping du boîtier sans réponse en 20 s la ferme (« ping sans réponse »).
5. Le hub ferme la connexion après **90 s sans aucun message** du boîtier (trois `etat` manqués). Chaque écriture du hub est bornée à 10 s : un boîtier qui ne lit plus est déconnecté.
6. Flux : le hub demande `flux.ouvrir` sur un canal qu'il choisit ; le boîtier répond `flux.ouvert` sur ce canal, ou `flux.ferme` avec une raison s'il refuse. Les données circulent ensuite en trames binaires sur ce canal, dans les deux sens. L'un ou l'autre ferme : le hub par `flux.fermer`, le boîtier par `flux.ferme`.

Après une coupure, le boîtier se reconnecte avec un repli de 1 s, doublé à chaque échec jusqu'à 30 s.

### Raisons de fin d'un flux

Côté hub (raison rendue par `Raison()` du flux ; « fermé par le hub » et « débordement » envoient aussi `flux.fermer` au boîtier) :

- « fermé par le hub » : fermeture demandée par le hub ;
- « débordement » : plus de 256 trames en attente de lecture sur le flux ;
- « envoi impossible » : `flux.ouvrir` n'a pas pu partir ;
- « boîtier déconnecté » : la connexion est tombée.

Côté boîtier (champ `raison` de `flux.ferme`) :

- refus : « canal déjà ouvert », « port inconnu », « port occupé », « adaptateur absent », « type de flux non servi » ; depuis le jalon 4, « cible refusée » (flux `tcp` vers autre chose que `127.0.0.1:22` ; depuis l'agent 0.7.0, vers une cible que `agentproto.CibleValide` n'admet pas, § 18), « trop de shells » (trois shells au plus à la fois), « shell indisponible » (le service `relais-shell` ne répond pas), « connexion refusée » (rien n'écoute sur la cible du flux `tcp`) ;
- fin : « adaptateur retiré » (adaptateur débranché en plein flux), « fin du flux » (fin de lecture), sinon le texte de l'erreur.

## 5. Messages

### Boîtier → hub

| `type` | `data` | Rôle |
|---|---|---|
| `bonjour` | `Bonjour` | premier message, avec l'état complet |
| `etat` | `Etat` | état complet, périodique ou sur changement |
| `flux.ouvert` | `FluxCanal` | flux accepté |
| `flux.ferme` | `FluxFerme` | flux refusé ou terminé côté boîtier |
| `reglages.ok` | `ReglagesOK` | réglages de cette version appliqués |
| `tunnel.ok` | `TunnelOK` | configuration de tunnel appliquée |
| `techniciens.ok` | `TechniciensOK` | liste de techniciens enregistrée |
| `technicien` | `ModeTechnicien` | entrée, sortie ou refus du mode technicien |
| `fichier.pret` | `FichierPret` | fichier téléchargé, vérifié, servi |
| `fichier.erreur` | `FichierErreur` | préparation d'un fichier impossible |
| `profils.ok` | `ProfilsOK` | liste de profils enregistrée |
| `profil.etat` | `ProfilEtat` | profil activé, en essai, revenu au précédent ou en échec |
| `profil.local` | `Profil` | profil modifié sur le boîtier |
| `cles_ssh.ok` | `ClesSSHOK` | liste de clés SSH enregistrée |
| `ssh.connexion` | `SSHConnexion` | connexion SSH au boîtier ouverte ou fermée |
| `outil.ligne` | `OutilLigne` | ligne de sortie d'un outil lancé par le hub |
| `outil.fin` | `OutilFin` | outil fini, ou demande refusée |
| `scripts.ok` | `ScriptsOK` | liste de scripts téléchargée et vérifiée (§ 14) |
| `execution.etat` | `ExecutionEtat` | étape d'une exécution |
| `execution.sortie` | `ExecutionSortie` | lignes de sortie, masquées |
| `execution.fin` | `ExecutionFin` | exécution finie, ou refusée |
| `execution.locale` | `ExecutionLocale` | exécution lancée sur le boîtier (file hors ligne) |
| `liste` | `Liste` | valeurs d'un champ `source: script` |
| `confiance.etat` | `ConfianceEtat` | clés de confiance, clé refusée (§ 15) |
| `maj.etat` | `MajEtat` | avancement d'une mise à jour de l'agent (§ 16) |
| `execution.donnees` | `ExecutionDonnees` | lignes structurées d'une exécution (§ 17) |
| `fichier.depose` | `FichierDepose` | fichier déposé en TFTP par un équipement (§ 17) |
| `operation.demarrer` | `OperationDemarrer` | le client lance une opération préparée (§ 17) |
| `erreur` | `Erreur` | erreur côté boîtier |

### Hub → boîtier

| `type` | `data` | Rôle |
|---|---|---|
| `bienvenue` | `Bienvenue` | réponse à `bonjour` |
| `flux.ouvrir` | `OuvrirFlux` | ouvrir un flux sur un canal |
| `flux.taille` | `FluxTaille` | taille du terminal |
| `flux.fermer` | `FluxCanal` | fermer un flux |
| `flux.break` | `FluxCanal` | envoyer un break série |
| `reglages` | `Reglages` | réglages globaux |
| `tunnel` | `Tunnel` | configuration du tunnel |
| `techniciens` | `Techniciens` | techniciens autorisés sur le boîtier |
| `fichier.preparer` | `FichierPreparer` | télécharger et servir un fichier |
| `profils` | `Profils` | profils réseau du boîtier et modèles de son site |
| `profil.activer` | `ProfilActiver` | activer un profil, avec retour à 90 s |
| `profil.confirmer` | `ProfilConfirmer` | confirmer un profil en essai |
| `cles_ssh` | `ClesSSH` | clés SSH admises sur le boîtier |
| `outil.lancer` | `OutilLancer` | lancer un outil du boîtier |
| `outil.arreter` | `OutilArreter` | arrêter un outil en cours |
| `scripts` | `Scripts` | scripts publiés vers ce boîtier (§ 14) |
| `execution.lancer` | `ExecutionLancer` | lancer un script |
| `execution.annuler` | `ExecutionAnnuler` | arrêter une exécution |
| `lister` | `Lister` | valeurs d'un champ `source: script` |
| `cle_publication` | `ClePublication` | clé de publication du hub, à chaque connexion (§ 15) |
| `maj.agent` | `MajAgent` | mettre à jour l'agent (§ 16) |
| `operation` | `Operation` | opération préparée, sans secret (§ 17) |
| `operation.annuler` | `OperationAnnuler` | retirer une opération préparée (§ 17) |

### Données

`Bonjour` :
```json
{ "version_proto": 1, "version_agent": "0.5.0", "nom_hote": "relais-04", "arch": "armhf", "etat": { … } }
```

`arch` (depuis l'agent 0.5.0) est l'architecture Debian du paquet de l'agent (`amd64`, `arm64`, `armhf` pour un binaire armv7) ; le hub l'enregistre à chaque connexion (`boitiers.arch`). Absente, celle annoncée à l'appairage reste.

`Etat` :
```json
{
  "ports": [
    { "id": "console1", "nom": "Console 1", "adaptateur": true, "repond": true, "vitesse": 9600, "serie": "FOC2741X0AB" }
  ],
  "reseau": {
    "profil": "Clinique Nord",
    "adresses": ["192.0.2.3/24"],
    "passerelle": "192.0.2.1",
    "voisin": { "nom": "SW-CLINIQUE", "port": "Gi1/0/12", "protocole": "CDP" }
  },
  "equipements": [
    {
      "serie": "FOC2741X0AB", "nom": "SW-CLINIQUE", "modele": "C9200L-24P", "version": "17.9.4",
      "adresse_gestion": "192.0.2.2", "source": "console",
      "connexions": ["console:console1", "ssh:192.0.2.2"]
    }
  ]
}
```

- `ports[].serie` : numéro de série de l'équipement branché sur ce port, vide si inconnu.
- `reseau.voisin` : `null` si aucun voisin CDP/LLDP.
- `equipements[].source` : `console`, `cdp`, `lldp` ou `scan`.
- `equipements[].connexions` : moyens de joindre l'équipement, `console:<port>` ou `ssh:<adresse>`.
- Un hub 0.7.0, qui ne tient aucun inventaire, ignore `equipements` et `ports[].serie` sans erreur (§ 18).
- `tunnel` (`EtatTunnel`, absent tant que le boîtier n'a pas de configuration) : `{ "actif": true, "handshake": 1796227200, "cause": "" }`. `handshake` est l'heure du dernier handshake (0 si aucun) ; `cause` dit pourquoi le tunnel n'est pas actif : `udp_bloque`, `noyau` (module WireGuard absent), `config`.
- `fichiers` (`FichierLocal`, absent si le cache est vide) : `[{ "id": 12, "nom": "c9200.bin", "taille": 1073741824, "sha512": "…", "jusqua": 1796234400 }]`, fichiers en cache, servis tant que `jusqua` n'est pas passé.

Champs ajoutés au jalon 3, tous facultatifs : un hub du jalon 2 les ignore, un hub du jalon 3 lit l'état d'un agent du jalon 2 sans eux.

- `ports[].vitesse_auto` : `true` si `vitesse` a été détectée sur la console plutôt qu'imposée ; absent sinon.
- `reseau.voisins` : tous les voisins CDP/LLDP vus sur eth0. `reseau.voisin` reste rempli avec le premier. Un voisin peut porter `adresse` (adresse de gestion annoncée), `modele`, `capacites` (`"bridge,router"`) et `vu` (heure de la dernière annonce).
- `reseau.interfaces` (`InterfaceReseau`) : interfaces du boîtier hors boucle locale, `[{ "nom": "eth0", "type": "ethernet", "etat": "up", "adresses": ["192.0.2.3/24"] }]`. `type` vaut `ethernet`, `wifi`, `vlan`, `wireguard`, `bridge` ou `autre` ; `etat` vaut `up` (active, lien présent) ou `down`. L'éditeur de profils du hub propose les interfaces `ethernet`.
- `profil` (`ProfilEtat`, § 9) : profil réseau actif ou en essai.
- `wifi` (`EtatWifi`) : `{ "ssid": "Relais-07", "source": "hub", "clients": 2, "actif": true }`. `source` vaut `local` avant le rattachement (Wi‑Fi d'`install.sh`), `hub` ensuite. `desactive` (facultatif, absent si faux) vaut `true` quand les réglages du hub coupent le Wi‑Fi de gestion : `actif` est alors faux, `ssid` reste celui du réglage.
- `reglages` (`EtatReglages`) : `{ "version": 7, "applique": true, "erreur": "" }`. Dit si les réglages de cette version sont appliqués au système (pare-feu, SSH, fuseau, NTP, Wi‑Fi). `reglages.ok` ne fait qu'accuser leur réception.

Champ ajouté à l'agent 0.7.0, facultatif : un hub 0.6.1 l'ignore, un hub 0.7.0 lit l'état d'un agent 0.6.1 sans lui (§ 18).

- `ports[].hostname` : nom d'hôte lu sur l'invite de l'équipement branché (`sw-acces-01` pour `sw-acces-01>`), absent tant qu'aucun nom n'a été lu.

`Bienvenue` : `{ "boitier_id": 4, "nom": "Relais-04", "heure": 1796227200 }`

`OuvrirFlux` : `{ "canal": 3, "type": "console", "port": "console1", "cols": 120, "lignes": 32 }` — `type` vaut `console`, `shell` ou `tcp` (jalon 4, § 12) ; `cible` (absent hors `tcp`) vaut `127.0.0.1:22`, ou depuis l'agent 0.7.0 l'adresse d'un équipement (§ 18). Un agent antérieur refuse `shell` et `tcp` avec « type de flux non servi ».

`FluxTaille` : `{ "canal": 3, "cols": 132, "lignes": 40 }`

`FluxCanal` : `{ "canal": 3 }`

`FluxFerme` : `{ "canal": 3, "raison": "port inconnu" }`

`Reglages` :
```json
{
  "version": 7,
  "wifi_nom": "Relais",
  "wifi_mot_de_passe": "…",
  "ssh_mot_de_passe": false,
  "web_reseau_client": "technicien",
  "maj_agent": "auto",
  "fuseau": "Europe/Paris",
  "ntp": "pool.ntp.org",
  "dns_secours": ["1.1.1.1", "9.9.9.9"],
  "wifi_desactive": true
}
```

`wifi_desactive` est facultatif : absent ou faux, le Wi‑Fi de gestion est activé (un hub antérieur ne l'envoie pas). Le hub le calcule pour chaque boîtier : la surcharge du boîtier (`boitiers.wifi_gestion`) si elle existe, sinon le réglage global. Les réglages partent donc boîtier par boîtier, avec la même `version` pour tous ; changer la surcharge d'un boîtier passe aussi à la version suivante. Vrai, l'agent ne monte pas `relais-wifi`, la passe en `autoconnect no`, la descend sans la supprimer et éteint la radio si aucune autre connexion Wi‑Fi n'est active. Un boîtier non rattaché (révoqué) l'ignore et garde son Wi‑Fi d'installation.

Le champ `pin_technicien` a disparu : chaque technicien a son PIN (message `techniciens`). Un agent ancien qui le lit le trouve vide.

`ReglagesOK` : `{ "version": 7 }`. Depuis le jalon 3, il accuse la réception et l'enregistrement des réglages. Le boîtier les applique ensuite par son aide root : le résultat est dans `etat.reglages`.

`Erreur` : `{ "ref": "flux.ouvrir", "message": "…" }`

## 6. Tunnel

`Tunnel`, envoyé par le hub à la connexion quand le boîtier n'a pas la configuration courante, et à chaque renumérotation :

```json
{
  "version": 3,
  "ip": "10.77.0.4",
  "reseau": "10.77.0.0/24",
  "wireguard": { "cle_publique": "…", "point_acces": "hub.example.test", "port": 51820, "ips_autorisees": ["10.77.0.1/32"] },
  "url_agent": "http://10.77.0.1:8444/agent/v1",
  "url_secours": "https://relais.example.com/agent/v1"
}
```

Le boîtier configure son interface WireGuard, répond `tunnel.ok` (`{ "version": 3, "ip": "10.77.0.4" }`), puis se reconnecte par `url_agent`. Changer d'adresse coupe la connexion : l'accusé peut se perdre. Le boîtier le renvoie donc une fois sur la connexion suivante, après `bienvenue` ; le hub ignore un accusé de version déjà notée. Pendant une renumérotation, la connexion qui arrive de la nouvelle adresse valide la bascule. Si le tunnel ne monte pas, le boîtier se connecte par `url_secours` et réessaie le tunnel toutes les 5 min ; `etat.tunnel.cause` en donne la raison.

## 7. Techniciens

`Techniciens`, envoyé par le hub à la connexion et quand la liste change (au plus une minute après le changement) :

```json
{
  "version": 2,
  "liste": [
    {
      "utilisateur_id": 7, "identifiant": "jdupont", "nom": "Jeanne Dupont",
      "kdf": { "algo": "argon2id", "sel": "<16 octets, base64>", "m": 19456, "t": 2, "p": 1 },
      "empreinte": "<32 octets, base64>"
    }
  ]
}
```

La liste contient les seuls utilisateurs actifs qui ont accès au site du boîtier et un PIN défini ; elle remplace la précédente. Le boîtier répond `techniciens.ok` (`{ "version": 2 }`).

**Empreinte propre au boîtier** (agent 1.0.0 et suivants, `agentproto.VersionAgentPINBoitier` ; une préversion `1.0.0~rc` la précède). Le hub ajoute `"enveloppe": true` et `"cle": "<32 octets, base64>"`, clé propre au boîtier (colonne `boitiers.cle_pin`, scellée par la clé maîtresse, tirée au premier envoi) ; chaque `empreinte` vaut alors HMAC-SHA256(clé, empreinte argon2) (`pin.Envelopper`). L'agent garde la clé dans `pin_cle.bin` (0600), à part, et écrit `techniciens.json` avec `enveloppe` mais sans `cle` ; sans `pin_cle.bin`, aucun PIN n'est accepté. Un agent plus ancien reçoit l'empreinte argon2 commune, sans ces champs (une version illisible compte comme récente, comme pour les autres seuils). La version vient de `bonjour`, enregistrée avant l'envoi de la liste ; l'empreinte de la liste change avec la clé, donc un agent mis à jour reçoit la liste enveloppée à sa reconnexion.

Sur le boîtier, le technicien donne son identifiant puis son PIN ; l'agent calcule l'empreinte avec le `kdf` de cet identifiant (`internal/pin`), l'enveloppe par sa clé si la liste l'est, et la compare en temps constant. Un identifiant inconnu coûte un calcul factice et reçoit le même refus qu'un mauvais PIN.

`ModeTechnicien`, envoyé par le boîtier (gardé en file locale tant que le hub est injoignable) :

```json
{ "utilisateur_id": 7, "identifiant": "jdupont", "nom": "Jeanne Dupont", "action": "entree", "origine": "ssh", "quand": 1796227200 }
```

`action` vaut `entree`, `sortie` ou `refus` ; `identifiant` est celui saisi ; `utilisateur_id` vaut 0 s'il est inconnu ; `origine` vaut `local`, `ssh` ou `web`. Le PIN saisi n'est jamais transmis.

## 8. Fichiers

`FichierPreparer`, envoyé par le hub :

```json
{ "id": 12, "nom": "c9200.bin", "taille": 1073741824, "sha512": "…", "md5": "…", "jusqua": 1796234400 }
```

Le boîtier télécharge le fichier :

```
GET <base de url_agent>/files/{id}        (soit /agent/v1/files/12)
Authorization: Bearer <jeton_agent>
```

Corps en clair (dans le tunnel, ou en HTTPS par l'URL de secours). Jeton refusé : 401, avec `{"erreur":"revoque"}` pour un boîtier révoqué (§ 2). Le hub ne sert un fichier qu'à un boîtier pour lequel une préparation existe. Le boîtier vérifie SHA-512 et MD5 avant de servir quoi que ce soit, puis répond `fichier.pret` (`{ "id": 12, "nom": "c9200.bin" }`) ou `fichier.erreur` (`{ "id": 12, "raison": "empreinte" }` ; raisons : `place insuffisante`, `empreinte`, `telechargement`…).

Le fichier est servi à l'équipement en TFTP (port 69) et en HTTP lecture seule (port 8069) jusqu'à `jusqua` ; ensuite il reste en cache sans être servi. Les fichiers en cache sont listés dans `etat.fichiers`.

## 9. Profils réseau

`Profils`, envoyé par le hub à la connexion quand le boîtier n'a pas la version courante, et à chaque changement. La liste contient les profils du boîtier et les modèles de son site, et remplace la précédente :

```json
{
  "version": 4,
  "prevu": "Clinique Nord",
  "liste": [
    {
      "nom": "Clinique Nord", "version": 2,
      "interfaces": [ { "nom": "eth0", "mode": "fixe", "adresses": ["192.0.2.3/24", "198.51.100.3/24"], "mtu": 1500, "vitesse": 0, "duplex": "" } ],
      "vlans": [ { "id": 20, "parent": "eth0", "mode": "fixe", "adresses": ["203.0.113.5/28"], "mtu": 0 } ],
      "routes": [ { "reseau": "198.51.100.0/24", "via": "192.0.2.254", "interface": "eth0" } ],
      "passerelle": { "adresse": "192.0.2.1", "interface": "eth0" },
      "dns": ["192.0.2.53"]
    }
  ]
}
```

- `mode` vaut `dhcp`, `fixe` ou `aucun`. Avec `fixe`, `adresses` est une liste de CIDR, la première est l'adresse principale.
- `mtu` vaut 0 pour la valeur par défaut. `vitesse` vaut 0 (auto), 10, 100 ou 1000. `duplex` vaut `""` (auto), `half` ou `full`.
- `passerelle` est absente pour un profil sans passerelle.
- `prevu` est le profil à activer au premier démarrage sans lien au hub (`""` si aucun).

Le boîtier traduit chaque profil en connexions NetworkManager préfixées `relais-` : une par interface et une par VLAN. Il répond `profils.ok` (`{ "version": 4 }`).

`ProfilActiver`, envoyé par le hub (ou demandé sur le boîtier) :

```json
{ "nom": "Clinique Nord", "confirmation": "hub", "demande": 1796227200 }
```

Le boîtier mémorise le profil actif, active le nouveau et l'essaie pendant 90 s. Si, dans ce délai, il n'y a ni lien ni passerelle joignable, il réactive le précédent. Un profil sans passerelle n'a besoin que du lien. Avec `confirmation` à `hub`, le profil est confirmé quand le lien au hub revient **après** `demande`, par le nouveau profil. Avec `locale`, il faut confirmer sur le boîtier, ou envoyer `profil.confirmer` (`{ "nom": "Clinique Nord", "demande": 1796227200 }`), qui ne vaut que pour cette demande. Au démarrage, un essai interrompu par une coupure de courant compte comme un échec.

`ProfilEtat`, envoyé par le boîtier à chaque changement et repris dans `etat.profil` :

```json
{ "nom": "Clinique Nord", "etat": "retour", "raison": "passerelle injoignable", "depuis": 1796227290, "precedent": "DHCP" }
```

`etat` vaut `actif`, `essai`, `retour` (revenu au précédent ; le hub publie l'événement `boitier.profil_retour`) ou `echec`.

`profil.local` porte un `Profil` modifié ou créé sur le boîtier. `version` est celle du profil remplacé, 0 pour un nouveau profil. Le hub en fait un profil **du boîtier**, en nouvelle version. Si le même profil a aussi changé sur le hub pendant une coupure, la version du boîtier l'emporte pour ce boîtier, et le hub l'inscrit au journal. Un boîtier ne modifie jamais les modèles du site : un modèle modifié sur le boîtier devient un profil du boîtier.

## 10. Clés SSH

`ClesSSH`, envoyé par le hub à la connexion et quand la liste change (au plus une minute après le changement) :

```json
{
  "version": 3,
  "cles": [
    { "utilisateur_id": 7, "identifiant": "jdupont", "nom": "Jeanne Dupont", "ligne": "ssh-ed25519 AAAA…", "empreinte": "SHA256:…" }
  ]
}
```

La liste contient les clés des utilisateurs actifs qui voient le site du boîtier, et remplace la précédente. `ligne` est le type et la clé, sans options ni commentaire. Le boîtier ignore toute ligne mal formée. Il répond `cles_ssh.ok` (`{ "version": 3 }`). Hors ligne, les dernières clés reçues restent valables.

`SSHConnexion`, envoyé par le boîtier. Il reste en file locale tant que le hub est injoignable :

```json
{ "utilisateur_id": 7, "empreinte": "SHA256:…", "origine": "192.0.2.40", "action": "entree", "quand": 1796227200 }
```

`action` vaut `entree` ou `sortie`. `origine` est l'adresse source. `utilisateur_id` vaut 0 et `empreinte` est vide : le boîtier ne sait pas, de façon vérifiable, quelle clé sshd a acceptée. Tous les techniciens entrent sous le compte `tech`, le fichier `SSH_USER_AUTH` lui appartient, et `tech` est root par `sudo` : il peut falsifier tout ce que le boîtier noterait. Sur la socket locale, l'appelant est donc toujours l'identité anonyme `tech (SSH)` ; la requête ne porte plus de champ `cle` (ignoré s'il est envoyé), et l'utilisateur et l'empreinte annoncés dans `connexion_ssh` sont écrasés. Seul le mode technicien (identifiant puis PIN) donne une identité nommée. Le hub journalise la connexion et publie l'événement `boitier.ssh` au nom du compte `tech`.

## 11. Sessions locales

Une session de console ouverte sur le boîtier, depuis la page web locale, est enregistrée en asciicast v2. Le boîtier la dépose au hub quand le lien est là :

```
POST <base de url_agent>/sessions        (soit /agent/v1/sessions)
Authorization: Bearer <jeton_agent>
Content-Type: multipart/form-data
```

Le corps a deux parties : `meta` (`SessionLocale`, JSON) et `cast` (l'enregistrement).

```json
{ "port": "console1", "utilisateur_id": 7, "identifiant": "jdupont", "debut": 1796227200, "fin": 1796227800, "octets": 4096 }
```

Le hub chiffre l'enregistrement et l'ajoute aux sessions du boîtier, avec l'origine `boitier` et l'identifiant du technicien. Il répond 201. Le boîtier ne retire sa copie qu'après ce 201.

Jeton refusé : 401, mêmes règles que la connexion (§ 2). Un boîtier révoqué reçoit `{"erreur":"revoque"}` ; un jeton absent ou inconnu, ou une règle de source non respectée, un 401 en texte.

## 12. Shell et rebond SSH

Deux types de flux s'ajoutent à `console` au jalon 4. Ils passent par le lien agent, donc par le tunnel ou par le WebSocket de secours.

- **`shell`** : pseudo-terminal sous le compte `relais-shell`, qui ne lit pas l'état de l'agent (depuis l'agent 0.4.0 ; l'agent se connecte au socket `/run/relais-shell/shell.sock` de `relais-shell.socket` et n'ouvre jamais de shell lui-même, refus « shell indisponible » si ce service ne répond pas), sans `sudo`, dossier de départ `/var/lib/relais-shell`, environnement reconstruit (`HOME`, `USER`, `PATH`, `TERM=xterm-256color`, `LANG`) : aucune variable du service ni jeton. `port` est vide ; `cols` et `lignes` donnent la taille initiale, `flux.taille` la change ; `flux.break` est ignoré. La fin du processus ferme le flux (`flux.ferme`, « fin du flux »). Trois shells au plus à la fois : au-delà, refus « trop de shells ».

  ```json
  { "canal": 8, "type": "shell", "port": "", "cols": 120, "lignes": 32 }
  ```

- **`tcp`** : connexion TCP du boîtier vers `cible`, qui ne peut être que `127.0.0.1:22` (le `sshd` du boîtier) ; toute autre cible est refusée (« cible refusée »). Depuis l'agent 0.7.0, `cible` peut aussi être l'adresse d'un équipement, pour le terminal SSH du hub (§ 18). Délai d'ouverture : 5 s. Les trames binaires portent les octets de la connexion, sans autre encodage ; `flux.taille` et `flux.break` sont ignorés. Le hub n'ouvre un flux `tcp` vers `127.0.0.1:22` que pour un rebond SSH authentifié par une clé de profil et autorisé sur le site du boîtier ; le chiffrement SSH va de bout en bout du poste au boîtier. Vers un équipement, voir § 18.

  ```json
  { "canal": 9, "type": "tcp", "port": "", "cols": 0, "lignes": 0, "cible": "127.0.0.1:22" }
  ```

- **`web`** (agent 1.1.0) : écran d'un Chromium du boîtier ouvert sur `cible`, l'adresse d'une page d'équipement sous forme canonique (`http://192.0.2.10/`, `https://10.0.0.1:8443/x` : `http` ou `https`, adresse littérale privée, sans identifiants, aucun nom résolu), hors adresses du boîtier et réseaux de ses tunnels (« cible refusée »). `cols` et `lignes` donnent la taille de l'écran en pixels (640×480 à 1920×1200, 1280×800 par défaut). L'agent se connecte au socket `/run/relais-web/web.sock` de `relais-web.socket` ; `relais-web@.service` lance sous le compte `relais-web`, qui ne lit pas l'état de l'agent, un serveur X virtuel (RFB sur un socket Unix, sans écoute TCP) et Chromium en plein écran sur un profil neuf dans le `/tmp` privé de l'instance, jeté à la fin. Toutes les requêtes du navigateur passent par un filtre local qui ne relaie que vers une adresse littérale privée, hors boîtier et tunnels. Les trames binaires portent le flux RFB tel quel ; `flux.taille` et `flux.break` sont ignorés. Un écran à la fois : au-delà, « écran web occupé ». Autres refus : « navigateur absent », « écran virtuel absent », « écran web indisponible ».

  ```json
  { "canal": 10, "type": "web", "port": "", "cols": 1280, "lignes": 800, "cible": "https://192.0.2.10/" }
  ```

Pas de demi-fermeture dans la version 1 : la fin de lecture d'un côté ferme tout le flux (`flux.ferme` par le boîtier, `flux.fermer` par le hub). Une trame binaire de charge vide ne signifie rien et est ignorée.

## 13. Outils lancés depuis le hub

Le hub pilote les outils du boîtier (capture, scan, ping, traceroute, DNS) par messages ; le boîtier applique les mêmes validations et limites que pour un outil lancé sur place (une capture et un scan à la fois, cibles dans ses réseaux, /22 au plus, 10 % de place libre).

`OutilLancer` (hub → boîtier). `id` est choisi par le hub et repris dans tous les messages de l'outil :

```json
{ "id": "o-7f3a", "type": "ping", "params": { "cible": "192.0.2.1", "nombre": "4" }, "utilisateur_id": 7 }
```

`type` et `params` :

| `type` | `params` |
|---|---|
| `capture` | `interface`, `filtre` (BPF, facultatif), `duree` (secondes, 900 au plus), `taille_max` (octets, 200 Mio au plus) |
| `scan` | `profil` (`decouverte`, `ports-courants`, `ssh-telnet`), `cible` (IP ou CIDR) |
| `ping` | `cible`, `nombre` (20 au plus) |
| `traceroute` | `cible` |
| `dns` | `nom`, `serveur` (facultatif) |

`OutilArreter` (hub → boîtier) : `{ "id": "o-7f3a" }`. Un identifiant inconnu est ignoré.

`OutilLigne` (boîtier → hub), au fil de l'eau, 50 lignes par seconde au plus (regroupées au-delà, séparées par `\n`) :

```json
{ "id": "o-7f3a", "ligne": "64 bytes from 192.0.2.1: icmp_seq=1 ttl=64 time=0.41 ms" }
```

`OutilFin` (boîtier → hub), une seule fois par outil :

```json
{
  "id": "o-7f3a",
  "resultat": {
    "type": "scan", "debut": 1796227200, "fin": 1796227260,
    "hotes": [{ "ip": "192.0.2.2", "mac": "00:11:22:33:44:55", "fabricant": "Cisco", "nom": "sw1", "ports": [22, 443], "banniere": "SSH-2.0-Cisco-1.25" }]
  }
}
```

- Demande refusée avant tout lancement (validation, outil déjà en cours, place) : `resultat` absent, `erreur` porte la raison.
- Outil lancé puis en échec : `resultat.erreur`.
- `resultat.lignes` : les 200 dernières lignes au plus (le message reste sous 512 Kio) ; le reste est passé en `outil.ligne`.
- `capture` vaut `true` quand le fichier a été déposé (ci-dessous) **avant** ce message.
- Lien au hub coupé : `outil.fin` attend sa reprise (30 min au plus) ; les `outil.ligne` perdus entre-temps ne sont pas renvoyés, `resultat.lignes` en tient lieu.

### Dépôt d'une capture

```
POST <base de url_agent>/captures?outil=<id>      (soit /agent/v1/captures)
Authorization: Bearer <jeton_agent>
X-Relais-SHA256: <empreinte SHA-256 du corps, hexadécimal>
Content-Type: application/vnd.tcpdump.pcap
```

Le corps est le fichier pcapng, 200 Mio au plus. Le hub vérifie l'empreinte, chiffre la capture et la rattache à l'exécution `outil` du boîtier. Réponses : 201 gardée ; 201 aussi pour une capture déjà reçue avec la même empreinte (reprise) ; 400 empreinte fausse ou absente, rien n'est gardé ; 404 outil inconnu de ce boîtier ; 409 une autre capture (autre empreinte) est déjà gardée pour cet outil ; 413 trop grosse ; 401 jeton refusé (mêmes règles qu'au § 11). Le boîtier recommence un dépôt interrompu, hub injoignable ou réponse 5xx (repli de 1 s doublé jusqu'à 30 s, 20 min au plus) ; il ne recommence jamais après 400, 401, 404, 409 ou 413, et `capture` vaut alors `false`. Après le 201, sa copie est marquée `.envoye` (jamais supprimée) et n'est plus listée sur le boîtier ; ailleurs, elle reste en place.

## 14. Scripts et exécutions

Depuis l'agent 0.5.0 (`agentproto.VersionAgentScripts`) ; un agent plus ancien ignore ces messages sans répondre, et le hub ne lui propose ni scripts ni mise à jour (`agentproto.AgentSansScripts`). Le contrat du script lui-même (variables, socket, aide, codes de retour) est dans [`fr/scripts.md`](fr/scripts.md).

### Charges signées

Ed25519 pur ; signature et clé publique en base64 standard ; empreintes SHA-256 en hexadécimal minuscule. Une signature par version de script, par version et architecture de l'agent.

```
relais-script-v1\n<slug>\n<version>\n<sha256 de l'archive zip>\n
relais-agent-v1\n<version>\n<arch>\n<sha256 du .deb>\n
relais-cle-v1\n<id>\n<clé publique base64>\n
```

L'identifiant d'une clé est les 16 premiers caractères hexadécimaux du SHA-256 de la clé publique brute (32 octets).

### Liste des scripts

`Scripts` (hub → boîtier), versionnée comme les réglages, renvoyée à la connexion et à chaque publication ou retrait qui touche le boîtier :

```json
{ "version": 4, "liste": [
  { "slug": "diagnostic", "version": "1.2.0", "sha256": "…", "signature": "…", "cle_id": "0123456789abcdef", "public": "client", "taille": 4096 } ] }
```

Le boîtier télécharge chaque archive absente (`GET /agent/v1/scripts/{slug}/{version}`, jeton d'agent ; 404 pour un script non signé ou inconnu), vérifie l'empreinte et la signature avec ses clés de confiance (§ 15), l'extrait dans son magasin, puis répond `ScriptsOK` : `{ "version": 4, "refuses": ["slug@version"] }` (`refuses` omis s'il est vide). Un script absent de la liste n'est plus présent ni visible sur le boîtier ; son archive est gardée, jamais supprimée.

### Exécution

`ExecutionLancer` (hub → boîtier). `id` est choisi par le hub (`^[a-z0-9][a-z0-9-]{0,62}$`, `agentproto.IDExecutionValide` : il nomme l'unité `relais-script@<id>.service`) :

```json
{ "id": "x-7f3a", "script": { "slug": "recuperer-config", "version": "1.0.0", "sha256": "…", "signature": "…", "cle_id": "…", "public": "client", "taille": 2048 },
  "local": false, "params": { "enregistrer": "true" }, "secrets": { "RELAIS_ACCES_USER": "…", "RELAIS_ACCES_PASS": "…" },
  "connexion": "console:console1", "destination": "site", "utilisateur_id": 7, "origine": "hub" }
```

- Un script signé non publié sur ce boîtier est téléchargé à la demande ; `local: true` désigne un script déposé sur le boîtier (`signature` vide).
- `params` : valeurs des paramètres sans secret, clés = `id` du manifeste. `secrets` : valeurs sensibles, clés = noms de variables d'environnement (`RELAIS_PARAM_<ID>` pour un `mot_de_passe`, `RELAIS_<ID>_USER|PASS|ENABLE|CLE_SSH|SNMP` pour un `identifiant`) ; gardées en mémoire seulement, jamais écrites ni journalisées, effacées à la fin.
- `connexion` : `console:<port>`, `ssh:<adresse>`, `telnet:<adresse>` ou vide.
- `destination` : où ranger les fichiers déposés par `relais_deposer` (ci-dessous).
- `origine` : `hub`, `web` (page locale), `ssh` (menu), ou `client` (opération préparée lancée par le client, § 17).

`ExecutionAnnuler` (hub → boîtier) : `{ "id": "x-7f3a" }` ; SIGTERM au groupe du script, SIGKILL 10 s après. Un identifiant inconnu est ignoré.

`ExecutionEtat` (boîtier → hub), une ligne `@etape N ok|ko message` du script ; `statut` vaut `encours`, `ok` ou `ko` :

```json
{ "id": "x-7f3a", "etape": 2, "statut": "ok", "message": "config lue" }
```

`ExecutionSortie` (boîtier → hub) : `{ "id": "x-7f3a", "lignes": ["…"] }`, déjà masquées (toute valeur de `secrets`, et ses formes échappées courantes, devient `●●●●`, y compris coupée entre deux lectures), regroupées comme `outil.ligne`.

`ExecutionFin` (boîtier → hub), une seule fois :

```json
{ "id": "x-7f3a", "code": 0, "derniere_erreur": "", "debut": 1796227200, "fin": 1796227260 }
```

`code` est celui du script (0 : réussite), ou un code de l'agent : `-1` annulée, `-2` `duree_max` dépassée, `-3` lancement impossible (script absent ou refusé, signature, connexion déjà occupée, mode client, exécution `client` sans opération démarrée qui lui corresponde, § 17), `-4` agent arrêté pendant l'exécution. `derniere_erreur` est la dernière ligne de la sortie d'erreur, masquée.

`ExecutionLocale` (boîtier → hub) remonte une exécution lancée sur le boîtier (page web, menu), par la file du boîtier, donc aussi après une période hors ligne : `id` tiré par le boîtier (`l-…`), `slug`, `version`, `local`, `utilisateur_id` et `technicien` (identifiant saisi), `origine`, `params` (sans secret), `connexion`, `destination`, `etapes`, `lignes` (les 200 dernières, masquées), `debut`, `fin`, `code`, `derniere_erreur`.

`Lister` (hub → boîtier) : `{ "id": "v-1", "script": "vlan-trunk", "version": "1.0.0", "champ": "vlan" }` exécute `run.sh --lister vlan` sous `relais-script`, 10 s au plus ; `Liste` (boîtier → hub) : `{ "id": "v-1", "valeurs": [ … ], "erreur": "" }`, une valeur JSON par ligne écrite par le script.

### Dépôt d'un fichier produit par un script

`relais_deposer` ([`fr/scripts.md`](fr/scripts.md)) envoie un fichier de l'exécution au hub :

```
POST <base de url_agent>/depots      (soit /agent/v1/depots)
Authorization: Bearer <jeton_agent>
X-Relais-Execution: <id de l'exécution>
X-Relais-Nom: <nom du fichier, UTF-8 encodé par url.PathEscape>
X-Relais-Destination: <destination>
X-Relais-SHA256: <empreinte SHA-256 du corps>
```

64 Mio au plus (`agentproto.TailleMaxDepot`). Le hub vérifie l'empreinte, garde le fichier chiffré, rattaché à l'exécution (table `depots`), puis en range une copie selon la destination (« Ranger le résultat dans ») :

| Destination | Rangement |
|---|---|
| `""` | aucun : le fichier reste attaché à l'exécution seulement |
| `site` | racine du dossier du site du boîtier, Site › Fichiers (créée au besoin) |
| `bibliotheque` | dossier par défaut de la bibliothèque |
| `dossier:<id>` | ce dossier, de la bibliothèque ou du site du boîtier |

Les droits sont vérifiés au dépôt, avec ceux de l'utilisateur qui a lancé l'exécution : un dossier d'un autre site, ou un dossier inconnu, ne reçoit rien (`erreur_rangement`), le fichier reste attaché à l'exécution. Le choix proposé par défaut au lancement est le dossier du site s'il existe, sinon la bibliothèque. Réponses : 201 gardé (ou déjà reçu avec la même empreinte) ; 400 empreinte, nom ou destination invalides ; 404 exécution inconnue de ce boîtier ; 409 un autre fichier de ce nom est déjà gardé pour cette exécution ; 413 trop gros ; 401 jeton refusé. Hors ligne, le boîtier garde le fichier et le dépose à la reprise, comme une capture.

### Dossiers par site

Les dossiers d'un site sont des dossiers de la bibliothèque (table `dossiers`) marqués de son `site_id`, à tous les niveaux de l'arbre ; la racine d'un site est son unique dossier sans parent, au nom vide (le nom affiché est celui du site). Depuis la 0.7.0, ils ne se voient que depuis la fiche du site (onglet Fichiers), plus dans la Bibliothèque, avec les droits du site : un technicien ne voit, ne lit et ne remplit que les dossiers de ses sites. Un dossier ne passe jamais d'un arbre à l'autre, et un fichier d'un site ne part que vers un boîtier de ce site. Un dossier marqué `sensible` (le dossier « Configurations » d'un site) n'est lu, envoyé, rempli ou déplacé que sous élévation, chaque accès journalisé.

## 15. Confiance

`ClePublication` (hub → boîtier), à chaque connexion :

```json
{ "id": "fedcba9876543210", "publique": "…", "signature_rotation": "…", "signee_par": "0123456789abcdef" }
```

Le boîtier garde ses clés de confiance dans `confiance.json` (état de l'agent). Sans aucune clé, la première reçue après le rattachement est acceptée. Ensuite, une clé nouvelle n'est acceptée que si `signature_rotation` signe la charge `relais-cle-v1` de (`id`, `publique`) avec `signee_par`, clé déjà de confiance, ou si un technicien l'accepte sur le boîtier (page web ou menu, empreinte affichée : `SHA256:` suivi du SHA-256 de la clé brute en base64 sans remplissage, comme `ssh-keygen -l` ; l'`id` de la clé est aussi accepté). Sinon elle est refusée et mise en attente : `ConfianceEtat` `{ "cles": ["0123456789abcdef"], "refusee": "fedcba9876543210" }`, et le hub publie `cle.non_reconnue`. Un boîtier n'accepte aucun script ni paquet signé par une clé hors de `confiance.json`.

## 16. Mise à jour de l'agent

`MajAgent` (hub → boîtier) :

```json
{ "id": 9, "version": "0.5.1", "arch": "arm64", "sha256": "…", "signature": "…", "cle_id": "0123456789abcdef", "taille": 9000000 }
```

Le boîtier télécharge le paquet (`GET /agent/v1/updates/{id}`, jeton d'agent ; 404 pour une version qui ne lui est pas destinée), vérifie l'empreinte et la signature (charge `relais-agent-v1`), le dépose dans `maj/` (état de l'agent) et écrit la demande `maj/demande`. `relais-maj.path` lance alors `relais-agent maj appliquer` en root (`relais-maj.service`) : refus d'une version inférieure ou égale à celle qui tourne, revérification avec la copie root des clés de confiance (`/var/lib/relais-maj`, voir [`signature.md`](signature.md)), paquet courant gardé dans `maj/paquets/` (jamais supprimé ; pris dans le cache APT, sinon téléchargé du dépôt APT et authentifié par son index signé, `InRelease` vérifié avec la clé figée dans le binaire, puis `Packages` ; `RELAIS_AGENT_APT_URL` et `RELAIS_AGENT_APT_KEY_FILE` dans l'environnement de `relais-maj.service` pour un dépôt auto-hébergé), `dpkg -i`, attente de `/run/relais/sain` écrit par la nouvelle version (120 s), sinon réinstallation du paquet précédent. Le résultat est écrit dans `maj/etat.json`, relu par l'agent qui envoie `MajEtat` :

```json
{ "id": 9, "etat": "retour", "version": "0.5.0", "raison": "pas sain en 120 s" }
```

`etat` : `telecharge`, `applique`, `ok`, `retour` (revenu à la version précédente) ou `erreur` ; `version` est celle qui tourne après l'étape. Le hub publie `maj_agent.echec` sur `retour` et `erreur`.

## 17. Lignes structurées, dépôts TFTP et opérations préparées

Depuis l'agent 0.6.0 (`agentproto.VersionAgentOperations`) ; un agent plus ancien ignore `operation` sans répondre et laisse les lignes structurées dans la sortie brute. Le hub refuse alors de préparer une opération (409, « agent à mettre à jour en 0.6.0 »), clôt en refus définitif celles déjà préparées quand le boîtier se connecte, et, jusqu'en 0.6.1, ne lançait vers lui aucune relecture d'équipement (`agentproto.AgentSansOperations`). Le hub 0.7.0 ne lance plus aucune relecture de lui-même.

### Lignes structurées

`ExecutionDonnees` (boîtier → hub) porte les lignes structurées d'une exécution (`@equipement`, `@interface`, `@vlan`, `@voisin`, `@stockage`, `@fichier`, `@alerte` ; grammaire dans [`scripts.md`](scripts.md)), retirées de sa sortie lisible et masquées comme elle :

```json
{ "id": "h-0a1b", "partie": 1, "derniere": true, "ignorees": 1,
  "lignes": [ { "type": "equipement", "champs": { "serie": "FOC1234X567", "modele": "WS-C2960X-24PS-L" } },
              { "type": "vlan", "champs": { "id": "10", "nom": "Voix" } } ] }
```

- Envoyé à la fin de l'exécution, par la file du boîtier (donc aussi après une période hors ligne), **avant** `execution.fin` (exécution du hub) ou `execution.locale` (exécution locale) : le hub a les données quand il apprend la fin.
- Découpé en parties, numérotées à partir de 1 et envoyées dans l'ordre. Une partie se ferme avant qu'une ligne la fasse passer au-delà de 192 Kio de JSON de lignes (`agentproto.DonneesOctetsMax`, sous la taille maximale d'un message reçu par le hub) ; une ligne seule tient toujours dans sa partie (une valeur fait 1 Kio au plus). `derniere` marque la dernière, qui porte `ignorees` (lignes mal formées, ou au-delà de 10 000). Une exécution sans aucune ligne structurée, ni bien ni mal formée, n'envoie rien ; une exécution dont toutes les lignes sont ignorées envoie une seule partie, `lignes` vide.
- Le hub 0.7.0 n'écrit rien en base : `@interface` et `@vlan` d'une lecture lancée par « Lire » sont gardées en mémoire pour le formulaire de lancement, `@alerte` publie `equipement.non_revenu`, `@equipement`, `@voisin`, `@stockage` et `@fichier` sont ignorées sans erreur. Un message de plus de 10 000 lignes est écarté.
- Les valeurs viennent du script, donc de l'équipement : le hub les revalide et les échappe. Elles ne déclarent jamais une connexion (voir [`scripts.md`](scripts.md), « Où part un identifiant du coffre »).

### Dépôts TFTP remontés

Un fichier écrit par un équipement dans les dépôts TFTP du boîtier (§ 8) est annoncé par `FichierDepose` (boîtier → hub) :

```json
{ "nom": "sw-etage2-confg", "taille": 4321, "sha256": "…", "origine": "192.0.2.12", "quand": 1796227200, "execution": "h-0000000000000042" }
```

puis téléversé :

```
POST <base de url_agent>/depots?origine=tftp&execution=<id>
Authorization: Bearer <jeton_agent>
X-Relais-Nom: <nom du fichier, UTF-8 encodé par url.PathEscape>
X-Relais-SHA256: <empreinte SHA-256 du corps>
```

**Fenêtre** (agent 1.0.0, `internal/agent/fenetres`, M2 de l'audit v1). Le boîtier n'admet un WRQ que pendant une exécution en cours, ouverte au lancement de son unité et fermée à sa fin : de l'adresse de sa connexion (`ssh:`, `telnet:`), ou de celle que le script passe à `relais_ip_vers` ; sans adresse connue, 5 minutes au plus et un seul dépôt. Hors fenêtre : erreur TFTP 2 (« Access violation: no transfer expected »), rien n'est écrit, une ligne de journal par minute au plus. `execution` (annonce et paramètre) est l'exécution dont la fenêtre a admis le dépôt ; absent pour un agent 0.7 et pour un dépôt repris après un arrêt de l'agent.

Le hub en fait un fichier de configuration (Site › Fichiers › Configurations, `<nom d'hôte>_<AAAA-MM-JJ>_<HHMM>.cfg`, voir [`fr/box-usage.md`](fr/box-usage.md)) ; le type est déduit du nom. Avec `execution`, du site de l'exécution (à défaut du boîtier ; sans site, le dossier des configurations sans site) ; sans `execution`, du site du boîtier, marqué « déposé par le réseau » (`fichiers.depose_reseau`). Un hub 0.7.0 ignore `execution` et range tout dépôt TFTP comme un dépôt sans exécution.

Dans la fenêtre, le boîtier refuse un WRQ, sans rien écrire, au-delà de 32 dépôts en attente (ni `.envoye`, ni `.refuse`, ni `.incomplet`), de 256 Mio dans le dossier des dépôts, de 6 WRQ par minute et par adresse source ou de 4 WRQ simultanés : erreur TFTP 3 (allocation dépassée) pour la place, 0 (« try later ») pour le débit. Un dépôt qui dépasserait la place restante est arrêté et gardé en `.incomplet`. Réponses : 201 gardé (ou identique au précédent) ; 400 en-tête ou exécution mal formés, empreinte fausse ; 401 jeton refusé ; 404 exécution d'un autre boîtier ; 413 trop gros.

Côté boîtier, le dépôt est noté dans `depots-tftp.json` (état de l'agent) dès son annonce, puis téléversé à chaque nouveau dépôt et toutes les minutes, jusqu'à une réponse du hub. Le fichier n'est jamais supprimé ni écrasé ; il est renommé selon la réponse :

| Réponse | Fichier |
|---|---|
| 201 | renommé `<nom>.envoye` |
| 400, 401 (hors révocation), 404, 413 | refus définitif : renommé `<nom>.refuse` |
| 5xx, hub injoignable | gardé tel quel, réessayé |

Si le nom pris existe déjà, le fichier devient `<nom>.1.envoye` (ou `.refuse`), et ainsi de suite. Un fichier `.envoye`, `.refuse`, `.incomplet` (transfert TFTP interrompu) ou caché n'est jamais remonté. Un dépôt écrit sans être annoncé (agent arrêté entre les deux) est repris quand il n'a plus changé depuis 30 min, sans `origine`.

Un dépôt de script typé (`relais_deposer --type`) porte en plus `X-Relais-Type: running|startup|autre` : le hub 0.7.0 le range en fichier de configuration du site du boîtier, dans le dossier sensible « Configurations », quelle que soit la destination (voir [`scripts.md`](scripts.md), « Dépôt typé »).

### Opérations préparées

`Operation` (hub → boîtier) : une opération préparée par un technicien, gardée par le boîtier jusqu'à `jusqua`, **sans aucun secret** :

```json
{ "id": 42, "titre": "Mise à jour de sw-accueil",
  "script": { "slug": "mise-a-jour-ios", "version": "1.0.0", "sha256": "…", "signature": "…", "cle_id": "…", "public": "client", "taille": 8192 },
  "params": { "image": "c2960x-universalk9-mz.152-7.E9.bin", "image_md5": "…", "image_taille": "26476544", "liberer_flash": "true" },
  "connexion": "console:console1",
  "fichiers": [ { "id": 7, "nom": "c2960x-universalk9-mz.152-7.E9.bin", "taille": 26476544, "sha512": "…", "md5": "…", "jusqua": 1796832000 } ],
  "jusqua": 1796832000, "etapes": ["Équipement détecté", "Image compatible", "…"] }
```

- Le boîtier refuse une opération sans `id` ou sans script, d'un script qui n'est pas `public: client`, ou déjà expirée. Il borne `jusqua` à 7 jours après la réception, le titre à 200 caractères et les étapes à 50 ; l'échéance d'un fichier ne dépasse pas celle de l'opération.
- `fichiers` sont préparés et servis comme par `fichier.preparer` (`fichier.pret` ou `fichier.erreur` au hub), jusqu'à `jusqua`. L'opération n'est proposée au client qu'une fois tous ses fichiers prêts ; une préparation interrompue reprend à la connexion suivante.
- Une opération du même `id` remplace celle gardée tant qu'elle n'a pas démarré ; démarrée, finie ou annulée, elle n'est plus remplacée.
- Le boîtier garde ses opérations dans `operations.json` (état de l'agent), sans aucun champ de secret, et les oublie passé `jusqua`.

`OperationAnnuler` (hub → boîtier) : `{ "id": 42 }` retire l'opération. Une annulation d'un `id` inconnu est gardée, pour que l'opération ne soit jamais proposée si elle arrive ensuite.

**Renvois à chaque connexion.** Le hub ne compte pas sur la file : à chaque connexion du boîtier, il renvoie `operation` pour chacune de ses opérations en attente (ni lancée, ni terminée, ni annulée, ni expirée), et `operation.annuler` pour chacune de celles annulées avant leur échéance. Le boîtier reconnaît un renvoi à son `id` : une opération prête aux mêmes fichiers garde son état, sans nouvelle préparation.

`OperationDemarrer` (boîtier → hub) : `{ "id": 42 }`, quand le client appuie sur « Démarrer ». Le boîtier ne l'envoie que si l'opération est prête et non expirée, qu'aucune autre n'est démarrée ou en cours, et que le lien est ouvert : hors ligne, rien ne part ni n'est mis en file, et le client lit « hub injoignable ». Le hub ne lit que l'`id` : script, paramètres, connexion et identifiant sont ceux préparés. Il vérifie l'opération (pour ce boîtier, ni annulée, ni expirée, ni déjà lancée ; une seule fois même pour deux appuis simultanés) et répond par `execution.lancer` d'origine `client`, identifiants compris : ils ne partent qu'à ce moment, et le boîtier ne les garde jamais.

- **Délai d'une minute.** Sans `execution.lancer` dans la minute qui suit `operation.demarrer`, l'opération redevient prête sur le boîtier (« Le hub n'a pas répondu ») et le client peut réessayer. Le hub fait de même de son côté pour un refus passager (boîtier hors ligne, erreur de base) : l'opération reste lançable.
- **Refus définitif.** Script retiré ou dépublié, connexion non déclarée, identifiant hors de portée, agent trop ancien : le hub clôt l'opération en échec (`operation.echec`) et envoie `operation.annuler` ; le boîtier montre au client que l'opération a été annulée. Une opération expirée, annulée, déjà lancée ou close reçoit aussi `operation.annuler` à chaque `operation.demarrer` (pas le second de deux appuis simultanés) : un `execution.lancer` arrivé après le délai d'une minute est refusé par le boîtier (code -3) : le hub clôt l'opération et envoie aussitôt `operation.annuler`, qui la fait passer en « annulée » côté boîtier au lieu de « pas de réponse » jusqu'à l'expiration ; un nouvel appui reçoit de même `operation.annuler`. Le boîtier montre le refus aussi quand `operation.annuler` arrive après le délai. Retirer une opération qui tourne déjà ne l'arrête pas.
- **Contrôle du boîtier (code -3).** Le boîtier n'accepte une exécution d'origine `client` que si elle est exactement l'opération démarrée et non expirée : script signé (jamais `local`), même slug, même version, même connexion, mêmes paramètres. Toute autre exécution `client` est refusée sans être lancée : `execution.fin` avec le code `-3` (lancement impossible) et `derniere_erreur` « aucune opération démarrée sur le boîtier ». Une exécution acceptée est liée à l'opération ; si le moteur ne la voit pas démarrer dans les 2 minutes, l'opération passe en échec.
- Une seule opération démarrée ou en cours à la fois. Pendant ce temps, le client ne peut ni lancer un script ni activer un profil réseau ; un technicien, si.

Après le lancement, le hub reporte l'échéance de l'opération à la fin au plus tard de l'exécution (`duree_max` du script, plus une minute) : elle reste en cours jusque-là. Un lancement sans exécution liée depuis 5 min (hub arrêté pendant le lancement) est clos en échec.

Le hub publie `operation.terminee` ou `operation.echec` à la fin de l'exécution liée, et `equipement.non_revenu` pour chaque ligne `@alerte` reçue (3 messages distincts au plus par partie, quel que soit `niveau`).

## 18. Connexions d'un boîtier (0.7.0)

Depuis l'agent 0.7.0 (`agentproto.VersionAgentConnexions`, `agentproto.AgentSansConnexions`, mêmes règles de version que les portes précédentes, `0.7.0~rc.1` la précède). Les deux ajouts sont facultatifs : `version_proto` reste 1.

- **Nom lu par la sonde.** Pendant la sonde de vitesse d'une console libre, l'agent lit le nom d'hôte sur la dernière ligne reçue, si elle est une invite IOS (`sw-acces-01>`, `sw-acces-01#`, `sw(config-if)#` ; paquet `internal/invite`) et le renvoie dans `ports[].hostname`. Un nom lu fait au plus 63 caractères, dans `[A-Za-z0-9._-]`, premier caractère alphanumérique ; rien n'est lu sur `Username:`, `Password:`, une invite ROMMON ou un shell. Un agent 0.6.1 n'envoie pas le champ : le hub ne lit alors le nom que sur le flux d'une console ouverte depuis lui. Un nom lu ne déclare aucune connexion.
- **Flux `tcp` vers un équipement.** `cible` vaut `agentproto.CibleSSH` ou l'adresse d'un équipement sous la forme de `agentproto.CibleAdresse` : `192.168.1.10:22`, `[fd12:3456::10]:22`. `agentproto.CibleValide` n'admet qu'une adresse privée (`agentproto.AdressePrivee` : RFC 1918 en IPv4, ULA `fc00::/7` en IPv6), sans zone, ni IPv4 mappée en IPv6, sous sa forme canonique, port 1 à 65535 ; jamais une adresse publique, de boucle locale, de lien local ou de multidiffusion, jamais un nom (rien n'est résolu). Le hub ne déclare une adresse SSH que si la même règle l'admet (en IPv4 seulement). Un agent 0.7.0 admettait encore toute adresse unicast. L'agent refuse aussi (« cible refusée », rien n'est composé) ses propres adresses, boucle locale comprise, et les réseaux entiers de ses tunnels : celui du tunnel vers le hub et ceux de ses autres interfaces de tunnel. Pour le reste, il ne juge pas de ce qui est déclaré : c'est le rôle du hub. Le hub n'en demande une que vers une adresse SSH déclarée du boîtier, pour son terminal SSH (le client SSH tourne dans le hub ; le chiffrement va du hub à l'équipement), et jamais à un agent antérieur : celui-ci répondrait « cible refusée ».

```json
{ "canal": 10, "type": "tcp", "port": "", "cols": 0, "lignes": 0, "cible": "192.0.2.10:22" }
```
