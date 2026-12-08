#!/usr/bin/env bash
# RudaMiner one-command installer.
# Usage: curl -fsSL https://raw.githubusercontent.com/ReVerfyx/ruda/main/install.sh | bash -s -- -u R...
set -euo pipefail

REPO="${RUDA_REPO:-ReVerfyx/ruda}"
VERSION="${RUDA_VERSION:-latest}"
ADDRESS="${RUDA_ADDRESS:-}"
POOL="${RUDA_POOL:-pool.ruda.work.gd:3333}"
THREADS="${RUDA_THREADS:-}"
DAEMON=0
PREFIX="${RUDA_PREFIX:-$HOME/.local/bin}"

usage() {
  cat <<'USAGE'
RudaMiner installer

  -u ADDRESS   Ruda address for rewards (required, starts with R)
  -o HOST:PORT pool address (default: pool.ruda.work.gd:3333)
  -t THREADS   CPU threads (default: all cores)
  -d           install as a background service (Linux/systemd, root)
  -h           help

Examples:
  curl -fsSL https://raw.githubusercontent.com/ReVerfyx/ruda/main/install.sh | bash -s -- -u R...
  curl -fsSL https://raw.githubusercontent.com/ReVerfyx/ruda/main/install.sh | bash -s -- -u R... -t 4
USAGE
}

while getopts ":u:o:t:dh" opt; do
  case "$opt" in
    u) ADDRESS="$OPTARG" ;;
    o) POOL="$OPTARG" ;;
    t) THREADS="$OPTARG" ;;
    d) DAEMON=1 ;;
    h) usage; exit 0 ;;
    *) usage; exit 2 ;;
  esac
done

if [ -z "$ADDRESS" ]; then
  echo "RudaMiner: укажи адрес: -u R..." >&2
  usage
  exit 2
fi

case "$(uname -s)" in
  Linux) OS=linux ;;
  Darwin) OS=darwin ;;
  *) echo "RudaMiner: поддерживаются Linux и macOS; для Windows скачай .zip" >&2; exit 1 ;;
esac
case "$(uname -m)" in
  x86_64|amd64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) echo "RudaMiner: архитектура $(uname -m) не поддерживается" >&2; exit 1 ;;
esac

if [ -z "$THREADS" ]; then
  THREADS="$(getconf _NPROCESSORS_ONLN 2>/dev/null || echo 1)"
fi

ASSET="ruda-miner-${OS}-${ARCH}.tar.gz"
BASE="https://github.com/${REPO}/releases"
if [ "$VERSION" = "latest" ]; then
  URL="${BASE}/latest/download/${ASSET}"
  SUM_URL="${BASE}/latest/download/SHA256SUMS.txt"
else
  URL="${BASE}/download/${VERSION}/${ASSET}"
  SUM_URL="${BASE}/download/${VERSION}/SHA256SUMS.txt"
fi

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

echo "RudaMiner: скачиваю ${ASSET}"
if command -v curl >/dev/null 2>&1; then
  curl -fL --retry 3 --connect-timeout 15 "$URL" -o "$TMP/$ASSET"
  curl -fsL --retry 3 --connect-timeout 15 "$SUM_URL" -o "$TMP/SHA256SUMS.txt" || true
elif command -v wget >/dev/null 2>&1; then
  wget -O "$TMP/$ASSET" "$URL"
  wget -O "$TMP/SHA256SUMS.txt" "$SUM_URL" || true
else
  echo "RudaMiner: нужен curl или wget" >&2; exit 1
fi

if [ -s "$TMP/SHA256SUMS.txt" ]; then
  EXPECTED="$(awk -v f="$ASSET" '$2==f || $2=="*"f {print $1}' "$TMP/SHA256SUMS.txt" | head -1)"
  if [ -n "$EXPECTED" ]; then
    if command -v sha256sum >/dev/null 2>&1; then
      ACTUAL="$(sha256sum "$TMP/$ASSET" | awk '{print $1}')"
    else
      ACTUAL="$(shasum -a 256 "$TMP/$ASSET" | awk '{print $1}')"
    fi
    if [ "$ACTUAL" != "$EXPECTED" ]; then
      echo "RudaMiner: SHA-256 не совпал, установка остановлена" >&2
      exit 1
    fi
    echo "RudaMiner: SHA-256 OK"
  fi
fi

tar -xzf "$TMP/$ASSET" -C "$TMP"
BIN="$(find "$TMP" -type f -name 'ruda-miner' -perm -u+x | head -1)"
if [ -z "$BIN" ]; then
  BIN="$(find "$TMP" -type f -name 'ruda-miner' | head -1)"
fi
if [ -z "$BIN" ]; then
  echo "RudaMiner: в архиве нет ruda-miner" >&2; exit 1
fi

mkdir -p "$PREFIX"
install -m 0755 "$BIN" "$PREFIX/ruda-miner"
echo "RudaMiner: установлен в $PREFIX/ruda-miner"

CMD=("$PREFIX/ruda-miner" -o "$POOL" -u "$ADDRESS" -t "$THREADS")
if [ "$DAEMON" = "1" ]; then
  if [ "$(id -u)" != "0" ]; then
    echo "RudaMiner: -d требует root (sudo). Запускаю в фоне без systemd." >&2
    nohup "${CMD[@]}" >"$HOME/ruda-miner.log" 2>&1 &
    echo "RudaMiner: PID $!; лог $HOME/ruda-miner.log"
    exit 0
  fi
  cat >/etc/systemd/system/ruda-miner.service <<UNIT
[Unit]
Description=RudaMiner CPU
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=$PREFIX/ruda-miner -o $POOL -u $ADDRESS -t $THREADS
Restart=always
RestartSec=8
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
UNIT
  systemctl daemon-reload
  systemctl enable --now ruda-miner
  echo "RudaMiner: сервис ruda-miner запущен"
  systemctl --no-pager --lines=8 status ruda-miner || true
  exit 0
fi

echo "RudaMiner: запускаю. Остановка — Ctrl+C."
exec "${CMD[@]}"
