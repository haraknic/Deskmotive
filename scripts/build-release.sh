#!/usr/bin/env bash
# Builds every release artifact into dist/. File names carry no version so
# README links can point at releases/latest/download/<name>; the version is
# stamped into the binaries and the release tag.
#
#   scripts/build-release.sh 1.2.3
#
# Needs: go, rsvg-convert (librsvg2-bin), go-winres, appimagetool
# (set APPIMAGETOOL to its path). The release workflow installs all of them.
set -euo pipefail

VERSION="${1:?usage: build-release.sh <semver>}"
if ! [[ "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "error: '$VERSION' is not a semantic version" >&2
  exit 1
fi

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"
DIST="$ROOT/dist"
BUILD="$ROOT/build"
APPIMAGETOOL="${APPIMAGETOOL:-appimagetool}"
LDFLAGS="-s -w -X main.version=$VERSION"
# Windows keeps its symbol table: stripped, unsigned Go executables are a
# well-known source of antivirus machine-learning false positives.
WIN_LDFLAGS="-X main.version=$VERSION"
export CGO_ENABLED=0

rm -rf "$ROOT/dist" "$ROOT/build"
mkdir -p "$DIST" "$BUILD"

echo "==> Rendering icons"
rsvg-convert -w 256 -h 256 web/static/logo.svg -o "$BUILD/deskmotive.png"

echo "==> Windows (amd64)"
# Windows resource blocks only accept numeric versions.
NUMERIC="${VERSION%%-*}"
trap 'rm -f "$ROOT"/cmd/deskmotive/rsrc_windows_*.syso' EXIT
(
  cd cmd/deskmotive
  go-winres simply --arch amd64 --icon "$BUILD/deskmotive.png" --manifest cli \
    --product-name Deskmotive --file-description "Deskmotive second-monitor host" \
    --product-version "$NUMERIC" --file-version "$NUMERIC" \
    --copyright "Deskmotive contributors, GPL-3.0" --original-filename deskmotive.exe
)
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$WIN_LDFLAGS" \
  -o "$DIST/Deskmotive-windows-amd64.exe" ./cmd/deskmotive

echo "==> Windows installer (bundles FFmpeg for Game mode)"
for s in 16 24 32 48 64 128 256; do
  rsvg-convert -w "$s" -h "$s" web/static/logo.svg -o "$BUILD/icon-$s.png"
done
icotool -c -o "$BUILD/deskmotive.ico" "$BUILD"/icon-{16,24,32,48,64,128,256}.png
"$ROOT/scripts/fetch-ffmpeg.sh"
makensis -V2 -NOCD \
  -DVERSION="$VERSION" -DNUMVERSION="$NUMERIC.0" \
  -DAPPEXE="$DIST/Deskmotive-windows-amd64.exe" -DFFMPEGDIR="$BUILD/ffmpeg" \
  -DICON="$BUILD/deskmotive.ico" -DLICENSE="$ROOT/LICENSE" \
  -DOUTFILE="$DIST/Deskmotive-Setup-windows-amd64.exe" \
  packaging/windows/installer.nsi

for arch in amd64 arm64; do
  echo "==> Linux ($arch)"
  mkdir -p "$BUILD/linux-$arch"
  GOOS=linux GOARCH=$arch go build -trimpath -ldflags "$LDFLAGS" \
    -o "$BUILD/linux-$arch/deskmotive" ./cmd/deskmotive
  for doc in README.md LICENSE; do
    if [ -f "$doc" ]; then cp "$doc" "$BUILD/linux-$arch/"; fi
  done
  tar -C "$BUILD/linux-$arch" -czf "$DIST/deskmotive-linux-$arch.tar.gz" .
done

echo "==> AppImage (x86_64)"
APPDIR="$BUILD/Deskmotive.AppDir"
mkdir -p "$APPDIR/usr/bin" "$APPDIR/usr/share/applications" "$APPDIR/usr/share/icons/hicolor/256x256/apps"
cp "$BUILD/linux-amd64/deskmotive" "$APPDIR/usr/bin/deskmotive"
install -m 0755 packaging/linux/AppRun "$APPDIR/AppRun"
cp packaging/linux/deskmotive.desktop "$APPDIR/deskmotive.desktop"
cp packaging/linux/deskmotive.desktop "$APPDIR/usr/share/applications/deskmotive.desktop"
cp "$BUILD/deskmotive.png" "$APPDIR/deskmotive.png"
cp "$BUILD/deskmotive.png" "$APPDIR/.DirIcon"
cp "$BUILD/deskmotive.png" "$APPDIR/usr/share/icons/hicolor/256x256/apps/deskmotive.png"
ARCH=x86_64 VERSION="$VERSION" "$APPIMAGETOOL" --appimage-extract-and-run --no-appstream \
  "$APPDIR" "$DIST/Deskmotive-x86_64.AppImage"
chmod +x "$DIST/Deskmotive-x86_64.AppImage"

echo "==> Smoke test"
"$BUILD/linux-amd64/deskmotive" --version | grep -qx "deskmotive $VERSION"
"$DIST/Deskmotive-x86_64.AppImage" --appimage-extract-and-run --version | grep -qx "deskmotive $VERSION"

echo "==> Checksums"
(cd "$DIST" && sha256sum -- * > SHA256SUMS.txt && cat SHA256SUMS.txt)
