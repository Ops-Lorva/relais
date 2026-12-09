# Paquet `relais-agent` et dépôt APT

L'agent du boîtier est livré en paquet Debian `relais-agent` (amd64, arm64, armhf), publié de deux façons à chaque tag `agent-X.Y.Z` :

- dans la Release GitHub : `relais-agent_X.Y.Z_<arch>.deb`, à côté des binaires et de `SHA256SUMS` ;
- dans un dépôt APT signé, sur GitHub Pages : `https://ops-lorva.github.io/relais/apt`, suite `stable`, composant `main`.

`deploy/install.sh` installe le paquet depuis le dépôt APT, signé par la clé d'empreinte `C1E6F249803D71AE53EF48984CD4905480CADF3A` (ed25519, valable 3 ans, expire le 2029-12-02). `--source release` prend à la place le `.deb` de la Release `agent-*` demandée (ou la dernière, jamais une `hub-*`) et vérifie sa somme ; si l'empreinte `EMPREINTE_APT` du script était vide, ce serait le comportement par défaut et `--source apt` serait refusé.

Le dépôt APT est aussi ce qui authentifie un paquet hors d'`apt` : le hub n'importe un paquet d'une Release `agent-*` (Réglages › Boîtiers › Versions) que s'il a l'empreinte que donne `Packages`, lui-même authentifié par `InRelease`, signé par la clé figée dans le binaire (`internal/depotapt`) ; l'aide root de mise à jour fait de même pour le paquet de la version courante qu'elle garde pour un retour arrière. `SHA256SUMS`, non signé, n'est plus lu par le hub ni par l'agent. Une version doit donc être dans le dépôt APT (`agent.sh --apt`) avant d'être récupérée par un hub. Un auto-hébergeur qui publie ses paquets dans son propre dépôt APT signé donne `RELAIS_AGENT_APT_URL` et `RELAIS_AGENT_APT_KEY_FILE` au hub et, par un complément de `relais-maj.service`, au boîtier.

## Contenu du paquet

| Fichier | Rôle |
|---|---|
| `/usr/bin/relais-agent` | l'agent (binaire Go statique) |
| `/usr/lib/systemd/system/relais-agent.service` | `deploy/relais-agent.service`, copiée telle quelle |
| `/usr/lib/systemd/system/relais-systeme.{service,path}` | aide root à usage unique, déclenchée par `/var/lib/relais/systeme/demande.json` |
| `/usr/lib/systemd/system/relais-garde.service`, `/usr/lib/relais/garde.nft` | garde du Wi‑Fi de gestion : table `inet relais-garde`, chargée avant NetworkManager et sans l'aide système, qui ne laisse sortir `wlan0` que vers internet, jamais vers les réseaux privés ni les tunnels (le point d'accès partagé met `ip_forward` à 1) |
| `/usr/lib/systemd/system/relais-parefeu.service` | recharge la table `inet relais` (dernière demande appliquée, `/etc/relais/parefeu.nft`) après un `restart` ou un `reload` de `nftables.service`, dont la configuration commence par `flush ruleset` |
| `/usr/lib/systemd/system/relais-shell.socket`, `relais-shell@.service` | shell du navigateur : socket `/run/relais-shell/shell.sock` (`root:relais`, 0660, `Accept=yes`, quatre connexions au plus) ; chaque connexion de l'agent lance `relais-agent shell-pty` sous `relais-shell`, avec le bac à sable de l'agent et ses capacités réseau sauf `CAP_NET_ADMIN`, sans accès à `/var/lib/relais` ni `/run/relais` |
| `/usr/lib/systemd/system/relais-web.socket`, `relais-web@.service` | écran web : socket `/run/relais-web/web.sock` (`root:relais`, 0660, `Accept=yes`, deux connexions au plus) ; chaque connexion de l'agent lance `relais-agent ecran-web` sous `relais-web`, sans capacité, sans accès à `/var/lib/relais`, `/run/relais` ni au tunnel, mémoire plafonnée à 512 Mo, profil du navigateur dans le `/tmp` privé de l'instance |
| `/usr/share/polkit-1/rules.d/50-relais.rules` | NetworkManager sans root, pour l'utilisateur `relais` seulement |
| `/usr/lib/udev/rules.d/70-relais-console.rules` | adaptateurs USB série : groupe `dialout`, lien `/dev/relais/<numéro de série>` |
| `/usr/lib/modules-load.d/relais.conf` | module `wireguard` |
| `/etc/ssh/sshd_config.d/50-relais.conf` | SSH par clé distribuée par le hub, `tech` dans le menu ; la connexion est remontée au hub sous l'identité anonyme « tech (SSH) » (le boîtier ne sait pas de façon fiable quelle clé l'a ouverte) |
| `/etc/sudoers.d/relais` | `tech` administrateur sans mot de passe ; groupe `relais-tech` : `sudo -u relais relais-agent technicien`, rien d'autre (0440) |
| `/etc/apt/apt.conf.d/52relais-unattended` | mises à jour automatiques : sécurité Debian seulement |

