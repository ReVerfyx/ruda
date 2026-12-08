#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

VERSION="${RUDA_VERSION:-1.0.0}"
OUT="dist/release"
OUT_ABS="$(pwd)/$OUT"
rm -rf "$OUT"
mkdir -p "$OUT"

build_target() {
  os="$1"; arch="$2"; ext=""; [ "$os" = windows ] && ext=".exe"
  dir="$OUT/ruda-$os-$arch"
  mkdir -p "$dir"
  echo "building $os/$arch"
  GOOS="$os" GOARCH="$arch" CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$dir/rudad$ext" ./cmd/rudad
  GOOS="$os" GOARCH="$arch" CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$dir/rudacli$ext" ./cmd/rudacli
  GOOS="$os" GOARCH="$arch" CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$dir/rudaminer$ext" ./cmd/rudaminer
  GOOS="$os" GOARCH="$arch" CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$dir/ruda-miner$ext" ./cmd/rudacpu
  GOOS="$os" GOARCH="$arch" CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$dir/rudapool$ext" ./cmd/rudapool
  cp README.md "$dir/README.md"
  if [ "$os" = windows ]; then
    (cd "$dir" && zip -q -r "$OUT_ABS/ruda-miner-windows-$arch.zip" .)
  elif [ "$os" = linux ] && { [ "$arch" = amd64 ] || [ "$arch" = arm64 ]; }; then
    tar -C "$dir" -czf "$OUT/ruda-miner-linux-$arch.tar.gz" ruda-miner
    tar -C "$dir" -czf "$OUT/ruda-node-linux-$arch.tar.gz" rudad rudacli rudaminer ruda-miner rudapool README.md
  else
    tar -C "$dir" -czf "$OUT/ruda-node-$os-$arch.tar.gz" .
  fi
}

build_target linux amd64
build_target linux arm64
build_target windows amd64
build_target darwin amd64
build_target darwin arm64

cp install.sh install.ps1 "$OUT/"
find "$OUT" -maxdepth 1 -mindepth 1 -type d -name 'ruda-*' -exec rm -rf {} +
(cd "$OUT" && sha256sum *.tar.gz *.zip > SHA256SUMS.txt)

tar --exclude=.git --exclude=bin --exclude=dist --exclude=tg/config.env --exclude=tg/__pycache__ \
  --exclude=tg/nft_data --exclude='*.db' --exclude=secrets -czf "$OUT/ruda-src-$VERSION.tar.gz" .
echo "release artifacts in $OUT"
ls -lh "$OUT"
