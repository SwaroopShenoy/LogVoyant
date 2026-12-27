#!/bin/sh
# Builds the release archives and checksums into dist/. Usage: package.sh v0.1.0
set -eu
version="$1"
rm -rf dist
mkdir -p dist/build
for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
    os="${target%/*}" arch="${target#*/}" bin=logvoyant
    [ "$os" = windows ] && bin=logvoyant.exe
    CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -ldflags "-s -w -X main.version=$version" -o "dist/build/$bin" .
    cp LICENSE dist/build/
    if [ "$os" = windows ]; then
        (cd dist/build && zip -q "../logvoyant-$os-$arch.zip" "$bin" LICENSE)
    else
        tar -czf "dist/logvoyant-$os-$arch.tar.gz" -C dist/build "$bin" LICENSE
    fi
    rm "dist/build/$bin"
done
rm -rf dist/build
(cd dist && sha256sum logvoyant-* > checksums.txt)
