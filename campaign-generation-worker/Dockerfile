# syntax=docker/dockerfile:1
# Generation worker image: static Go binary on distroless (no shell, no curl),
# running as the nonroot user 65532. Build: make docker-build.
# Nothing secret is baked in: every setting comes from the environment at run time.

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
        -X github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/buildinfo.Version=${VERSION} \
        -X github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/buildinfo.Commit=${COMMIT}" \
      -o /out/generation-worker ./cmd/generation-worker \
 && mkdir -p /out/data

# --- Dev stubs (docker-compose.dev.yml, target devstubs): never deployed. ---
FROM build AS build-devstubs
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w" -o /out/devstubs ./cmd/devstubs

FROM gcr.io/distroless/static:nonroot AS devstubs
COPY --from=build-devstubs /out/devstubs /devstubs
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/devstubs"]
CMD ["-addr", ":8080"]

# --- Runtime stage (default target: keep it last). ---
FROM gcr.io/distroless/static:nonroot

COPY --from=build /out/generation-worker /generation-worker
# Mount point of the shared volume (SQLite task log, simulator control file).
# A new named volume copies this owner, so the nonroot user can write to it.
COPY --from=build --chown=65532:65532 /out/data /data

USER 65532:65532
# Health and metrics server (GW_HTTP_ADDR). Internal only: never publish it.
EXPOSE 8080
VOLUME ["/data"]

# Liveness only (D19): a RabbitMQ outage makes /health/ready fail, not this.
HEALTHCHECK --interval=5s --timeout=2s --retries=3 --start-period=5s \
  CMD ["/generation-worker", "healthcheck"]

ENTRYPOINT ["/generation-worker"]
CMD ["run"]
