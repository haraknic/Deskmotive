#!/usr/bin/env bash
# Installs the tools scripts/build-release.sh needs on an Ubuntu CI runner.
set -euo pipefail
sudo apt-get update -q
sudo apt-get install -yq --no-install-recommends librsvg2-bin file desktop-file-utils nsis icoutils unzip
go install github.com/tc-hib/go-winres@v0.3.3
echo "$(go env GOPATH)/bin" >> "${GITHUB_PATH:-/dev/null}"
dest="${RUNNER_TEMP:-/tmp}/appimagetool"
curl -fsSL -o "$dest" \
  https://github.com/AppImage/appimagetool/releases/download/continuous/appimagetool-x86_64.AppImage
chmod +x "$dest"
echo "appimagetool installed at $dest"
