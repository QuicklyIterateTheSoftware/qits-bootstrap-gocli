# `qits`, one static Go file for any Linux (target `binary`), and the MCP service
# (`qits mcp`, target `service`). The release builds both, see .config/qits/release.yml.
#
# By hand, with your registry password in a file:
#
#     docker build -f docker/Dockerfile --target binary --output out --build-arg QITS_DOMAIN=<domain> \
#       --secret id=qits-client-id,src=<file> --secret id=qits-client-secret,src=<file> .
#
# Required: without it the image names below are invalid.
ARG QITS_DOMAIN

FROM registry.qits.${QITS_DOMAIN}/hub/library/golang:1.27 AS build
ARG QITS_DOMAIN
ARG GOPROXY
ARG GONOSUMDB
ENV CGO_ENABLED=0 GOTOOLCHAIN=local
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=secret,id=qits-client-id \
    --mount=type=secret,id=qits-client-secret \
    set -eu; \
    export GOPROXY="${GOPROXY:-https://registry.qits.$QITS_DOMAIN/artifacts/go/go,https://registry.qits.$QITS_DOMAIN/artifacts/go/golang,off}"; \
    export GONOSUMDB="${GONOSUMDB:-qits.$QITS_DOMAIN}"; \
    secret="$(cat /run/secrets/qits-client-secret 2>/dev/null || true)"; \
    if [ -n "$secret" ]; then \
      export NETRC=/tmp/qits-netrc; \
      (umask 077; printf 'machine registry.qits.%s login %s password %s\n' \
        "$QITS_DOMAIN" "$(cat /run/secrets/qits-client-id)" "$secret" > "$NETRC"); \
    fi; \
    status=0; \
    go mod download || status=$?; \
    rm -f /tmp/qits-netrc; \
    exit "$status"
COPY . .
# The version: the build argument, or the file the release writes, else "dev".
# The MCP service has the tag telemetry: its exporters would slow every start of the CLI.
ARG QITS_VERSION
RUN set -eu; \
    version="${QITS_VERSION:-$(cat version 2>/dev/null || echo dev)}"; \
    export GOPROXY=off; \
    flags="-s -w -X main.version=$version"; \
    go build -trimpath -ldflags "$flags" -o /out/qits ./cmd/qits; \
    go build -trimpath -ldflags "$flags" -tags telemetry -o /out/mcp/qits ./cmd/qits; \
    for one in /out/qits /out/mcp/qits; do test "$($one -V)" = "$version"; $one --help > /dev/null; done

FROM registry.qits.${QITS_DOMAIN}/redhat/ubi9/ubi-minimal:9.6 AS service
WORKDIR /work
COPY --from=build --chown=1001:root /out/mcp/qits /work/qits
# 8080: plain HTTP, for the health check. 443: TLS with the platform's certificate.
EXPOSE 8080 443
USER 1001
ENTRYPOINT ["/work/qits", "mcp"]

# The release writes the SBOM first (.config/qits/release-steps.yml).
FROM scratch AS sbom
COPY .sbom/sbom.json /sbom.json

FROM scratch AS binary
COPY --from=build /out/qits /qits
