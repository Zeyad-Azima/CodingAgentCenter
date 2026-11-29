# syntax=docker/dockerfile:1
# CodingAgentCenter server + dashboard + prebuilt agents.
# Base images are pinned by digest (see scripts/pin-images.sh to refresh).

ARG NODE_IMAGE=docker.io/library/node:24-alpine@sha256:d8d97e479cdc64f052f81f129362168717c59783ade8dcc1abd22e1cca8dbd7c
ARG GO_IMAGE=docker.io/library/golang:1.27-alpine@sha256:ea30e25680a5470bac02b08bb0e0a735fb75bd0ab7d431b9b95ee0abef362586
ARG RUN_IMAGE=gcr.io/distroless/static-debian12:nonroot@sha256:52dcfbabb7457ea47c82f6e13af8c8a4a1d9f7b0145142b3ecab20f2b888411d

# ---- dashboard ----
FROM ${NODE_IMAGE} AS web
WORKDIR /src/web
# .npmrc enforces ignore-scripts, exact versions and the publish-age cutoff.
COPY web/package.json web/package-lock.json web/.npmrc ./
RUN npm ci --ignore-scripts --no-audit --no-fund \
 && npm audit signatures
COPY web/ ./
RUN npm run build

# ---- go binaries ----
FROM ${GO_IMAGE} AS go
WORKDIR /src
ENV CGO_ENABLED=0 GOFLAGS=-mod=readonly GOTOOLCHAIN=local
COPY go.mod go.sum ./
# go.sum is verified against sum.golang.org on download.
RUN go mod download && go mod verify
COPY cmd ./cmd
COPY internal ./internal
COPY web/embed.go ./web/embed.go
COPY --from=web /src/web/dist ./web/dist
ARG VERSION=0.1.0
# Agents are stamped with the build time so the dashboard can tell builds apart.
RUN go build -trimpath -ldflags "-s -w" -o /out/cac-server ./cmd/server \
 && STAMP="${VERSION}+$(date -u +%Y%m%d.%H%M)" \
 && for t in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do \
      GOOS=${t%/*} GOARCH=${t#*/} go build -trimpath \
        -ldflags "-s -w -X github.com/Zeyad-Azima/CodingAgentCenter/internal/agent.Version=${STAMP}" \
        -o /out/downloads/cac-agent-${t%/*}-${t#*/} ./cmd/agent ; \
    done \
 && cd /out/downloads && sha256sum cac-agent-* > SHA256SUMS \
 && mkdir -p /out/offsite

# ---- runtime ----
FROM ${RUN_IMAGE}
COPY --from=go /out/cac-server /app/cac-server
COPY --from=go /out/downloads /app/downloads
# Mount point for the "Folder" off-site destination, writable by the app user.
COPY --from=go --chown=65532:65532 /out/offsite /offsite
ENV CAC_ADDR=:8420 CAC_DATA=/data CAC_DOWNLOADS=/app/downloads
VOLUME ["/data"]
EXPOSE 8420
USER nonroot:nonroot
ENTRYPOINT ["/app/cac-server"]
