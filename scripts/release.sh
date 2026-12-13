#!/bin/sh
# Builds the Go version of blipwatch for Mac, Linux and Windows into dist/, with a list of checksums.
# Usage: scripts/release.sh [VERSION]     (default: the current commit)
# Needs only Go: there is no C code, so every program is built from any of the three systems.
set -eu

cd "$(dirname "$0")/.."
version="${1:-$(git rev-parse --short HEAD)}"
out="dist"
rm -rf "$out"
mkdir -p "$out"

for target in darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64; do
    os="${target%/*}"
    arch="${target#*/}"
    name="blipwatch-$version-$os-$arch"
    [ "$os" = "windows" ] && name="$name.exe"
    CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" \
        go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$out/$name" ./cmd/blipwatch
    echo "built $out/$name"
done

(cd "$out" && shasum -a 256 blipwatch-* > SHA256SUMS)
echo "checksums in $out/SHA256SUMS"
