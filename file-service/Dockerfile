# syntax=docker/dockerfile:1
# File Service image: static Go binary on distroless (no shell, no curl),
# running as the nonroot user 65532. Build: make docker-build.
# Nothing secret is baked in: every setting comes from the environment at run
# time, and the JWT public key is mounted read-only.

ARG GO_VERSION=1.27.4

# --- Build stage: runs on the build machine, cross-compiles for the target. ---
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY cmd ./cmd
COPY internal ./internal

ARG TARGETOS TARGETARCH
ARG VERSION=dev
ARG COMMIT=unknown
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath \
      -ldflags "-s -w \
        -X github.com/Tutanka01/MicroServices-Course/file-service/internal/buildinfo.Version=${VERSION} \
        -X github.com/Tutanka01/MicroServices-Course/file-service/internal/buildinfo.Commit=${COMMIT}" \
      -o /out/file-service ./cmd/file-service \
 && mkdir -p /out/data

# --- Runtime stage ---
FROM gcr.io/distroless/static:nonroot

COPY --from=build /out/file-service /file-service
# Mount point of the file_db volume (SQLite metadata, shared by the replicas).
# A new named volume copies this owner, so the nonroot user can write to it.
COPY --from=build --chown=65532:65532 /out/data /data

USER 65532:65532
ENV FS_DB_PATH=/data/file.db \
    FS_HTTP_ADDR=:8080
# Single port (D16): public, internal, health and metrics routes. Only
# /api/v1/files is routed by the gateway; never publish this port.
EXPOSE 8080
VOLUME ["/data"]

# Readiness (plan §7): a replica that cannot reach SQLite or MinIO is unhealthy,
# so the gateway stops routing to it and autoheal restarts it.
HEALTHCHECK --interval=10s --timeout=3s --retries=3 --start-period=20s \
  CMD ["/file-service", "healthcheck"]

ENTRYPOINT ["/file-service"]
CMD ["run"]
