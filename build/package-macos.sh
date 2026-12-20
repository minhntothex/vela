#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."

version=$(cat build/version.txt)
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "Invalid Vela version" >&2; exit 1; }
export MACOSX_DEPLOYMENT_TARGET=14.0
pnpm --dir frontend build

mkdir -p build/out
stage=$(mktemp -d build/out/package.XXXXXX)
trap 'rm -rf "$stage"' EXIT
app="$stage/image/Vela.app/Contents"
mkdir -p "$app/MacOS" "$app/Resources"
go build -mod=readonly -tags production -trimpath \
  -ldflags="-s -w -extldflags=-mmacosx-version-min=$MACOSX_DEPLOYMENT_TARGET" \
  -o "$app/MacOS/Vela" ./cmd/desktop

# Each ICNS chunk has a four-byte type and a big-endian size including its header.
chunk() {
  printf '%s' "$1"
  printf '%08x' "$((8 + $(stat -f %z "$2")))" | /usr/bin/xxd -r -p
  cat "$2"
}
for size in 16 32 64 128 256 512 1024; do
  sips -Z "$size" build/appicon.png --out "$stage/$size.png" >/dev/null
done
{
  chunk icp4 "$stage/16.png"
  chunk ic11 "$stage/32.png"
  chunk icp5 "$stage/32.png"
  chunk ic12 "$stage/64.png"
  chunk ic07 "$stage/128.png"
  chunk ic13 "$stage/256.png"
  chunk ic08 "$stage/256.png"
  chunk ic14 "$stage/512.png"
  chunk ic09 "$stage/512.png"
  chunk ic10 "$stage/1024.png"
} > "$stage/icons"
chunk icns "$stage/icons" > "$app/Resources/Vela.icns"
cat > "$app/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleIdentifier</key><string>dev.vela.app</string>
  <key>CFBundleName</key><string>Vela</string>
  <key>CFBundleExecutable</key><string>Vela</string>
  <key>CFBundleIconFile</key><string>Vela.icns</string>
  <key>CFBundleShortVersionString</key><string>$version</string>
  <key>CFBundleVersion</key><string>$version</string>
  <key>LSMinimumSystemVersion</key><string>$MACOSX_DEPLOYMENT_TARGET</string>
  <key>NSHighResolutionCapable</key><true/>
</dict>
</plist>
EOF
plutil -lint "$app/Info.plist"
codesign --force --sign - "$stage/image/Vela.app"
codesign --verify --strict "$stage/image/Vela.app"
if [[ ${1:-} != --app-only ]]; then
  ln -s /Applications "$stage/image/Applications"
  hdiutil create -format UDZO -volname Vela -srcfolder "$stage/image" "$stage/Vela.dmg"
  hdiutil verify -quiet "$stage/Vela.dmg"
  mv "$stage/Vela.dmg" build/out/
fi
if [[ -e build/out/Vela.app ]]; then mv build/out/Vela.app "$stage/previous.app"; fi
mv "$stage/image/Vela.app" build/out/
echo "Packaged Vela $version in build/out"
