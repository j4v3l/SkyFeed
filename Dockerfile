# syntax=docker/dockerfile:1.7

FROM --platform=$BUILDPLATFORM golang:1.27.5-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY cmd ./cmd
COPY internal ./internal

RUN install -d -m 0700 /out/state/skyfeed /out/state/skyfeed-agent

ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_DATE=unknown
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -tags timetzdata -trimpath \
    -ldflags="-s -w -X github.com/j4v3l/SkyFeed/internal/buildinfo.Version=${VERSION} -X github.com/j4v3l/SkyFeed/internal/buildinfo.Commit=${COMMIT} -X github.com/j4v3l/SkyFeed/internal/buildinfo.BuildDate=${BUILD_DATE}" \
    -o /out/skyfeed ./cmd/skyfeed && \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -tags timetzdata -trimpath \
    -ldflags="-s -w -X github.com/j4v3l/SkyFeed/internal/buildinfo.Version=${VERSION} -X github.com/j4v3l/SkyFeed/internal/buildinfo.Commit=${COMMIT} -X github.com/j4v3l/SkyFeed/internal/buildinfo.BuildDate=${BUILD_DATE}" \
    -o /out/skyfeed-agent ./cmd/skyfeed-agent

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab

# New named volumes inherit these private, non-root-owned directories.
COPY --from=build --chown=65532:65532 /out/state/ /var/lib/
COPY --from=build /out/skyfeed /skyfeed
COPY --from=build /out/skyfeed-agent /skyfeed-agent

USER nonroot:nonroot
EXPOSE 9090
ENTRYPOINT ["/skyfeed"]
CMD ["run"]
