# Installer l'agent sur un boîtier

Binaires : `bin/relais-agent-linux-arm64` (Pi 4/5, OS 64 bits), `bin/relais-agent-linux-armv7` (OS 32 bits), `bin/relais-agent-linux-amd64`. Produits par `make agent`, empreintes dans `bin/SHA256SUMS`.

## 1. Binaire

Les binaires de chaque version sont publiés, avec `SHA256SUMS`, dans les [Releases GitHub](https://github.com/Ops-Lorva/relais/releases) du dépôt, sous le tag `agent-X.Y.Z`. La version de l'agent est indépendante de celle du hub (tags `hub-X.Y.Z`).

```sh
V=0.1.0
for f in relais-agent-linux-arm64 SHA256SUMS; do
  curl -fLO "https://github.com/Ops-Lorva/relais/releases/download/agent-$V/$f"
done
```

```sh
sha256sum -c SHA256SUMS --ignore-missing
sudo install -m 0755 relais-agent-linux-arm64 /usr/local/bin/relais-agent
relais-agent version
```

## 2. Utilisateur et dossier d'état

```sh
sudo useradd --system --home-dir /var/lib/relais --shell /usr/sbin/nologin --groups dialout relais
sudo install -d -o relais -g relais -m 0700 /var/lib/relais
```

## 3. Appairage

Code créé dans le hub (Boîtiers → Ajouter), valable 24 h, une seule fois :

```sh
sudo -u relais RELAIS_AGENT_STATE_DIR=/var/lib/relais relais-agent appairer --hub https://relais.example.com --code XXXX-XXXX
```

Option : `--nom-hote <nom>` (par défaut le nom d'hôte du système). L'identité est écrite dans `/var/lib/relais/agent.json` (0600). Un nouvel appairage garde les IDs des ports.

## 4. Service

```sh
sudo install -m 0644 deploy/relais-agent.service /etc/systemd/system/relais-agent.service
sudo systemctl daemon-reload
sudo systemctl enable --now relais-agent
journalctl -u relais-agent -f
```

`jeton refusé, réappairage nécessaire` dans le journal : le boîtier a été révoqué ou le jeton perdu, refaire l'étape 3 puis `sudo systemctl restart relais-agent`.

## 5. Diagnostic

```sh
sudo -u relais RELAIS_AGENT_STATE_DIR=/var/lib/relais relais-agent ports
```

Liste les adaptateurs USB série vus (`/dev/serial/by-id`, `ttyUSB*`, `ttyACM*`) et leur ID `consoleN`. Un ID reste attaché au même adaptateur, même rebranché sur un autre port USB. Vitesse fixe : 9600 bauds, 8N1.

Réglages reçus du hub : `/var/lib/relais/reglages.json` (stockés, pas encore appliqués).
