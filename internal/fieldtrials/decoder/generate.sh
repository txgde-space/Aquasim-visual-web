#!/bin/sh
set -eu
cd "$(dirname "$0")"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
CGO_ENABLED=0 GOOS=wasip1 GOARCH=wasm go build -trimpath -buildvcs=false -ldflags='-s -w -buildid=' -o "$tmp/guest.wasm" ./guest
gzip -nc "$tmp/guest.wasm" > "$tmp/guest.wasm.gz"
mv "$tmp/guest.wasm.gz" guest.wasm.gz
