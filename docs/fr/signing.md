[English](../en/signing.md) · **Français**

# Signature des scripts et des paquets

Un boîtier n'exécute un script publié, et n'installe une version de l'agent venue du hub, que s'ils sont signés (Ed25519) par une **clé de publication** en laquelle il a confiance. Une seule clé signe ce que publie un hub. Elle vit sur le hub, ou hors ligne.

| | Clé sur le hub (défaut) | Clé hors ligne |
|---|---|---|
| Où est la clé privée | chiffrée en base par la clé maîtresse | sur le poste de l'admin, chiffrée par une phrase de passe |
| Signer | un clic, admin avec second facteur récent | `relais-sign`, signature collée dans le hub |
| Un hub compromis… | signe ce qu'il veut | ne signe ni script ni paquet nouveau |

Choisissez la clé hors ligne si le parc doit résister à la prise du hub pour ses scripts et paquets. Ce que ni l'une ni l'autre ne protège : [Sécurité](security.md).

## Clé sur le hub

1. Réglages › Sources et signature, « Créer la clé » (admin, second facteur récent).
2. Pour chaque script : Scripts › le script › **Signer et publier**, cible « Tout le parc » ou une sélection de boîtiers.

Le hub signe et pousse le script aux boîtiers visés. Un boîtier hors ligne le reçoit à sa connexion.

## Clé hors ligne avec `relais-sign`

`relais-sign` est un binaire autonome, publié avec chaque Release `agent-*` pour Linux, macOS et Windows (`relais-sign-<système>-<architecture>`).

```sh
relais-sign keygen --out key.relais
```

La phrase de passe est demandée deux fois, au terminal seulement : jamais par l'entrée standard, l'environnement ou un argument. La commande affiche l'identifiant et la clé publique.

Gardez `key.relais` et sa phrase en plusieurs exemplaires, hors du hub. Sans eux, plus rien ne se signe avec cette clé.

Dans le hub : Réglages › Sources et signature, « Déclarer une clé hors ligne », collez la clé publique. Puis, à chaque publication, le hub affiche la **charge** à signer :

```sh
relais-sign charge script show-version.zip show-version 1.0.0 > charge.txt
relais-sign sign --key key.relais --charge charge.txt
```

`charge` recalcule l'empreinte de l'archive. Comparez sa sortie à la charge affichée par le hub, puis collez la signature dans le hub.

Pour une version de l'agent : `relais-sign charge agent relais-agent_1.0.1_arm64.deb 1.0.1 arm64`, une signature par architecture.

| Commande | Rôle |
|---|---|
| `keygen --out <fichier>` | crée une paire de clés ; refuse d'écraser un fichier |
| `charge script <zip> <slug> <version>` | charge d'un script |
| `charge agent <deb> <version> <arch>` | charge d'un paquet de l'agent (`arm64`, `armhf`, `amd64`) |
| `sign --key <fichier> --charge <fichier ou ->` | signe, écrit la signature (base64) |
| `verify (--key <fichier> \| --pub <clé>) --charge <fichier ou -> --sig <signature>` | vérifie une signature (`--sig` prend la valeur base64, pas un fichier) |
| `version` | version de l'outil |

Les charges sont du texte, une valeur par ligne :

- script : `relais-script-v1`, slug, version, SHA-256 de l'archive ;
- agent : `relais-agent-v1`, version, architecture, SHA-256 du `.deb` ;
- nouvelle clé : `relais-cle-v1`, id et clé publique.

Le type est signé avec le reste : une signature de script ne vaut jamais pour un paquet.

## Confiance du boîtier

1. **Première clé** : la première clé de publication reçue après l'appairage est gardée.
2. **Rotation signée** : une nouvelle clé n'est acceptée que signée (`relais-cle-v1`) par une clé déjà de confiance. Réglages › Sources et signature : le hub signe la suivante avec sa clé, ou affiche la charge à signer avec `relais-sign`.
3. **Acceptation sur place** : sinon, la clé est mise en attente et les admins sont prévenus. Un technicien peut l'accepter sur le boîtier (page locale ou menu SSH, Scripts), après avoir comparé l'empreinte `SHA256:…` à celle que montre le hub.

Les mises à jour de l'agent sont installées en root par une aide qui garde **sa propre copie** des clés (`/var/lib/relais-maj/confiance.json`). Une clé acceptée sur la page locale ou dans le menu SSH ne vaut que pour les scripts. Pour qu'elle vaille aussi pour l'agent, en SSH sous `tech` (le menu SSH affiche cette commande après l'acceptation) :

```sh
sudo relais-agent maj accepter SHA256:…
```

L'aide root refuse une version de l'agent inférieure ou égale à celle qui tourne. Elle revient seule à la précédente si la nouvelle ne démarre pas sainement en 120 s.

## Ce que la signature ne dit pas

Elle dit **qui** a publié un script, pas **ce qu'il fait** des secrets qu'on lui donne. Un script signé reçoit en clair les identifiants de son lancement, et peut les faire sortir s'il le veut. Relisez avant de signer.
