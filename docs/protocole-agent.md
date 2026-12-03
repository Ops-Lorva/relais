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

Jeton inconnu ou boîtier révoqué : 401, avant l'ouverture du WebSocket.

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

- refus : « canal déjà ouvert », « port inconnu », « port occupé », « adaptateur absent », « type de flux non servi » ;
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

### Données

`Bonjour` :
```json
{ "version_proto": 1, "version_agent": "0.1.0", "nom_hote": "relais-04", "etat": { … } }
```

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
- `tunnel` (`EtatTunnel`, absent tant que le boîtier n'a pas de configuration) : `{ "actif": true, "handshake": 1796227200, "cause": "" }`. `handshake` est l'heure du dernier handshake (0 si aucun) ; `cause` dit pourquoi le tunnel n'est pas actif : `udp_bloque`, `noyau` (module WireGuard absent), `config`.
- `fichiers` (`FichierLocal`, absent si le cache est vide) : `[{ "id": 12, "nom": "c9200.bin", "taille": 1073741824, "sha512": "…", "jusqua": 1796234400 }]`, fichiers en cache, servis tant que `jusqua` n'est pas passé.

`Bienvenue` : `{ "boitier_id": 4, "nom": "Relais-04", "heure": 1796227200 }`

`OuvrirFlux` : `{ "canal": 3, "type": "console", "port": "console1", "cols": 120, "lignes": 32 }` — `type` vaut `console` (seul servi au jalon 1) ou `shell`.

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
  "dns_secours": ["1.1.1.1", "9.9.9.9"]
}
```

Le champ `pin_technicien` a disparu : chaque technicien a son PIN (message `techniciens`). Un agent ancien qui le lit le trouve vide.

`ReglagesOK` : `{ "version": 7 }`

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

Sur le boîtier, le technicien donne son identifiant puis son PIN ; l'agent calcule l'empreinte avec le `kdf` de cet identifiant (`internal/pin`) et la compare en temps constant. Un identifiant inconnu coûte un calcul factice et reçoit le même refus qu'un mauvais PIN.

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

Corps en clair (dans le tunnel, ou en HTTPS par l'URL de secours). Le hub ne sert un fichier qu'à un boîtier pour lequel une préparation existe. Le boîtier vérifie SHA-512 et MD5 avant de servir quoi que ce soit, puis répond `fichier.pret` (`{ "id": 12, "nom": "c9200.bin" }`) ou `fichier.erreur` (`{ "id": 12, "raison": "empreinte" }` ; raisons : `place insuffisante`, `empreinte`, `telechargement`…).

Le fichier est servi à l'équipement en TFTP (port 69) et en HTTP lecture seule (port 8069) jusqu'à `jusqua` ; ensuite il reste en cache sans être servi. Les fichiers en cache sont listés dans `etat.fichiers`.
