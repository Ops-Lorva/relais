[English](../en/scripts.md) · **Français**

# Scripts

Un script est un petit programme (shell ou Python) que le boîtier exécute contre un équipement : par la console, en SSH ou en telnet, ou sur le réseau du client. Le hub :

- génère son formulaire de lancement ;
- suit ses étapes en direct ;
- garde sa sortie, secrets masqués ;
- range les fichiers qu'il dépose.

Un boîtier n'exécute un script publié que s'il est **signé** ([Signature](signing.md)).

## D'où viennent les scripts

- **Le catalogue officiel**, `Ops-Lorva/relais-library` sur GitHub. Il est déclaré d'office comme source « Relais » (Réglages › Sources et signature). Il apporte notamment la lecture de configuration (`get-config`, rôle `sauvegarde-config`) et la mise à jour IOS (`ios-upgrade`).
- **Vos sources** : un dépôt GitHub (public, ou privé avec un jeton en lecture seule) ou une archive `tar.gz` en HTTPS. Elles s'ajoutent dans Réglages › Sources et signature et se synchronisent à la demande et périodiquement.
- **Un import** : Scripts › « Importer un dossier », une archive `.zip` d'un script.

Les scripts d'une source sont en lecture seule. « Copier dans mes scripts » en fait un script à vous, qu'un admin signe et publie.

Les **fichiers** livrés par une source se voient dans Scripts › Fichiers, par source et dossier, en lecture seule. La page d'un fichier donne ses empreintes, « Télécharger » et, pour un admin, « Copier dans ma bibliothèque ». La Bibliothèque ne montre que vos propres documents.

## Écrire un script

