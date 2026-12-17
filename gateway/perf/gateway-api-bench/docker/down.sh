#!/bin/bash
# Stops and removes the Docker approach's containers and the controller's data volume.
# Keeps docker/.state (credential, certificate, key); delete that folder to start over.
source "$(dirname "$0")/env.sh"
set -euo pipefail
compose down -v
