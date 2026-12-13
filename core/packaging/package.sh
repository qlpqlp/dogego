#!/usr/bin/env bash
# Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
# SPDX-License-Identifier: MIT
#
# Build DogeGo installers for macOS (.app + .dmg) or Linux (.deb, .rpm, AppImage).
# Run on the target OS from the DogeGo directory (native tools: hdiutil/iconutil on
# macOS; nfpm and appimagetool on Linux). Windows uses packaging/package.ps1.
#
#   packaging/package.sh                 package for this OS/arch (builds a pure-Go binary)
#   BIN=dist/dogego-linux-amd64 packaging/package.sh   package a prebuilt (CGO) binary
#
# Environment:
#   GOARCH            amd64 | arm64 (default: go env GOARCH)
#   BIN               prebuilt dogego binary; empty = go build with CGO_ENABLED=0
#   DIST              output root (default: dist)
#   MAINTAINER        Linux package maintainer ("Name <contact>")
#   APPIMAGETOOL      path to appimagetool (default: appimagetool on PATH)
#   REQUIRE_APPIMAGE  1 = fail when appimagetool is missing (CI)
#   MACOS_SIGN_IDENTITY  "Developer ID Application: ..." (optional; default ad-hoc)
#   MACOS_NOTARY_PROFILE notarytool keychain profile (optional; needs a real identity)
set -euo pipefail
cd "$(dirname "$0")/.."

GOOS_HOST="$(go env GOOS)"
ARCH="${GOARCH:-$(go env GOARCH)}"
DIST="${DIST:-dist}"
WORK="$DIST/work"
PKGTOOL="go run ./packaging/tools/pkgtool"
VERSION="$($PKGTOOL version)"
NUMVER="$($PKGTOOL version -numeric)"
ART="$WORK/art"

case "$GOOS_HOST" in
  darwin) PLATFORM=macos; RAWNAME="dogego-darwin-$ARCH" ;;
  linux) PLATFORM=linux; RAWNAME="dogego-linux-$ARCH" ;;
  *) echo "package.sh: run on macOS or Linux (Windows: packaging/package.ps1)" >&2; exit 2 ;;
esac
OUT="$DIST/$PLATFORM"
mkdir -p "$OUT" "$WORK"

if [ -z "${BIN:-}" ]; then
  BIN="$WORK/$RAWNAME"
  echo "==> go build $BIN (CGO_ENABLED=0; release CI uses the CGO Raccoon-G build)"
  CGO_ENABLED=0 GOARCH="$ARCH" go build -trimpath -buildvcs=true -ldflags="-s -w" -o "$BIN" ./cmd/dogego
fi
[ -x "$BIN" ] || chmod +x "$BIN"
cp "$BIN" "$OUT/$RAWNAME"

echo "==> artwork ($VERSION)"
$PKGTOOL images -out "$ART"

package_macos() {
  local app="$WORK/macos-$ARCH/DogeGo.app"
  rm -rf "$WORK/macos-$ARCH"
  mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
  cp "$BIN" "$app/Contents/MacOS/dogego"
  chmod 755 "$app/Contents/MacOS/dogego"
  sed -e "s/@VERSION@/$VERSION/g" -e "s/@NUMVER@/$NUMVER/g" packaging/macos/Info.plist > "$app/Contents/Info.plist"
  printf 'APPL????' > "$app/Contents/PkgInfo"

  local iconset="$WORK/macos-$ARCH/dogego.iconset"
  mkdir -p "$iconset"
  for s in 16 32 128 256 512; do
    cp "$ART/icons/dogego-$s.png" "$iconset/icon_${s}x${s}.png"
    cp "$ART/icons/dogego-$((s * 2)).png" "$iconset/icon_${s}x${s}@2x.png"
  done
  iconutil -c icns "$iconset" -o "$app/Contents/Resources/dogego.icns"

  if [ -n "${MACOS_SIGN_IDENTITY:-}" ]; then
    echo "==> codesign ($MACOS_SIGN_IDENTITY)"
    codesign --force --options runtime --timestamp -s "$MACOS_SIGN_IDENTITY" "$app"
  else
    # Ad-hoc signature: required for arm64 and keeps the bundle consistent; Gatekeeper
    # still asks the user to confirm because it is not a Developer ID signature.
    codesign --force -s - "$app"
  fi
  codesign --verify --verbose "$app"

  local stage="$WORK/macos-$ARCH/dmg"
  mkdir -p "$stage"
  cp -R "$app" "$stage/"
  ln -sf /Applications "$stage/Applications"
  local dmg="$OUT/DogeGo-$VERSION-mac-$ARCH.dmg"
  rm -f "$dmg"
  hdiutil create -volname "DogeGo $VERSION" -srcfolder "$stage" -fs HFS+ -format UDZO -ov "$dmg"
  if [ -n "${MACOS_SIGN_IDENTITY:-}" ]; then
    codesign --force --timestamp -s "$MACOS_SIGN_IDENTITY" "$dmg"
    if [ -n "${MACOS_NOTARY_PROFILE:-}" ]; then
      echo "==> notarize"
      xcrun notarytool submit "$dmg" --keychain-profile "$MACOS_NOTARY_PROFILE" --wait
      xcrun stapler staple "$dmg"
    fi
  fi
  echo "OK: $dmg"
}

