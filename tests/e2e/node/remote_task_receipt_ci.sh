#!/usr/bin/env bash
# The v1279 owner is the published Linux Full binary, not a wire emulation.
set -euo pipefail
binary=$1
fixture=$(mktemp -d "$RUNNER_TEMP/receipt-owner.XXXXXX")
trap 'rm -rf "$fixture"' EXIT
asset=bezhands-full-linux-amd64.tar.gz
curl --fail --silent --show-error --location --retry 3 --max-time 60 \
  "https://github.com/megamen32/bezhands/releases/download/v1279/$asset" -o "$fixture/$asset"
(cd "$fixture" && printf '%s  %s\n' c4ccc75ad748f5b1012e24f0089300b5394e098f88c65a7279ad06388355ed7e "$asset" | sha256sum --check)
tar -xzf "$fixture/$asset" -C "$fixture" bin/gptadmin-node
echo 'Reading Tasks on the current non-voting Node'
python3 -B tests/e2e/node/peer_run.py "$binary" --protocol mcp --task-owner "$binary"
echo 'Reading Tasks on the v1279 non-voting Node'
python3 -B tests/e2e/node/peer_run.py "$binary" --protocol mcp --task-owner "$fixture/bin/gptadmin-node"
