#!/bin/sh
# Builds the real Forest server from this checkout and starts it on a fresh,
# throwaway database for the end-to-end tests. Nothing here leaves the machine.
set -eu
cd "$(dirname "$0")/.."
rm -rf .e2e-data
mkdir -p .e2e-data/data
(cd .. && CGO_ENABLED=0 go build -o web/.e2e-data/forest ./cmd/forest)
export FOREST_DEV=1
export FOREST_ADDR="127.0.0.1:${E2E_SERVER_PORT:-18206}"
export FOREST_DATA_DIR="$PWD/.e2e-data/data"
export FOREST_SETUP_CODE="${E2E_SETUP_CODE:-0A1B2-C3D4E-5F607-18293}"
exec ./.e2e-data/forest serve
