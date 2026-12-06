**English** · [Français](../fr/scripts.md)

# Scripts

A script is a small program (shell or Python) that the box runs against a device: through the console, over SSH or telnet, or on the client's network. The hub generates its launch form, follows its steps live, keeps its output (secrets masked) and files what it drops. A box only runs a published script if it is **signed** ([Signing](signing.md)).

Manifest keys, parameter types and helper names are in French: they are part of the format, write them as shown.

## Where scripts come from

- **The official catalogue**, `Ops-Lorva/relais-library` on GitHub, declared by default as the "Relais" source (Settings › Sources and signing). Among others it brings configuration reading (`get-config`, role `sauvegarde-config`) and IOS update (`ios-upgrade`).
- **Your sources**: a GitHub repository (public, or private with a read-only token) or a `tar.gz` archive over HTTPS, added in Settings › Sources and signing, synchronised on demand and periodically.
- **An import**: Scripts › "Import a folder", a `.zip` archive of one script.

Scripts from a source are read-only; "Copy to my scripts" makes it your own script, which an admin signs and publishes.

## Write a script

A `.zip` archive (or a folder of a source) holding, at its root:

```
relais.yaml     manifest
run.sh          executable (name given by "executable")
…               other files
```

Complete example, reading the version of a Cisco device:

```yaml
# relais.yaml
nom: Show version
description: Shows the device's version.
version: 1.0.0
public: technicien
besoin: [equipement]
parametres:
  - id: acces
    type: identifiant
    libelle: Device credential
    requis: true
etapes:
  - Device reached
  - Version read
duree_max: 2m
executable: run.sh
```

```sh
#!/bin/sh
# run.sh
set -eu
exec 3>&1
. "$RELAIS_AIDE"
relais_connect acces || { echo "@etape 1 ko connection refused" >&3; exit 1; }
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

## Manifest

| Key | Role |
|---|---|
| `nom`, `description`, `version` | displayed (name, description); `version` as `X.Y.Z`, a new one for every change |
| `public` | `technicien`, or `client`: can run in client mode and from a prepared operation |
| `besoin` (needs) | list among `equipement` (console, SSH or telnet: the form asks for the connection), `console`, `reseau` (raw sockets), `aucun` (none) |
| `parametres` | form fields (below) |
| `etapes` | step labels, in order |
| `duree_max` | Go duration (`15m`), 4 h at most; the script is stopped beyond (SIGTERM then SIGKILL) and the run fails with the reason "Maximum duration exceeded (30 min)" |
| `executable` | `run.sh` by default |
| `depose` | `true` if the script drops files: the form asks where to store them |
| `compatibilite`, `notes` | free text shown (compatibility, notes) |
| `roles`, `familles` | what the hub may ask of the script (below) |

**Parameters**: `id` (`^[a-z][a-z0-9_]{0,31}$`, becomes `RELAIS_PARAM_<ID>`), `type`, `libelle` (label), `aide` (help), `requis` (required), `defaut`, `multiple`, `min`, `max`, `motif` (pattern), `options`, `source`, `filtre`, `visible_si`, `dossier`, `boitier` (box). Types: `texte` (text), `nombre` (number), `choix` (choice), `case` (checkbox), `ip`, `reseau` (network), `vlan`, `interface`, `mot_de_passe` (password), `identifiant` (credential), `fichier` (file), `port_console`. `source: interfaces` or `vlans` offers what an `inventaire` script read; `source: script` calls `run.sh --lister <id>` (no parameters or secrets, 10 s at most), which writes one JSON value per line: a string, or `{"valeur": "…", "libelle": "…", "groupe": "…"}`.

**Box interface**: `type: interface` with `boitier: true` is picked from a list of the network interfaces of the target box, as the box reports them (name and addresses, `eth0 — 192.168.1.20/24`), on the hub, the local page and the SSH menu. When optional, the field offers "All" (empty value); with `multiple: true`, several interfaces are sent separated by a space. The value is checked against the known interfaces. Box offline, or agent older than 0.3.0 that does not report its interfaces: the field stays the free input of a `type: interface` (one name, checked by its form). A hub or an agent older than 1.0.1 ignores `boitier` and keeps that free input: the manifest is not refused. `boitier` on another type is refused.

```yaml
parametres:
  - id: interfaces
    type: interface
    boitier: true
    multiple: true
    libelle: Interfaces
