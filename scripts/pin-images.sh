#!/bin/sh
# Re-resolve the Dockerfile base images to their current digests.
# Review the diff before committing: a new digest is new upstream code.
set -eu
cd "$(dirname "$0")/.."
CLI=$(command -v docker || command -v podman)
for img in docker.io/library/node:24-alpine docker.io/library/golang:1.27-alpine gcr.io/distroless/static-debian12:nonroot; do
  "$CLI" pull -q "$img" >/dev/null
  d=$("$CLI" image inspect --format '{{index .RepoDigests 0}}' "$img" | sed 's/.*@//')
  sed -i.bak "s|^\(ARG [A-Z_]*=\)$img@sha256:[0-9a-f]*\$|\1$img@$d|" Dockerfile
  echo "$img@$d"
done
rm -f Dockerfile.bak
