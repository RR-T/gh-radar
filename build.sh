#!/bin/bash
# Builds pr-radar for the platforms it supports, for the release workflow.
# Opening PRs in the browser uses the Mac's open command, so only Mac and
# Linux are built.
set -euo pipefail
mkdir -p dist
for p in darwin-arm64 darwin-amd64 linux-amd64 linux-arm64; do
  echo "building $p"
  GOOS="${p%-*}" GOARCH="${p#*-}" CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "dist/$p" .
done