```

**Roles**: `roles` among `sauvegarde-config` ("Save the configuration" button), `inventaire` ("Read" button of the forms); with `familles` among `cisco-ios`, `cisco-iosxe`. The hub picks the script published to the box, with the highest version, that carries the role; it never runs a script on its own. The former `inventaire-stockage` role, used by no screen, is refused at import (a script already on the hub still runs, without it). "Update IOS" offers the scripts that have an `image` parameter of type `fichier`.

## What the script receives

| Variable | Content |
|---|---|
| `RELAIS_PARAM_<ID>` | value of each parameter (`case`: `true`/`false`; `multiple`: space-separated) |
| `RELAIS_PARAM_<ID>_MD5`, `_TAILLE` | for a `fichier`, which the box serves over TFTP and HTTP (`8069`) |
| `RELAIS_<ID>_USER`, `_PASS`, `_ENABLE`, `_CLE_SSH`, `_SNMP` | fields of an `identifiant`; never print them |
| `RELAIS_CONNEXION` | `console:console1`, `ssh:<address>`, `telnet:<address>`, or empty |
| `RELAIS_CONSOLE` | the port alone, for a console |
| `RELAIS_DESTINATION` | where dropped files go |
| `RELAIS_EXECUTION`, `RELAIS_SOCKET`, `RELAIS_JETON` | identity of the run and access to the agent |
| `RELAIS_AIDE`, `RELAIS_AIDE_PY` | helper library, shell (`. "$RELAIS_AIDE"`) and Python (`import relais`) |

Nothing else: the environment is rebuilt, with nothing from the service. A vault credential only goes to a declared connection of the box (a console, or an SSH address declared by an admin); elsewhere, the technician types it by hand.

## Helper library

Console, SSH, telnet and file drops go through the agent. One session to the device per run; the console is taken over for the duration of the run and recorded.

| Shell | Python | `relais-agent aide` | Role |
|---|---|---|---|
| `relais_connect [ID]` | `connect(id=None)` | `connect [ID]` | opens the session to `RELAIS_CONNEXION`; with `ID`, authenticates with `RELAIS_<ID>_*` then enters privileged mode |
| `relais_envoyer LINE` | `envoyer(ligne)` | `envoyer LINE` | sends a line |
| `relais_envoyer_secret LINE` | `envoyer_secret(ligne)` | `envoyer-secret` (line on standard input) | sends a line holding a secret; its echo is masked |
| `relais_attendre_invite [PATTERN] [TIMEOUT]` | `attendre_invite(motif=None, delai=60)` | `attendre-invite [PATTERN] [TIMEOUT]` | writes what the device sends up to the prompt (default `[>#] *$`, `--More--` paged automatically); exit code 1 on timeout |
| `relais_console_login [ID]` | `console_login(id="acces")` | `console-login [ID]` | `Username:`, `Password:`, `>`, `enable` |
| `relais_break` | `break_()` | `break` | serial break (console only) |
| `relais_ip_vers ADDRESS` | `ip_vers(adresse)` | `ip-vers ADDRESS` | writes the box's address as seen from the device, and opens TFTP for writing to it |
| `relais_deposer [--type T] FILE [NAME]` | `deposer(chemin, nom=None, type=None)` | `deposer [--type T] FILE [NAME]` | sends a file from the run folder to the hub; `--type running|startup|autre` makes it a site configuration |
| `relais_fin` | `fin()` | `fin` | closes the session |

Exit codes: 0 success; 1 expected failure (timeout, credential refused, connection impossible); 2 usage; 3 token refused or run finished. In Python, a non-zero code raises `relais.Erreur`.

## What the script returns

- **Steps**: `@etape N ok|ko message` on standard output (`N` from 1).
- **Output**: standard output and error, live for the technician (never in client mode), kept encrypted.
- **Exit code**: 0 success; otherwise failure, the last error line says why.
- **Structured lines** (below).
- **Files**: `relais_deposer`, 64 MiB at most each, stored according to the destination chosen at launch (site, library, folder). `--type running` or `startup` makes it a site configuration, "Configurations" folder.

**Structured lines**, on standard output only: `@<type> key=value key="value with spaces"`. Inside quotes, only `\"` and `\\` are escapes; 1 KiB per value, 32 fields per line, 10,000 lines per run. A malformed line is ignored; an unknown key is dropped.

| Type | Keys | Effect |
|---|---|---|
| `interface` | `nom`, `etat`, `mode`, `vlan`, `poe`, `description` | form lists, after "Read" (kept 15 min, never in the database) |
| `vlan` | `id` (1 to 4094), `nom` | same |
| `alerte` | `niveau`, `message` | "console silent after reboot" notification |
| `equipement`, `voisin`, `stockage`, `fichier` | — | received and ignored (scripts written for 0.6) |

```
@interface nom=Gi1/0/1 etat=up mode=acces vlan=10 poe=oui description="Office 12, socket B"
@alerte niveau=critique message="device not back after 20 min"
```

These lines are removed from the readable output and masked like the rest.

Every secret value is masked (`●●●●`) before leaving the box. It is a safety net against mistakes, not a guarantee: **a signed script can leak a secret it is given** (encoded, split). Only sign what you have read.

## Where it runs

Under the `relais-script` account, in one systemd unit per run: no capabilities (`CAP_NET_RAW` only for `besoin: [reseau]`), read-only system, a private `/tmp`, no devices (the serial port goes through the agent), neither the agent's state nor the tunnel to the hub. Only the run folder is writable.

## Check a catalogue

A source is a repository with, at its root, `relais-library.yaml`:

```yaml
format: 1
nom: My catalogue
description: Network team scripts.
```

Every folder holding a `relais.yaml` is a script; a folder with a `fichier.yaml` is a configuration template. To check it before publishing:

```sh
docker run --rm -v "$PWD:/catalogue:ro" ghcr.io/ops-lorva/relais-hub:1.0.0 check-library /catalogue
```

## Local scripts

A technician can drop an unsigned script on a box (local page, or `relais-agent script deposer my-script.zip` over SSH). It stays on that box, is never offered in client mode and carries the "local, unsigned" badge.

Next: [Signing](signing.md).