Une archive `.zip` (ou un dossier d'une source) qui contient, à sa racine :

```
relais.yaml     manifeste
run.sh          exécutable (nom donné par « executable »)
…               autres fichiers
```

Exemple complet, qui lit la version d'un équipement Cisco :

```yaml
# relais.yaml
nom: Show version
description: Affiche la version de l'équipement.
version: 1.0.0
public: technicien
besoin: [equipement]
parametres:
  - id: acces
    type: identifiant
    libelle: Identifiant de l'équipement
    requis: true
etapes:
  - Équipement joint
  - Version lue
duree_max: 2m
executable: run.sh
```

```sh
#!/bin/sh
# run.sh
set -eu
exec 3>&1
. "$RELAIS_AIDE"
relais_connect acces || { echo "@etape 1 ko connexion refusée" >&3; exit 1; }
echo "@etape 1 ok" >&3
relais_envoyer "terminal length 0"
relais_attendre_invite >/dev/null
relais_envoyer "show version"
relais_attendre_invite > version.txt
relais_deposer version.txt
echo "@etape 2 ok" >&3
relais_fin
```

```sh
chmod +x run.sh && zip -r show-version.zip relais.yaml run.sh
```

## Manifeste

- `nom`, `description`, `version` : affichés. `version` en `X.Y.Z`, une nouvelle par changement.
- `public` : `technicien`, ou `client`. Un script `client` se lance en mode client et par une opération préparée.
- `besoin` : liste parmi `equipement` (console, SSH ou telnet : le formulaire demande la connexion), `console`, `reseau` (sockets brutes), `aucun`.
- `parametres` : champs du formulaire (plus bas).
- `etapes` : libellés des étapes, dans l'ordre.
- `duree_max` : durée Go (`15m`), 4 h au plus. Au-delà, le script est arrêté (SIGTERM puis SIGKILL). L'exécution finit en échec avec le motif « Durée maximale dépassée (30 min) ».
- `executable` : `run.sh` par défaut.
- `depose` : `true` si le script dépose des fichiers. Le formulaire demande alors où les ranger.
- `compatibilite`, `notes` : texte libre affiché.
- `roles`, `familles` : ce que le hub peut demander au script (plus bas).

### Paramètres

Clés d'un paramètre : `id`, `type`, `libelle`, `aide`, `requis`, `defaut`, `multiple`, `min`, `max`, `motif`, `options`, `source`, `filtre`, `visible_si`, `dossier`, `boitier`.

- `id` suit `^[a-z][a-z0-9_]{0,31}$` et devient `RELAIS_PARAM_<ID>`.
- Types : `texte`, `nombre`, `choix`, `case`, `ip`, `reseau`, `vlan`, `interface`, `mot_de_passe`, `identifiant`, `fichier`, `port_console`.
- `source: interfaces` ou `vlans` propose ce qu'a lu un script de rôle `inventaire`.
- `source: script` appelle `run.sh --lister <id>`, sans paramètres ni secrets, 10 s au plus. Il écrit une valeur JSON par ligne : une chaîne, ou `{"valeur": "…", "libelle": "…", "groupe": "…"}`.

### Interface du boîtier

`type: interface` avec `boitier: true` se choisit dans une liste : les interfaces réseau du boîtier visé, telles qu'il les remonte (`eth0 — 192.168.1.20/24`). La liste est la même sur le hub, la page locale et le menu SSH.

```yaml
parametres:
  - id: interfaces
    type: interface
    boitier: true
    multiple: true
    libelle: Interfaces
```

- Facultatif, le champ propose « Toutes » (valeur vide).
- Avec `multiple: true`, plusieurs interfaces partent séparées par une espace.
- La valeur est vérifiée contre les interfaces connues.
- Boîtier hors ligne, ou agent antérieur à la 0.3.0 : le champ redevient une saisie libre, validée par sa forme.
- Un hub ou un agent antérieur à la 1.0.1 ignore `boitier` et garde cette saisie libre. Le manifeste n'est pas refusé.
- `boitier` sur un autre type est refusé.

### Rôles

`roles` parmi :

- `sauvegarde-config` : bouton « Sauvegarder la configuration » ;
- `inventaire` : bouton « Lire » des formulaires.

`familles` parmi `cisco-ios`, `cisco-iosxe`.

Le hub prend, parmi les scripts publiés vers le boîtier, celui de plus haute version qui porte le rôle. Il ne lance jamais un script de lui-même. « Mettre à jour l'IOS » propose les scripts qui ont un paramètre `image` de type `fichier`.

L'ancien rôle `inventaire-stockage`, qu'aucun écran n'utilise, est refusé à l'import. Un script déjà sur le hub tourne encore, sans lui.

## Ce que le script reçoit

| Variable | Contenu |
|---|---|
| `RELAIS_PARAM_<ID>` | valeur de chaque paramètre |
| `RELAIS_PARAM_<ID>_MD5`, `_TAILLE` | pour un `fichier`, que le boîtier sert en TFTP et en HTTP (`8069`) |
| `RELAIS_<ID>_USER`, `_PASS`, `_ENABLE`, `_CLE_SSH`, `_SNMP` | champs d'un `identifiant` ; ne jamais les afficher |
| `RELAIS_CONNEXION` | `console:console1`, `ssh:<adresse>`, `telnet:<adresse>`, ou vide |
| `RELAIS_CONSOLE` | le port seul, pour une console |
| `RELAIS_DESTINATION` | où vont les fichiers déposés |
| `RELAIS_EXECUTION`, `RELAIS_SOCKET`, `RELAIS_JETON` | identité de l'exécution et accès à l'agent |
| `RELAIS_AIDE`, `RELAIS_AIDE_PY` | bibliothèque d'aide, shell (`. "$RELAIS_AIDE"`) et Python (`import relais`) |

Une `case` vaut `true` ou `false`. Un paramètre `multiple` donne ses valeurs séparées par une espace.

Rien d'autre : l'environnement est reconstruit, sans rien du service. Un identifiant du coffre ne part que vers une connexion déclarée du boîtier : une console, ou une adresse SSH déclarée par un admin. Ailleurs, le technicien le saisit à la main.

## Bibliothèque d'aide

La console, SSH, telnet et le dépôt de fichiers passent par l'agent. Une session vers l'équipement par exécution. La console est prise au clavier pour la durée de l'exécution, et enregistrée.

| Shell | Python | `relais-agent aide` | Rôle |
|---|---|---|---|
| `relais_connect [ID]` | `connect(id=None)` | `connect [ID]` | ouvre la session vers `RELAIS_CONNEXION` |
| `relais_envoyer LIGNE` | `envoyer(ligne)` | `envoyer LIGNE` | envoie une ligne |
| `relais_envoyer_secret LIGNE` | `envoyer_secret(ligne)` | `envoyer-secret` | envoie une ligne qui contient un secret ; son écho est masqué |
| `relais_attendre_invite [MOTIF] [DÉLAI]` | `attendre_invite(motif=None, delai=60)` | `attendre-invite [MOTIF] [DÉLAI]` | écrit ce que l'équipement envoie jusqu'à l'invite |
| `relais_console_login [ID]` | `console_login(id="acces")` | `console-login [ID]` | `Username:`, `Password:`, `>`, `enable` |
| `relais_break` | `break_()` | `break` | break série (console seulement) |
| `relais_ip_vers ADRESSE` | `ip_vers(adresse)` | `ip-vers ADRESSE` | écrit l'adresse du boîtier vue de l'équipement, et lui ouvre le TFTP en écriture |
| `relais_deposer [--type T] FICHIER [NOM]` | `deposer(chemin, nom=None, type=None)` | `deposer [--type T] FICHIER [NOM]` | envoie au hub un fichier du dossier de l'exécution |
| `relais_fin` | `fin()` | `fin` | ferme la session |

Précisions :

- `relais_connect ID` s'authentifie avec `RELAIS_<ID>_*`, puis passe en mode privilégié.
- `relais_attendre_invite` attend par défaut `[>#] *$` et passe seul les `--More--`. Code 1 si le délai est dépassé.
- `relais_deposer --type running|startup|autre` : `running` et `startup` en font une configuration du site.
- `relais-agent aide envoyer-secret` lit sa ligne sur l'entrée standard.

Codes de retour : 0 succès ; 1 échec attendu (délai, identifiant refusé, connexion impossible) ; 2 usage ; 3 jeton refusé ou exécution finie. En Python, un code non nul lève `relais.Erreur`.

## Ce que le script rend

- **Étapes** : `@etape N ok|ko message` sur la sortie standard (`N` à partir de 1).
- **Sortie** : sortie standard et d'erreur, gardées chiffrées. Le technicien la suit en direct sur la page de suivi, jamais en mode client. Chaque étape finie y est aussi écrite : `✓ libellé · message`, ou `✗` en échec.
- **Code de retour** : 0 réussite ; sinon échec, et la dernière ligne d'erreur dit pourquoi.
- **Lignes structurées** (plus bas).
- **Fichiers** : `relais_deposer`, 64 Mio au plus chacun. Ils sont rangés selon la destination choisie au lancement : site, bibliothèque, dossier. `--type running` ou `startup` en fait une configuration du site, dossier « Configurations ».

### Lignes structurées

Sur la sortie standard seulement : `@<type> clé=valeur clé="valeur avec espaces"`.

- Dans les guillemets, seuls `\"` et `\\` s'échappent.
- 1 Kio par valeur, 32 champs par ligne, 10 000 lignes par exécution.
- Une ligne mal formée est ignorée ; une clé inconnue est écartée.
- Ces lignes sont retirées de la sortie lisible et masquées comme le reste.

| Type | Clés | Effet |
|---|---|---|
| `interface` | `nom`, `etat`, `mode`, `vlan`, `poe`, `description` | listes du formulaire, après « Lire » (gardées 15 min, jamais en base) |
| `vlan` | `id` (1 à 4094), `nom` | idem |
| `alerte` | `niveau`, `message` | notification « Console sans réponse après redémarrage » |
| `equipement`, `voisin`, `stockage`, `fichier` | — | reçues et ignorées (scripts écrits pour la 0.6) |

```
@interface nom=Gi1/0/1 etat=up mode=acces vlan=10 poe=oui description="Bureau 12, prise B"
@alerte niveau=critique message="équipement non revenu après 20 min"
```

### Secrets masqués

Toute valeur secrète est masquée (`●●●●`) avant de quitter le boîtier. C'est un filet contre l'erreur, pas une garantie : **un script signé peut faire sortir un secret qu'on lui confie** (encodé, coupé). Ne signez que ce que vous avez relu.

## Où il tourne

Sous le compte `relais-script`, dans une unité systemd par exécution :

- aucune capacité (`CAP_NET_RAW` seule pour `besoin: [reseau]`) ;
- système en lecture seule, un `/tmp` privé ;
- aucun périphérique : le port série passe par l'agent ;
- ni l'état de l'agent, ni le tunnel vers le hub ;
- seul le dossier de l'exécution est inscriptible ; il est supprimé à la fin de l'exécution.

## Vérifier un catalogue

Une source est un dépôt avec, à sa racine, `relais-library.yaml` :

```yaml
format: 1
nom: Mon catalogue
description: Scripts de l'équipe réseau.
```

Tout dossier qui contient un `relais.yaml` est un script. Un dossier avec un `fichier.yaml` est un modèle de configuration. Pour le vérifier avant de le publier :

```sh
docker run --rm -v "$PWD:/catalogue:ro" ghcr.io/ops-lorva/relais-hub:1.33.11 check-library /catalogue
```

Une erreur de synchronisation ou d'import s'affiche dans la langue de l'interface (Réglages › Sources, journal, import).

## Scripts locaux

Un technicien peut déposer sur un boîtier un script non signé : page locale, menu SSH (Scripts), ou `relais-agent script deposer mon-script.zip` en SSH.

- Il reste sur ce boîtier.
- Il n'est jamais proposé en mode client.
- Il porte le badge « local, non signé ».

Suite : [Signature](signing.md).
