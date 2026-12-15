# syntax=docker/dockerfile:1.7

# Run the compiler natively; TARGETOS/TARGETARCH below select the output.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY internal/ ./internal/
COPY shared/ ./shared/
COPY apps/cli/ ./apps/cli/

ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
# This is a public X25519 trust root. It is safe in image history and build
# provenance; it is stored as a CI secret only to control release readiness.
ARG HUB_TRUST_ROOT_B64=
RUN CGO_ENABLED=0 GOOS="${TARGETOS}" GOARCH="${TARGETARCH}" \
    go build -trimpath -mod=readonly \
    -ldflags="-s -w -X main.version=${VERSION} -X github.com/layervai/qurl-integrations/apps/cli/internal/connector/hub.defaultServerPublicKeyB64=${HUB_TRUST_ROOT_B64}" \
    -o /out/qurl ./apps/cli/cmd/

# The customer image has one executable: qurl. The CA bundle is data required
# for HTTPS control-plane calls; there is no shell, package manager, companion
# connector, or entrypoint wrapper.
FROM scratch
LABEL org.opencontainers.image.source="https://github.com/layervai/qurl-integrations"
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/qurl /usr/local/bin/qurl
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/qurl"]
