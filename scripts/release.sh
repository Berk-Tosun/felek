#!/bin/sh
# Builds static felek binaries for every Linux architecture Go supports, into dist/.
# Run from a clean checkout of a tag: `felek version` reports the tag (e.g. v0.1.0).
# Then: gh release create <tag> dist/*
set -eu
cd "$(dirname "$0")/.."

rm -rf dist
mkdir dist
for arch in $(go tool dist list | sed -n 's|^linux/||p'); do
	echo "linux/$arch"
	GOOS=linux GOARCH=$arch CGO_ENABLED=0 \
		go build -trimpath -ldflags="-s -w" -o "dist/felek-linux-$arch" .
done
(cd dist && sha256sum felek-* >SHA256SUMS)