package_linux() {
  local nfpm_arch appimage_arch
  case "$ARCH" in
    amd64) nfpm_arch=amd64; appimage_arch=x86_64 ;;
    arm64) nfpm_arch=arm64; appimage_arch=aarch64 ;;
    *) echo "package.sh: unsupported linux arch $ARCH" >&2; exit 2 ;;
  esac
  command -v nfpm >/dev/null 2>&1 || { echo "package.sh: nfpm not found (https://nfpm.goreleaser.com/install/)" >&2; exit 1; }
  local maintainer="${MAINTAINER:-DogeGo Developers <https://github.com/dogego-org/dogego>}"
  local conf="$WORK/nfpm-$ARCH.yaml"
  sed -e "s|@NFPM_ARCH@|$nfpm_arch|g" -e "s|@VERSION@|$VERSION|g" -e "s|@MAINTAINER@|$maintainer|g" \
    -e "s|@BINARY@|$BIN|g" -e "s|@ART_DIR@|$ART|g" packaging/linux/nfpm.yaml > "$conf"
  nfpm package --config "$conf" --packager deb --target "$OUT/dogego_${VERSION}_${nfpm_arch}.deb"
  nfpm package --config "$conf" --packager rpm --target "$OUT/dogego-${VERSION}.${appimage_arch}.rpm"

  local tool="${APPIMAGETOOL:-appimagetool}"
  if ! command -v "$tool" >/dev/null 2>&1; then
    if [ "${REQUIRE_APPIMAGE:-0}" = "1" ]; then
      echo "package.sh: appimagetool not found" >&2; exit 1
    fi
    echo "==> skipping AppImage (appimagetool not found; set APPIMAGETOOL)"
    return
  fi
  local appdir="$WORK/linux-$ARCH/DogeGo.AppDir"
  rm -rf "$appdir"
  mkdir -p "$appdir/usr/bin" "$appdir/usr/share/applications" "$appdir/usr/share/icons/hicolor/256x256/apps"
  cp "$BIN" "$appdir/usr/bin/dogego"
  chmod 755 "$appdir/usr/bin/dogego"
  install -m 755 packaging/linux/AppRun "$appdir/AppRun"
  cp packaging/linux/dogego.desktop "$appdir/dogego.desktop"
  cp packaging/linux/dogego.desktop "$appdir/usr/share/applications/dogego.desktop"
  cp "$ART/icons/dogego-256.png" "$appdir/dogego.png"
  cp "$ART/icons/dogego-256.png" "$appdir/usr/share/icons/hicolor/256x256/apps/dogego.png"
  ARCH="$appimage_arch" APPIMAGE_EXTRACT_AND_RUN=1 "$tool" --no-appstream "$appdir" "$OUT/DogeGo-$VERSION-$appimage_arch.AppImage"
  echo "OK: $OUT/DogeGo-$VERSION-$appimage_arch.AppImage"
}

if [ "$PLATFORM" = macos ]; then
  package_macos
else
  package_linux
fi

if [ "${SKIP_MANIFEST:-0}" != "1" ]; then
  $PKGTOOL manifest -dist "$DIST"
fi
