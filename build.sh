#!/bin/sh
# Build the daemon for every system from this one (Linux) computer.  usage: ./build.sh 0.1.0
# Writes dist/: zod-daemon_<os>_<arch>[.exe], checksums.txt, install.sh, install.ps1. Needs Go; nothing else (no C compiler: CGO is off).
set -eu
version="${1:?usage: ./build.sh <version, for example 0.1.0>}"
cd "$(dirname "$0")"
go vet ./... && go test -count=1 ./...
rm -rf dist && mkdir dist
for t in linux/amd64 linux/arm64 darwin/arm64 darwin/amd64 windows/amd64; do
  os="${t%/*}"; arch="${t#*/}"; ext=""; [ "$os" = windows ] && ext=".exe"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -ldflags "-s -w -X main.Version=$version" -o "dist/zod-daemon_${os}_${arch}${ext}" .
  echo "built $os/$arch"
done
cp install.sh install.ps1 dist/
(cd dist && sha256sum zod-daemon_* > checksums.txt && cat checksums.txt)
