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

DLL_SHA=e5da8447dc2c320edc0fc52fa01885c103de8c118481f683643cacc3220dafce
if [ -n "${WINTUN_DLL:-}" ]; then
  cp "$WINTUN_DLL" cmd/svoy-app/wintun.dll
else
  ZIP="$OUT/wintun-0.14.1.zip"
  [ -f "$ZIP" ] || ZIP="$TMP/wintun.zip"
  [ -f "$ZIP" ] || curl -fsSL -o "$ZIP" https://www.wintun.net/builds/wintun-0.14.1.zip
  echo "$ZIP_SHA  $ZIP" | sha256sum -c - >/dev/null || { echo "wintun zip SHA256 mismatch"; exit 1; }
  unzip -p "$ZIP" wintun/bin/amd64/wintun.dll > cmd/svoy-app/wintun.dll
fi
echo "$DLL_SHA  cmd/svoy-app/wintun.dll" | sha256sum -c - >/dev/null || { echo "wintun.dll SHA256 mismatch"; exit 1; }

# Icon and version info for Svoy.exe.
if command -v x86_64-w64-mingw32-windres >/dev/null; then
  V4=$(echo "$VER" | tr . ,)
  cat > "$TMP/svoy.rc" <<RC
1 ICON "$PWD/cmd/svoy-app/icon.ico"
1 VERSIONINFO
FILEVERSION $V4
PRODUCTVERSION $V4
BEGIN
  BLOCK "StringFileInfo"
  BEGIN
    BLOCK "041904B0"
    BEGIN
      VALUE "CompanyName", "Svoy"
      VALUE "FileDescription", "Svoy"
      VALUE "FileVersion", "$VER"
      VALUE "ProductName", "Svoy"
      VALUE "ProductVersion", "$VER"
      VALUE "OriginalFilename", "Svoy.exe"
    END
  END
  BLOCK "VarFileInfo"
  BEGIN
    VALUE "Translation", 0x419, 1200
  END
END
RC
  if command -v llvm-rc >/dev/null; then
    llvm-rc -no-preprocess -l 0x419 -fo "$TMP/svoy.res" "$TMP/svoy.rc"
    x86_64-w64-mingw32-windres -J res -O coff -i "$TMP/svoy.res" -o cmd/svoy-app/rsrc_windows_amd64.syso
  else
    x86_64-w64-mingw32-windres --preprocessor=cat -O coff -i "$TMP/svoy.rc" -o cmd/svoy-app/rsrc_windows_amd64.syso
  fi
elif command -v go-winres >/dev/null; then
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
