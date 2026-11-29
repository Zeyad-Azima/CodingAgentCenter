#!/bin/sh
# Cross-compile the agent for Linux and macOS without Docker.
set -eu
cd "$(dirname "$0")/.."
VERSION=${VERSION:-0.1.0}
mkdir -p downloads
for t in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do
  CGO_ENABLED=0 GOOS=${t%/*} GOARCH=${t#*/} go build -trimpath \
    -ldflags "-s -w -X github.com/Zeyad-Azima/CodingAgentCenter/internal/agent.Version=$VERSION" \
    -o "downloads/cac-agent-${t%/*}-${t#*/}" ./cmd/agent
done
(cd downloads && sha256sum cac-agent-* > SHA256SUMS)
ls -la downloads
