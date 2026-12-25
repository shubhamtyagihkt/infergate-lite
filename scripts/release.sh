#!/bin/sh
# Cross-compiles the release binaries and their checksums into dist/.
set -eu
rm -rf dist && mkdir dist
for target in darwin/amd64 darwin/arm64 linux/amd64 linux/arm64 windows/amd64 windows/arm64; do
	os=${target%/*} arch=${target#*/} ext=
	[ "$os" = windows ] && ext=.exe
	CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags="-s -w" -o "dist/infergate_${os}_${arch}${ext}" ./cmd/infergate
done
cd dist && sha256sum * > SHA256SUMS
