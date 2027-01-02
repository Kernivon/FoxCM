#!/usr/bin/env sh
set -eu
cd "$(dirname "$0")"

VERSION="$(tr -d '\r\n' < VERSION)"
DIST="build"
BIN="$DIST/foxcm"
if [ "$(go env GOOS)" = "windows" ]; then
  BIN="$DIST/foxcm.exe"
fi

mkdir -p "$DIST"
go build -trimpath -buildvcs=false -ldflags "-s -w -X foxcm/internal/foxcm.Version=$VERSION" -o "$BIN" ./cmd/foxcm

rm -rf "$DIST/static" "$DIST/templates"
mkdir -p "$DIST/static"
cp -R static/. "$DIST/static/"
rm -rf "$DIST/static/uploads"
cp -R internal/foxcm/templates "$DIST/templates"
for file in config.env README.md LICENSE VERSION; do
  cp "$file" "$DIST/$file"
done

echo "Build completed: $BIN (FoxCM $VERSION)"
