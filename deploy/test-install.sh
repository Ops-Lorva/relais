#!/usr/bin/env bash
# Ancien nom du test d'installation : le test complet (paquet, dépôt APT,
# install.sh) est deploy/tests/install-conteneur.sh.
#
#   make agent && deploy/test-install.sh
set -euo pipefail
exec "$(dirname "$0")/tests/install-conteneur.sh" "$@"
