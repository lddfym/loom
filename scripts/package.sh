#!/usr/bin/env bash
# Build a self-contained release from a fixed list of deployable files.
set -euo pipefail
if (( $# > 1 )); then
    echo "usage: $0 [output-directory]" >&2
    exit 2
fi
root=$(cd "$(dirname "$0")/.." && pwd)
out=${1:-"$root/dist"}
mkdir -p "$out"
out=$(cd "$out" && pwd)
cd "$root"
name="loom-$(go env GOOS)-$(go env GOARCH)"
stage=$(mktemp -d "$out/.package.XXXXXXXX")
trap 'rm -rf -- "$stage"' EXIT
release="$stage/$name"
mkdir -p "$release/bin" "$release/web"
CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o "$release/bin/" \
    ./cmd/loom-server ./cmd/loom-runtime ./cmd/loom-storage
cp -P web/*.html web/*.js web/*.css "$release/web/"
cp deploy/nginx.conf "$release/nginx.conf"
if find "$release/web" -type l -print -quit | grep -q .; then
    echo "web assets cannot contain symbolic links" >&2
    exit 1
fi
cp scripts/review-link.py "$release/bin/"
cp docs/guides/DEPLOY.md "$release/README.md"
tar -czf "$stage/$name.tar.gz" -C "$stage" "$name"
mv -f "$stage/$name.tar.gz" "$out/$name.tar.gz"
printf '%s\n' "$out/$name.tar.gz"
