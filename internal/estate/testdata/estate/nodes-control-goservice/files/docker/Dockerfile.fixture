# nodes-control-goservice: one static Go binary on UBI minimal. The targets `binary` and `sbom` are the nodes' agent
# and the script that installs it, for the release (.config/qits/release.yml).
#
# Build from the repository root:
#
#     docker build -f docker/Dockerfile --build-arg QITS_DOMAIN=<domain> \
#       --secret id=qits-client-id,src=<file> --secret id=qits-client-secret,src=<file> .

ARG QITS_DOMAIN=wohlben.eu
# Go with its patch version: another compiler makes another agent, and every node restarts its agent for that. So a new patch comes only as a commit here:
# qits-maintenance reads this line (it reads no FROM with a variable) and bumps it like any other dependency.
ARG GO_IMAGE=registry.qits.${QITS_DOMAIN}/hub/library/golang:1.27.5

# --- build: the static binary -----------------------------------------------------------------
FROM ${GO_IMAGE} AS build
ARG QITS_DOMAIN
ARG GOPROXY
ARG GONOSUMDB
ENV CGO_ENABLED=0 GOTOOLCHAIN=local
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=secret,id=qits-client-id \
    --mount=type=secret,id=qits-client-secret \
    set -eu; \
    GOPROXY="${GOPROXY:-https://registry.qits.$QITS_DOMAIN/artifacts/go/go,https://registry.qits.$QITS_DOMAIN/artifacts/go/golang,off}"; \
    GONOSUMDB="${GONOSUMDB:-qits.$QITS_DOMAIN}"; \
    export GOPROXY GONOSUMDB; \
    id="$(cat /run/secrets/qits-client-id 2>/dev/null || true)"; \
    secret="$(cat /run/secrets/qits-client-secret 2>/dev/null || true)"; \
    if [ -n "$secret" ]; then \
      NETRC=/tmp/qits-netrc; export NETRC; \
      (umask 077; printf 'machine registry.qits.%s login %s password %s\n' \
        "$QITS_DOMAIN" "$id" "$secret" > "$NETRC"); \
    fi; \
    status=0; \
    go mod download || status=$?; \
    rm -f /tmp/qits-netrc; \
    exit "$status"
COPY . .
# No version goes in: a release that changes neither the service nor the agent gives the same image, and the running task stays.
RUN GOPROXY=off go build -trimpath -ldflags '-s -w' -o /out/nodes-control-goservice .

# --- the build of the nodes' agent --------------------------------------------------------------
# The build mark is the checksum of the agent without a version, so a release that does not change it has the same one,
# and no node restarts its agent (cmd/nodes-agent, qits-5018). The service gets it too: it offers only the agent with this
# mark, so a release whose deployment is held or fails rolls out no agent (internal/programs, nodes-61).
# Each agent has the relay of its architecture in it. That one has no version and no mark: another file would be another container (internal/relay).
# No version goes in here.
FROM build AS agent-build
RUN set -eu; \
    program=internal/agent/containers/relays/program/nodes-relay.gz; \
    mkdir -p /relay; \
    for arch in amd64 arm64; do \
      GOPROXY=off GOOS=linux GOARCH="$arch" go build -trimpath -buildvcs=false -ldflags '-s -w' -o "/relay/$arch" ./cmd/nodes-relay; \
      gzip -n9 < "/relay/$arch" > "$program"; \
      GOPROXY=off GOOS=linux GOARCH="$arch" go build -trimpath -buildvcs=false -ldflags '-s -w' -o "/plain/$arch" ./cmd/nodes-agent; \
    done; \
    cat /plain/amd64 /plain/arm64 | sha256sum | cut -d' ' -f1 > /agent-build; \
    grep -Eqx '[0-9a-f]{64}' /agent-build

# --- the nodes' agent, a file per architecture --------------------------------------------------
FROM agent-build AS agent
# The version: the build argument, or the file that the release writes (.config/qits/release-steps.yml).
ARG QITS_VERSION
RUN set -eu; \
    version="${QITS_VERSION:-$(cat version 2>/dev/null || echo dev)}"; \
    program=internal/agent/containers/relays/program/nodes-relay.gz; \
    build="$(cat /agent-build)"; \
    for arch in amd64 arm64; do \
      gzip -n9 < "/relay/$arch" > "$program"; \
      GOPROXY=off GOOS=linux GOARCH="$arch" go build -trimpath -buildvcs=false \
        -ldflags "-s -w -X main.version=$version -X main.build=nodes-agent-build:$build" \
        -o "/agent/$arch/out/nodes-agent" ./cmd/nodes-agent; \
      grep -aq "nodes-agent-build:$build" "/agent/$arch/out/nodes-agent"; \
    done; \
    test "$("/agent/$(go env GOHOSTARCH)/out/nodes-agent" version)" = "$version"; \
    mkdir -p /agent/join/out; \
    sh docker/join-script.sh "$version" /agent/amd64/out/nodes-agent /agent/arm64/out/nodes-agent > /agent/join/out/nodes-join

FROM scratch AS binary
COPY --from=agent /agent /

FROM scratch AS sbom
COPY .sbom/agent/sbom.json /sbom.json

# --- runtime ------------------------------------------------------------------------------------
FROM registry.qits.${QITS_DOMAIN}/redhat/ubi9/ubi-minimal:9.6
WORKDIR /work

# curl-minimal is already there, for the deployer's health check.
RUN curl --version >/dev/null

COPY --from=build --chown=1001:root /out/nodes-control-goservice /work/nodes-control-goservice
# Which agent belongs to this service (main.go).
COPY --from=agent-build --chown=1001:root /agent-build /work/agent-build

ENV HOME=/tmp
EXPOSE 8080 443
USER 1001
ENTRYPOINT ["/work/nodes-control-goservice"]
