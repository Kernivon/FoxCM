#!/usr/bin/env sh
set -eu
cd "$(dirname "$0")"

if [ "$#" -gt 0 ]; then
  go run ./tools/release -root . -version "$1"
else
  go run ./tools/release -root .
fi
