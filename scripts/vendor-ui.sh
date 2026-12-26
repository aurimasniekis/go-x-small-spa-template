#!/bin/sh
# Packs a checkout of ts-x-ui into web/vendor. The file is named after its
# content, because pnpm does not notice a changed file under the same name.
set -eu
cd "$(dirname "$0")/.."
root=$PWD
ui=${1:?usage: scripts/vendor-ui.sh path/to/ts-x-ui}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
(cd "$ui" && pnpm run build && pnpm pack --pack-destination "$tmp") >/dev/null
hash=$(tar -xOzf "$tmp"/*.tgz | cksum | cut -d' ' -f1)
mkdir -p "$root/web/vendor"
rm -f "$root"/web/vendor/ts-x-ui-*.tgz
cp "$tmp"/*.tgz "$root/web/vendor/ts-x-ui-$hash.tgz"
cd "$root/web"
pnpm add "@aurimasniekis/ts-x-ui@file:./vendor/ts-x-ui-$hash.tgz"
