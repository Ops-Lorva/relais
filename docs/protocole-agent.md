# Protocole boîtier ↔ hub (version 1)

Référence du lien entre l'agent d'un boîtier et le hub. Le code partagé est `internal/agentproto` ; ce document et ce paquet doivent rester d'accord.

C'est toujours le **boîtier qui appelle le hub**. En production, le lien agent passe dans le tunnel WireGuard monté après l'appairage ; au jalon 1, WireGuard n'est pas encore là : le lien est un WebSocket en clair dans le réseau Docker, et le champ `wireguard` de la réponse d'appairage vaut `null`.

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
  "url_agent": "http://relais-hub:8444/agent/v1",
  "wireguard": null
}
```

Hors jalon 1, `wireguard` porte la configuration du hub (`agentproto.ConfigWG`) :

```json
{ "cle_publique": "…", "point_acces": "hub.example.test", "port": 51820, "ips_autorisees": ["10.77.0.0/24"] }
```

Refus (code inconnu, expiré ou déjà utilisé) : 403 `{"erreur":"code refusé"}`, même corps dans tous les cas. Trop de demandes : 429.

Le boîtier conserve `boitier_id`, `nom`, `url_agent` et `jeton_agent` (fichier local en 0600). Le hub ne garde que le hash du jeton.

## 2. Connexion

`GET /agent/v1` en WebSocket, sur le **port agents** du hub (`:8444`) comme sur le **port web** (`:8470`), pour les boîtiers qui passent par l'URL publique. Même gestionnaire, mêmes règles. En-tête :

```
Authorization: Bearer <jeton_agent>
```

Jeton inconnu ou boîtier révoqué : 401, avant l'ouverture du WebSocket.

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
  "pin_technicien": "…",
  "ssh_mot_de_passe": false,
  "web_reseau_client": "technicien",
  "maj_agent": "auto",
  "fuseau": "Europe/Paris",
  "ntp": "pool.ntp.org",
  "dns_secours": ["1.1.1.1", "9.9.9.9"]
}
```

`ReglagesOK` : `{ "version": 7 }`

`Erreur` : `{ "ref": "flux.ouvrir", "message": "…" }`
