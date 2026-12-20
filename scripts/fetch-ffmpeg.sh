#!/usr/bin/env bash
# Downloads the Windows FFmpeg build that the installer bundles for Game
# mode, verifies it against the release's checksums, and extracts
# ffmpeg.exe and its licence into build/ffmpeg/.
#
# The branch is pinned (FFMPEG_BRANCH, default 8.1) because Game mode's
# encoder options were tuned and measured against it.
set -euo pipefail

BRANCH="${FFMPEG_BRANCH:-8.1}"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="$ROOT/build/ffmpeg"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

NAME="ffmpeg-n${BRANCH}-latest-win64-gpl-${BRANCH}.zip"
BASE="https://github.com/BtbN/FFmpeg-Builds/releases/latest/download"

echo "==> Fetching $NAME"
curl -fsSL --retry 3 -o "$WORK/$NAME" "$BASE/$NAME"
curl -fsSL --retry 3 -o "$WORK/checksums.sha256" "$BASE/checksums.sha256"

echo "==> Verifying checksum"
expected="$(grep " $NAME\$" "$WORK/checksums.sha256" | awk '{print $1}')"
if [ -z "$expected" ]; then
  echo "error: $NAME is not listed in checksums.sha256" >&2
  exit 1
fi
actual="$(sha256sum "$WORK/$NAME" | awk '{print $1}')"
if [ "$expected" != "$actual" ]; then
  echo "error: checksum mismatch for $NAME" >&2
  exit 1
fi

echo "==> Extracting"
mkdir -p "$OUT"
unzip -q -j -o "$WORK/$NAME" '*/bin/ffmpeg.exe' -d "$OUT"
unzip -q -j -o "$WORK/$NAME" '*/LICENSE.txt' -d "$WORK/lic"
cp "$WORK/lic/LICENSE.txt" "$OUT/FFMPEG-LICENSE.txt"
{
  echo "This installer bundles FFmpeg ($NAME) from https://github.com/BtbN/FFmpeg-Builds,"
  echo "built from the FFmpeg sources at https://ffmpeg.org/ under the GPL (see FFMPEG-LICENSE.txt)."
  echo "Corresponding source: https://github.com/FFmpeg/FFmpeg/tree/release/${BRANCH} and the build scripts at"
  echo "https://github.com/BtbN/FFmpeg-Builds."
  echo "sha256 of the downloaded archive: $actual"
} > "$OUT/FFMPEG-SOURCE.txt"
ls -la "$OUT"
