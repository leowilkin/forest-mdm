# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM node:26-bookworm-slim@sha256:91800df00693b328158b9ed5ed77eb28d63afdba500fed37789eed57dc17e214 AS console
WORKDIR /src
# A source checkout may predate the console. Keep the embed directory valid.
RUN --mount=type=bind,target=/source \
    --mount=type=cache,target=/pnpm/store \
    mkdir /dist && touch /dist/.gitkeep && \
    if [ -f /source/web/package.json ]; then \
      cp -R /source/web/. . && corepack enable && \
      corepack install --global pnpm@10.28.0 && \
      pnpm install --store-dir=/pnpm/store --frozen-lockfile && pnpm build && cp -R dist/. /dist/; \
    fi

FROM --platform=$BUILDPLATFORM golang:1.27.5-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY internal internal
COPY Makefile .
ARG VERSION=dev
RUN --mount=type=cache,target=/root/.cache/go-build \
    mkdir -p bin/agents /data && chown 65532:65532 /data && \
    if ls cmd/forest-agent/*.go >/dev/null 2>&1; then make agents VERSION="$VERSION"; fi
COPY --from=console /dist/ internal/webui/dist/
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,target=/root/.cache/go-build \
    GOOS=$TARGETOS GOARCH=$TARGETARCH make build VERSION="$VERSION"

FROM scratch
ARG VERSION=dev
ARG REVISION=unknown
LABEL org.opencontainers.image.title="Forest MDM" \
      org.opencontainers.image.description="Self-hosted device management server" \
      org.opencontainers.image.version=$VERSION \
      org.opencontainers.image.revision=$REVISION
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /usr/share/zoneinfo /usr/share/zoneinfo
COPY --from=build /src/bin/forest /forest
COPY --from=build /src/bin/agents/ /agents/
COPY --from=build --chown=65532:65532 /data /data
ENV FOREST_DATA_DIR=/data FOREST_AGENT_DIR=/agents
USER 65532:65532
VOLUME ["/data"]
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s CMD ["/forest", "healthcheck"]
ENTRYPOINT ["/forest"]
CMD ["serve"]
