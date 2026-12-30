# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM node:26-bookworm-slim AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
COPY web/patches/ ./patches/
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

FROM golang:1.27.4-bookworm AS backend
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,id=files-gomod,target=/go/pkg/mod \
    go mod download
COPY . ./
COPY --from=web /src/web/dist ./web/dist
RUN --mount=type=cache,id=files-gomod,target=/go/pkg/mod \
    --mount=type=cache,id=files-gobuild,target=/root/.cache/go-build \
    CGO_ENABLED=1 go build -trimpath -o /out/files .

FROM debian:trixie-slim AS runtime
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl ffmpeg poppler-utils rclone 7zip \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid 10001 files \
    && useradd --uid 10001 --gid 10001 --no-create-home --shell /usr/sbin/nologin files \
    && install -d -m 0700 -o files -g files /data /var/lib/files

COPY --from=backend /out/files /usr/local/bin/files

ENV FILES_HOST=0.0.0.0 \
    FILES_PORT=8317 \
    FILES_ROOT=/data \
    DATABASE_DRIVER=sqlite \
    DATABASE_URL=/var/lib/files/files.sqlite

USER files
WORKDIR /var/lib/files
EXPOSE 8317
VOLUME ["/data", "/var/lib/files"]
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD curl -fsS "http://127.0.0.1:${FILES_PORT:-8317}/healthz" >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/files"]
