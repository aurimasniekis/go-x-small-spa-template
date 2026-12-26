# syntax=docker/dockerfile:1.7
# The web interface built with Node, embedded into one static Go binary, run
# as an unprivileged user on a distroless base.

# Both build stages run on the builder's own platform and compile for the target,
# which is much faster than emulating it.
FROM --platform=$BUILDPLATFORM node:24-alpine AS web
WORKDIR /src/web
RUN corepack enable
COPY web/ ./
RUN pnpm install --frozen-lockfile
COPY api/ /src/api/
RUN mkdir -p /src/internal/webui/dist && pnpm run build

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
COPY migrations/ migrations/
COPY --from=web /src/internal/webui/dist/ internal/webui/dist/
# The build context has no .git, so the version comes in as arguments.
ARG VERSION=dev
ARG COMMIT=
ARG DATE=
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=${DATE}" -o /out/starter ./cmd/starter \
 && mkdir /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/starter /usr/local/bin/starter
# An empty /data owned by the nonroot user: a new named volume copies this
# ownership, so the server can write its database there.
COPY --from=build --chown=65532:65532 /out/data /data
COPY LICENSE /usr/share/doc/starter/
ENV STARTER_HTTP_LISTEN=0.0.0.0:8090 \
    STARTER_DATA_DIR=/data
VOLUME /data
EXPOSE 8090
USER nonroot:nonroot
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s CMD ["/usr/local/bin/starter", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/starter"]
CMD ["serve"]
