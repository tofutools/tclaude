#!/usr/bin/env bash
# Installs the Vibe harness for CI from scripts/ci/vibe/requirements.txt, which
# pins Vibe and its whole dependency tree by checksum. After a change of the
# version in requirements.in:
#
#   uv pip compile scripts/ci/vibe/requirements.in --universal \
#     --python-version 3.12 --generate-hashes --no-header \
#     -o scripts/ci/vibe/requirements.txt
#
# Vibe demands exact versions of what it uses, so no package in the list can be
# updated alone: renovate.json leaves the folder out.
#
# It makes a virtual environment of Vibe's own, as uv and pipx do, which is
# what tclaude's sandbox expects, and links `vibe` into <bin-dir>, a directory
# on PATH. A failed install is retried once, for an index that answers 404
# while a publish settles.
#
#   scripts/ci/install-vibe.sh <env-dir> <bin-dir>
set -euo pipefail

env="${1:?the directory for the virtual environment}"
bin="${2:?the directory on PATH to link vibe into}"
requirements="$(cd "$(dirname "${BASH_SOURCE[0]}")/vibe" && pwd)/requirements.txt"

rm -rf "$env"
python3 -m venv "$env"
install() {
  "$env/bin/python" -m pip install --quiet --disable-pip-version-check \
    --require-hashes --only-binary :all: -r "$requirements"
}
if ! install; then
  echo "Vibe install failed; retrying once in 30s" >&2
  sleep 30
  install
fi
mkdir -p "$bin"
ln -sf "$env/bin/vibe" "$bin/vibe"
"$bin/vibe" --version
