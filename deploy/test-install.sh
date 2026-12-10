#!/usr/bin/env bash
# Former name of the install test: the full test (package, APT repository,
# install.sh) is deploy/tests/install-conteneur.sh.
#
#   make agent && deploy/test-install.sh
set -euo pipefail
exec "$(dirname "$0")/tests/install-conteneur.sh" "$@"
