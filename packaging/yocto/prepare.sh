#!/bin/sh
# Run from the repository root with a new recipe directory as argument.
set -eu
dest=${1:?pass a new layer recipe directory}
mkdir -p "$(dirname "$dest")"
mkdir "$dest"
src="$dest/files/rtsptoweb/src/github.com/deepch/RTSPtoWeb"
mkdir -p "$src"
git archive --format=tar -o "$dest/source.tar" HEAD
tar xf "$dest/source.tar" -C "$src"
rm "$dest/source.tar"
(
    cd "$src"
    go mod download
    go mod verify
    go mod vendor
)
cp packaging/yocto/rtsptoweb_git.bb "$dest/"
git rev-parse HEAD > "$dest/REVISION"
