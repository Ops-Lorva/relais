# Signature des scripts et des paquets

Un boîtier n'exécute un script, et n'installe une version de l'agent, que s'ils sont signés par une clé en laquelle il a confiance. Ce document décrit la clé de publication, l'outil hors ligne `relais-sign` et la confiance des boîtiers. Les charges exactes sont dans [`protocole-agent.md`](protocole-agent.md), § 14 et 15.

> **État.** Livré en 0.5.0 : la signature (Ed25519), `relais-sign`, la confiance du boîtier (`confiance.json`, rotation, acceptation locale par la page web et le menu), et sur le hub la création de la clé, sa rotation, la signature, la publication et le lancement des scripts signés, ainsi que la mise à jour signée de l'agent. Depuis, la clé du hub est chiffrée par la clé maîtresse du hub, sans phrase de passe.

## Modèle de confiance

**Qui tient un compte admin du hub tient les boîtiers en root.** C'est le modèle, pas un défaut : le hub pousse les clés SSH de ses utilisateurs sur les boîtiers, ouvre le rebond vers eux, et le compte `tech` d'un boîtier est root par `sudo`. Un technicien est root sur les boîtiers des sites qui lui sont ouverts (sa clé SSH y est poussée). Prendre le hub, ou un compte admin du hub, c'est prendre le parc.

La signature hors ligne protège **les scripts et les paquets de l'agent** : avec une clé de publication hors ligne, un hub compromis ne fait ni exécuter un script de sa main, ni installer une version de l'agent qu'il aurait fabriquée. Elle ne protège pas ce que le hub fait par conception : clés SSH, rebond, lancement de scripts déjà signés avec ses paramètres, proposition d'une version déjà signée plus récente (détail plus bas, « Ce que protège la confiance »). Avec la clé tenue par le hub (le mode par défaut), qui tient le hub et sa clé maîtresse signe ce qu'il veut.

Le hub se protège donc comme le parc entier : second facteur pour tous les comptes et élévation pour les actions sensibles, peu de comptes admin, hub derrière un proxy TLS avec `RELAIS_TRUSTED_PROXIES` renseigné, sauvegardes hors du serveur, clé maîtresse hors du serveur et hors des sauvegardes (voir [`INSTALL.md`](../INSTALL.md)), et une clé de publication hors ligne si le parc doit résister à un hub compromis pour ses scripts et paquets.

## Principe