Dépendances : `network-manager`, `nftables`, `wireguard-tools`, `tshark`, `nmap`, `iputils-ping`, `traceroute`, `openssh-server`, `sudo`, `polkitd`, `iw`, `unattended-upgrades`. Recommandés : `systemd-timesyncd`, `chromium`, `tigervnc-standalone-server` (onglet Web du hub) ; `install.sh` les installe.

À l'installation (`postinst`) : comptes `relais` (service, groupes `dialout` et `relais-tech`), `tech` (techniciens, `/bin/bash`, mot de passe verrouillé jusqu'à `install.sh`), `relais-script` (sans shell), `relais-web` (sans shell, écran web), `relais-shell` (sans shell de connexion ; retiré des groupes `relais` et `relais-tech` s'il y était) ; dossiers `/var/lib/relais` (0700), `/var/lib/relais-shell` (0700 `relais-shell`), `/var/lib/relais/systeme`, `/srv/relais/echange` (`2770 relais:relais-tech`) et le lien `~tech/echange` ; `relais-garde.service`, `relais-parefeu.service`, `relais-shell.socket`, `relais-web.socket`, `relais-agent.service` et `relais-systeme.path` activés.

Une installation manuelle antérieure (binaire `/usr/local/bin/relais-agent`, unité `/etc/systemd/system/relais-agent.service`, règle sudo `/etc/sudoers.d/relais-agent` du jalon 2) se reprend en relançant `install.sh` (dépôt APT ou `--deb`) : ces fichiers sont renommés `.avant-paquet`, l'état `/var/lib/relais` est gardé tel quel. La déclaration `/etc/modules-load.d/relais.conf` du jalon 2 (même contenu que celle du paquet) reste en place.

`install.sh --technicien <compte>` ajoute un compte du boîtier au groupe `relais-tech`. Le code d'appairage passe à l'agent par son entrée standard (`--code-stdin`) ; donné par `RELAIS_PAIRING_CODE` plutôt que `--code`, il n'apparaît jamais dans `ps`.

Retrait (`apt-get remove`) comme purge gardent `/var/lib/relais`, `/etc/relais`, `/srv/relais` et les comptes : un boîtier réinstallé garde son identité, son appairage et ses secrets. Sans le paquet, la garde du Wi‑Fi de gestion n'est plus chargée au démarrage : le retrait et la purge descendent la connexion `relais-wifi` et coupent son montage automatique, sans la supprimer ; l'agent réinstallé la repose.

## Construire et tester

```sh
make agent
scripts/paquet.sh 0.3.0 arm64 bin/relais-agent-linux-arm64      # -> dist/relais-agent_0.3.0_arm64.deb
scripts/paquet.sh 0.3.0 armhf bin/relais-agent-linux-armv7
deploy/tests/install-conteneur.sh
```

`deploy/tests/install-conteneur.sh` lance `shellcheck`, puis un conteneur `debian:trixie` jetable (sans systemd) : construction des trois paquets, `lintian`, reprise d'une installation manuelle, comptes et dossiers, module `wireguard`, `relais-agent technicien` par `sudo`, code d'appairage par l'entrée standard, `sshd -t`, `visudo -c`, deuxième passage sans changement, paquet d'une Release (somme vérifiée), dépôt APT signé par une clé de test et servi en local (empreinte fausse et dépôt altéré refusés), retrait et purge qui gardent l'état. `RELAIS_TEST_LINTIAN=0` saute `lintian`.

Dépôt APT à la main (clé de test) :

```sh
APT_GPG_KEY="$(gpg --armor --export-secret-keys <empreinte>)" scripts/depot-apt.sh /chemin/apt dist/*.deb
```

Le dossier garde les versions déjà publiées ; une version publiée ne change jamais (`depot-apt.sh` refuse un même nom de paquet au contenu différent).

## Publication

Les versions sont construites hors GitHub Actions, avec les étapes de `.github/workflows/release-agent.yml` (gardé, lançable à la main), pour chaque tag `agent-X.Y.Z` :

1. `build` : trois binaires, trois `.deb`, `SHA256SUMS`, Release GitHub ;
2. `apt` : récupère la branche `gh-pages` (créée vide à la première fois), ajoute les paquets sous `apt/pool/`, refait et signe les index (`scripts/depot-apt.sh`), pousse sur `gh-pages`.

Le job `apt` vérifie que la clé du secret est celle dont `deploy/install.sh` fige l'empreinte, et celle de `deploy/apt/relais.asc`. Sans le secret `APT_GPG_KEY`, il s'arrête sur un avertissement : la Release est publiée, le dépôt reste tel quel.

## Ouvrir le dépôt APT (à faire une fois, SRE)

1. **Clé de signature**, sur un poste de confiance, hors du dépôt :

   ```sh
   export GNUPGHOME="$(mktemp -d)"
   gpg --quick-gen-key 'Relais APT <adresse de contact>' ed25519 sign 3y
   gpg --list-secret-keys --with-colons | awk -F: '$1 == "fpr" { print $10; exit }'   # empreinte
   gpg --armor --export-secret-keys <empreinte> > relais-apt-privee.asc
   gpg --armor --export <empreinte> > relais.asc
   ```

   Une phrase de passe est recommandée. Ne pas ajouter de sous-clé : `install.sh` n'accepte qu'une clé, celle de l'empreinte figée.

2. **Coffre** : déposer `relais-apt-privee.asc`, la phrase de passe et l'empreinte au coffre de l'équipe, puis effacer `GNUPGHOME`.

3. **Secrets GitHub Actions** du dépôt `Ops-Lorva/relais` (ou de l'organisation, limités à ce dépôt) :
   - `APT_GPG_KEY` : contenu de `relais-apt-privee.asc` ;
   - `APT_GPG_PASSPHRASE` : la phrase de passe (à omettre si la clé n'en a pas).

4. **Commit avant le tag** : `relais.asc` dans `deploy/apt/relais.asc`, et l'empreinte (40 caractères hexadécimaux, majuscules) dans `deploy/install.sh` :

   ```sh
   EMPREINTE_APT=0123456789ABCDEF0123456789ABCDEF01234567
   ```

   Dès que ce commit est sur `main`, `install.sh` passe par le dépôt APT : pousser le tag `agent-X.Y.Z` juste après, et vérifier la publication.

5. **GitHub Pages** : Settings → Pages → Source « Deploy from a branch », branche `gh-pages`, dossier `/ (root)`. La branche existe après la première exécution du job `apt` ; le dépôt est alors servi sur `https://ops-lorva.github.io/relais/apt/`.

6. **Vérification**, dans un conteneur Debian 13 propre :

   ```sh
   docker run --rm -it debian:trixie sh -c 'apt-get update && apt-get install -y curl &&
     curl -fsSL https://raw.githubusercontent.com/Ops-Lorva/relais/agent-X.Y.Z/deploy/install.sh |
     sh -s -- --non-interactif --sans-appairage --sans-systemd'
   ```

**Changer de clé** : nouvelle clé, nouveaux secrets, nouveaux `relais.asc` et `EMPREINTE_APT` dans le même commit, puis un tag. Les boîtiers déjà installés gardent l'ancienne clé dans `/etc/apt/keyrings/relais.asc` : relancer `install.sh` sur chacun pour poser la nouvelle (l'agent se met à jour par le hub, pas par APT).
