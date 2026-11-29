#!/usr/bin/env bash
# Builds Svoy.exe (Windows app) and publishes it to the admin downloads.
# Usage: PUBKEY=<base64 ed25519 public key> ./deploy/build-windows.sh [version]
# Needs: Go 1.24+, curl, unzip. Run from the repo root.
set -euo pipefail
VER="${1:-$(date +%Y.%m.%d.%H%M)}"
PUBKEY="${PUBKEY:-U4DKAmsfcQj0fMalPCvLWWemZGVuWz6HKy5SDT6/c98=}"
ZIP_SHA=07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51
OUT="${OUT:-/var/lib/svoy-admin/dl}"
TMP=$(mktemp -d); trap 'rm -rf "$TMP"' EXIT

ZIP="$OUT/wintun-0.14.1.zip"
[ -f "$ZIP" ] || ZIP="$TMP/wintun.zip"
[ -f "$ZIP" ] || curl -fsSL -o "$ZIP" https://www.wintun.net/builds/wintun-0.14.1.zip
echo "$ZIP_SHA  $ZIP" | sha256sum -c - >/dev/null || { echo "wintun zip SHA256 mismatch"; exit 1; }
unzip -p "$ZIP" wintun/bin/amd64/wintun.dll > cmd/svoy-app/wintun.dll

# Icon and version info for Svoy.exe (optional tool).
if command -v go-winres >/dev/null; then
  (cd cmd/svoy-app && go-winres simply --arch amd64 --icon icon.png --product-name "Svoy" \
     --file-description "Svoy" --product-version "$VER" --file-version "$VER" --copyright "Svoy")
fi

GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath \
  -ldflags "-s -w -H windowsgui -X main.pubKeyB64=$PUBKEY -X main.version=$VER" \
  -o "$TMP/Svoy.exe" ./cmd/svoy-app
rm -f cmd/svoy-app/wintun.dll cmd/svoy-app/*.syso
mkdir -p "$OUT"; install -m 0644 "$TMP/Svoy.exe" "$OUT/Svoy.exe"
sha256sum "$OUT/Svoy.exe"
echo "published $OUT/Svoy.exe version $VER"