- Algorithme : Ed25519 seul. Une signature par version de script, et par architecture pour un paquet de l'agent.
- On ne signe jamais le fichier lui-même mais une **charge canonique** qui contient son empreinte (voir plus bas) : une charge d'un autre type est refusée, un fichier modifié d'un octet aussi.
- Le boîtier vérifie avant d'exécuter ou d'installer ; l'aide qui installe l'agent en root revérifie elle-même, avec sa propre copie des clés (voir « Mise à jour de l'agent »).

## La clé de publication

Une seule clé signe ce que le hub publie. Elle existe sous deux formes.

**Sur le hub.** Le hub tire la clé (Réglages › Sources et signature, « Créer la clé ») et chiffre sa partie privée par sa clé maîtresse (`RELAIS_MASTER_KEY`) ; elle n'est jamais en clair, ni en base, ni sur disque, ni dans les journaux. Aucune phrase n'est demandée : créer ou remplacer la clé, signer un script ou une version de l'agent exige un administrateur avec élévation récente (second facteur de moins de 15 minutes, ou session ouverte par passkey). La clé déchiffrée est effacée de la mémoire dès la signature faite. Qui tient le hub et sa clé maîtresse tient donc la clé : le verrou est l'accès administrateur.

Une clé créée avant ce changement, chiffrée par une phrase de passe (argon2id, puis AES-256-GCM), reste utilisable : sa phrase est demandée à chaque signature et à sa rotation, qui la remplace par une clé chiffrée par la clé maîtresse.

**Hors ligne.** La clé privée ne quitte pas le poste de l'admin (`relais-sign`, ci-dessous). Le hub ne reçoit que la clé publique ; à chaque publication, il affiche la charge à signer et attend la signature collée.

Une clé ne se remplace pas sans rotation signée (voir « Confiance du boîtier ») : une clé du hub signe elle-même la suivante, une clé hors ligne la signe avec `relais-sign`.

## `relais-sign`

Binaire autonome, sans hub ni agent, publié avec les Releases `agent-*` à partir de celle du jalon 5, pour Linux, macOS et Windows (`relais-sign-<système>-<architecture>`, vérifiable avec `SHA256SUMS`).

```sh
relais-sign keygen --out cle.relais
relais-sign charge script mon-script.zip mon-script 1.2.0 > charge.txt
relais-sign sign --key cle.relais --charge charge.txt
relais-sign verify --key cle.relais --charge charge.txt --sig <signature>
```

| Commande | Rôle |
|---|---|
| `keygen --out cle.relais` | crée une paire de clés ; la phrase est demandée deux fois ; refuse d'écraser un fichier existant ; affiche l'`id` et la clé publique (base64) à donner au hub |
| `sign --key cle.relais --charge <fichier ou ->` | affiche la charge et l'id de la clé, demande la phrase, écrit la signature (base64) sur la sortie standard |
| `verify (--key cle.relais \| --pub <clé publique>) --charge <fichier ou -> --sig <signature>` | vérifie une signature ; `--key` prend la clé publique du fichier, sans phrase de passe |
| `charge script <zip> <slug> <version>` | écrit la charge d'un script : l'empreinte SHA-256 de l'archive est calculée pour vous |
| `charge agent <deb> <version> <arch>` | écrit la charge d'un paquet de l'agent (`arm64`, `armhf`, `amd64`) |
| `version` | version de l'outil |

`sign` refuse tout ce qui n'est pas une charge du contrat ; les fins de ligne d'un copier-coller (CRLF, dernière ligne sans fin) sont ramenées à la forme canonique avant de signer. Le résultat de `charge`, `sign` et `verify` va sur la sortie standard, les invites et rappels sur la sortie d'erreur : on peut chaîner par tubes (`relais-sign charge … | relais-sign sign --key cle.relais --charge -`).

**La phrase de passe se lit uniquement au terminal**, sans écho (`/dev/tty` sous Linux et macOS, la console sous Windows). Jamais sur l'entrée standard (qui peut porter la charge), jamais dans l'environnement, jamais en argument. Sans terminal, la commande échoue.

### Le fichier `cle.relais`

Un JSON, créé en `0600` :

```json
{
  "format": "relais-sign-v1",
  "id": "0123456789abcdef",
  "publique": "<clé publique Ed25519, base64>",
  "kdf": "argon2id$m=65536,t=3,p=4$<sel base64>",
  "privee": "<graine chiffrée AES-256-GCM, base64>"
}
```

`id` est l'identifiant de la clé (16 caractères hexadécimaux, début du SHA-256 de la clé publique). La clé privée n'y est que chiffrée ; sans le fichier et sa phrase, plus rien ne se signe avec cette clé : les garder à part, en plusieurs exemplaires, hors du hub.

## Charges canoniques

Une charge est du texte, une valeur par ligne, chaque ligne terminée par un saut de ligne :

```
relais-script-v1
<slug>
<version>
<sha256 de l'archive .zip, en hexadécimal minuscule>
```

```
relais-agent-v1
<version>
<arch>
<sha256 du .deb, en hexadécimal minuscule>
```

```
relais-cle-v1
<id de la nouvelle clé>
<clé publique de la nouvelle clé, base64>
```

La troisième sert à la rotation de clé. Le type en première ligne est signé avec le reste : une signature de script ne vaut jamais pour un paquet.

## Confiance du boîtier

Le boîtier garde ses clés de confiance dans `confiance.json` (état de l'agent, illisible par les scripts).

1. **Première clé.** La première clé de publication reçue après le rattachement est gardée.
2. **Rotation signée.** Une clé nouvelle n'est acceptée que si elle arrive signée (charge `relais-cle-v1`) par une clé déjà de confiance : l'ancienne clé signe la nouvelle, hors ligne ou depuis le hub, et le hub joint cette signature.
3. **Acceptation locale.** Sinon la clé est refusée et mise **en attente** ; le hub signale `cle.non_reconnue` aux administrateurs. Un technicien peut l'accepter **sur le boîtier**, en comparant l'empreinte affichée, de la forme `SHA256:…` (le SHA-256 de la clé brute en base64 sans remplissage, comme `ssh-keygen -l`), avec celle que l'admin lit sur le hub.

Un boîtier n'accepte aucun script ni paquet signé par une clé hors de `confiance.json`.

### Ce que protège la confiance, face à un hub compromis

**Ce qu'elle protège : la substitution d'une clé de publication hors ligne.** Qui prend le contrôle du hub ne peut pas faire accepter **sa** clé de publication à un parc déjà rattaché : il lui faut l'ancienne clé (signature de rotation), ou une personne sur chaque boîtier. Sans elle, il ne fait signer ni un script nouveau, ni une version de l'agent qu'il aurait fabriquée. Avec une clé du hub, celui qui tient le hub et sa clé maîtresse signe ce qu'il veut : seule une clé hors ligne garde cette protection.

**Ce qu'elle ne protège pas : un hub compromis prend quand même la main sur le parc.** Le hub pilote les boîtiers par conception ; la signature n'y change rien. Il peut, sans la clé de publication :

- **rebondir vers le `sshd` du boîtier.** Le hub distribue les clés SSH des techniciens (`ClesSSH`, [`protocole-agent.md`](protocole-agent.md) § 10) et ouvre seul les flux `tcp` vers `127.0.0.1:22` (§ 12) : il y pose sa propre clé et entre sous `tech`, root par `sudo`. C'est la voie la plus directe ;
- **lancer un script déjà signé**, publié ou non, sur n'importe quel boîtier, avec les paramètres de son choix (décision 6 : un script signé non publié est téléchargé et exécuté à la demande du hub). Le script tourne sous `relais-script`, confiné, mais avec ce que le hub lui passe ;
- **proposer une mise à jour signée de l'agent** : n'importe quelle version déjà signée et plus récente que celle qui tourne, que le boîtier installera. L'aide root refuse une version inférieure ou égale : un hub compromis ne ramène pas le parc à une version vulnérable (le retour automatique après un échec, lui, est fait par root seul).

Prendre le hub reste donc une prise de contrôle du parc : il se protège comme tel (second facteur, élévation, accès d'administration restreints). La confiance des boîtiers borne seulement ce qu'un hub compromis peut **faire signer** ; l'aide root qui installe l'agent borne, elle, ce qu'un compte `relais` compromis peut faire installer (voir plus bas).

## Ce que la signature ne couvre pas : les secrets confiés à un script

La signature dit **qui** a écrit le script, pas **ce qu'il fait** des secrets qu'on lui donne. Un script signé reçoit les mots de passe et identifiants de son lancement en clair ; s'il veut les faire sortir (encodés dans sa sortie, coupés sur deux lignes, envoyés à un hôte), il le peut. Le masquage de la sortie est un filet contre l'erreur, pas une garantie (voir [`scripts.md`](scripts.md), « Ce que le script rend ») : seul l'admin qui signe décide de ce qu'un script fait des secrets.

## Mise à jour de l'agent : les clés de root

`confiance.json` appartient au compte `relais`, celui de l'agent. L'aide qui installe un paquet de l'agent (`relais-agent maj appliquer`, lancée par `relais-maj.path`) tourne en root : si elle vérifiait avec `confiance.json`, un compte `relais` compromis y écrirait sa clé, signerait un paquet piégé et le ferait installer en root.

L'aide root vérifie donc **uniquement** avec sa propre copie, `/var/lib/relais-maj/confiance.json` : dossier `0755 root:root` (créé par le paquet et le `postinst`), fichier `0644`, écrits par root seul. Un dossier inscriptible par un autre compte, ou un lien, est refusé. Root relit `confiance.json` comme une simple proposition, et n'en reprend une clé que par une transition qu'il peut prouver lui-même :

1. **Premier passage.** Si sa copie est vide, root prend les clés de `confiance.json` telles quelles (confiance au premier usage, côté root). Il le fait dès que la première clé apparaît : `relais-maj-confiance.path` lance `relais-agent maj confiance` en root à chaque changement de `confiance.json`, et le `postinst` le lance une fois sur un boîtier déjà rattaché. La fenêtre où un compte `relais` déjà compromis gagnerait se réduit ainsi à l'instant entre la réception de la première clé et ce passage.
2. **Rotation.** Ensuite, à chaque passage (`maj confiance` comme `maj appliquer`), une clé de `confiance.json` entre seulement si elle porte une signature de rotation (charge `relais-cle-v1`, la même que pour l'agent) valide par une clé **déjà dans la copie de root**. L'agent garde cette signature avec la clé ; root la revérifie, le long d'une chaîne s'il le faut.
3. **Acceptation locale.** Une clé acceptée par un technicien sur la page web ou dans le menu ne vaut que pour l'agent : ces écrans tournent sous `relais`, qui pourrait simuler l'acceptation. Pour les mises à jour, le technicien la fait entrer **en root**, depuis le compte `tech` (root par `sudo`, authentifié par une clé ou un mot de passe distribués par le hub) :

   ```sh
   sudo relais-agent maj accepter SHA256:…
   ```

   L'empreinte complète est exigée (pas l'id) ; root la recalcule sur la clé publique lue dans `confiance.json` (de confiance ou en attente), après comparaison avec celle du hub.

Pourquoi `sudo` du compte `tech`, et pas la socket locale ou `relais-maj.path` : ces deux voies partent du compte `relais`, qui fabriquerait la demande. `sudo` est la seule action root qu'il ne peut pas forger.

Un script déposé à la main sur un boîtier par un technicien n'est pas signé ; il reste local, voir [`boitier.md`](boitier.md).
