# qits-network-access as a GraalVM-native container IMAGE, the shape of qits-containers': a Mandrel
# builder stage compiles the binary, an `sbom` stage holds its CycloneDX document, and a minimal
# runtime stage carries only the binary.
#
# Build from the repo root:
#
#     docker build -t qits/qits-network-access:latest -f docker/Dockerfile .
#
# THE CREDENTIAL IS REQUIRED: the reactor depends on qits-* jars published to the platform's own
# Maven repository and nowhere else, and both hosts answer 401 anonymously. The release recipe passes
# the two secrets below.
#
# THIS IMAGE DOES NOT RUN WITH AN EMPTY ENVIRONMENT, by design: both datasources are the platform's
# generic resource contract (QITS_RESOURCE_DB_* and QITS_RESOURCE_EVENTSTREAM_*), which
# qits-deployments injects from .config/qits/deployments.yml. A fallback store would be a peer list
# nobody meant.
#
# THE NODE HELPER is built here too: the `access-client` stage compiles access-client/ (a Go module,
# not part of the Maven reactor) into a static qits-node-tunnel, and the runtime stage carries it at
# /work/node-tunnel/qits-node-tunnel, which GET /nodes/qits-node-tunnel serves to a node's install
# line.
#
# THE COMPANION rides in this same image: the `access-client` stage builds qits-access-companion
# too, and the runtime stage carries it at /work/companion/qits-access-companion with an empty
# /state (uid 65532, 0700). The release platform deploys one image per application, named for it,
# so the companion is not a second image. The CLI runs it as
#
#     docker run --user 65532:65532 --entrypoint /work/companion/qits-access-companion \
#       -v qits-network-access-companion:/state <this image>:<version> run
#
# which GET /companion answers (image, version, entrypoint, user).

ARG QITS_DOMAIN=wohlben.eu

# --- stage `build`: native-compile ----------------------------------------------------------------
# The builder JDK MUST be 25: native-image cannot read bytecode newer than its own JDK.
FROM mirror.qits.${QITS_DOMAIN}/quay/quarkus/ubi9-quarkus-mandrel-builder-image:jdk-25 AS build
USER root
WORKDIR /src

# The Maven distribution first, keyed only on the wrapper files.
COPY mvnw .
COPY .mvn/ .mvn/
RUN ./mvnw --version

# The whole reactor (`.dockerignore` keeps it cheap): `service` builds `domain` from source.
COPY . .

# -Dnative flips quarkus.native.enabled (the `native` profile in service/pom.xml). Tests are skipped:
# `./mvnw verify` on a clone is their gate, and stopping at `package` keeps the packaged ITs out of a
# stage that has no postgres to give them. The secrets are file mounts read into this RUN's
# environment alone — never a layer, never the image history.
#
# cyclonedx.skipNotDeployed=false is LOAD-BEARING: the service module is not deployed as a jar, and
# the plugin skips such modules by default with a green build, so the sbom stage's COPY would fail.
#
ARG QITS_DOMAIN=wohlben.eu
#
# --- no Maven cache mount (qits-3027) ------------------------------------------------------------
# Maven resolves through the URLs the runner passes as build args: the node mirror (qits-3004),
# read-only over HTTP. There is no shared cache mount, so no build can write what another reads.
RUN --mount=type=secret,id=qits-client-id \
    --mount=type=secret,id=qits-client-secret \
    export QITS_MAVEN_AUTH_USR="$(cat /run/secrets/qits-client-id 2>/dev/null || true)"; \
    export QITS_MAVEN_AUTH_PSW="$(cat /run/secrets/qits-client-secret 2>/dev/null || true)"; \
    export QITS_MAVEN_REPOSITORY_URL="https://registry.qits.$QITS_DOMAIN/artifacts/maven/maven"; \
    export QITS_MAVEN_CENTRAL_URL="https://mirror.qits.$QITS_DOMAIN/mirror/maven/central"; \
    ./mvnw -B -ntp -s .qits-maven-settings.xml -pl service -am package -Dnative -DskipTests \
      -Dqits.maven.repository.url="$QITS_MAVEN_REPOSITORY_URL" \
      -Dquarkus.native.native-image-xmx=4g \
      org.cyclonedx:cyclonedx-maven-plugin:2.9.1:makeBom \
      -DoutputFormat=json -DoutputName=sbom -DschemaVersion=1.6 \
      -Dcyclonedx.skipNotDeployed=false

# --- stage `access-client`: the Go helpers ------------------------------------------------------
# The shape of qits-edge's `wireguard` stage (docker/edge-init): static (CGO_ENABLED=0), stripped,
# so the binary needs nothing from the node it runs on. go.sum pins every module, wireguard-go
# included, at the commit of tag 0.0.20250522 (f333402bd9cb), the edge's own.
#
# MODULES COME THROUGH THE PLATFORM, never from proxy.golang.org (qits-3121): GOPROXY is the
# platform registry's hosted modules, then qits-mirror's cache of proxy.golang.org, then off. A
# release recipe that passes GOPROXY and GONOSUMDB as build args (go-service) wins; otherwise both
# are derived from QITS_DOMAIN, the same way as the two Maven urls above. Both hosts are gated:
# the RUN turns the two secrets into a netrc (login = id, password = secret), which go reads
# through NETRC. go.mod and go.sum are copied first, so the download is a cached layer until they
# change, and every later RUN sets GOPROXY=off, so nothing is fetched after it.
#
# tools/sbom is downloaded here too: it pins cyclonedx-gomod, which the `sbom-go` stage runs.
#
# Go vet and the tests are not run here: `./mvnw verify` runs them (tools/go-qa.sh), and the QA
# step reports them.
FROM mirror.qits.${QITS_DOMAIN}/hub/library/golang:1.27 AS access-client
ARG QITS_DOMAIN
ARG GOPROXY
ARG GONOSUMDB
ENV CGO_ENABLED=0 GOTOOLCHAIN=local
WORKDIR /src
COPY access-client/go.mod access-client/go.sum access-client/
COPY tools/sbom/go.mod tools/sbom/go.sum tools/sbom/
RUN --mount=type=secret,id=qits-client-id \
    --mount=type=secret,id=qits-client-secret \
    set -eu; \
    GOPROXY="${GOPROXY:-https://registry.qits.$QITS_DOMAIN/artifacts/go/go,https://mirror.qits.$QITS_DOMAIN/mirror/go/golang,off}"; \
    GONOSUMDB="${GONOSUMDB:-qits.$QITS_DOMAIN}"; \
    export GOPROXY GONOSUMDB; \
    id="$(cat /run/secrets/qits-client-id 2>/dev/null || true)"; \
    secret="$(cat /run/secrets/qits-client-secret 2>/dev/null || true)"; \
    if [ -n "$secret" ]; then \
      NETRC=/tmp/qits-netrc; export NETRC; \
      (umask 077; printf 'machine registry.qits.%s login %s password %s\nmachine mirror.qits.%s login %s password %s\n' \
        "$QITS_DOMAIN" "$id" "$secret" "$QITS_DOMAIN" "$id" "$secret" > "$NETRC"); \
    fi; \
    status=0; \
    (cd access-client && go mod download) && (cd tools/sbom && go mod download) || status=$?; \
    rm -f /tmp/qits-netrc; \
    exit "$status"
COPY access-client/ access-client/
RUN cd access-client \
 && GOPROXY=off go build -trimpath -ldflags '-s -w' -o /out/qits-node-tunnel ./cmd/qits-node-tunnel \
 && GOPROXY=off go build -trimpath -ldflags '-s -w' -o /out/qits-access-companion ./cmd/qits-access-companion

# --- stage `sbom-go`: the image's one SBOM, Maven and Go ----------------------------------------
# cyclonedx-gomod describes each Go binary from the build info go embedded in it, Go standard
# library included, and tools/sbom merges both into the service's Maven SBOM. Only the `sbom`
# export below reaches this stage; the image build never does.
FROM access-client AS sbom-go
COPY tools/sbom/ tools/sbom/
COPY --from=build /src/service/target/sbom.json /in/maven.json
RUN cd tools/sbom \
 && for bin in qits-node-tunnel qits-access-companion; do \
      GOPROXY=off go tool cyclonedx-gomod bin -json -std -output "/in/$bin.json" "/out/$bin" || exit 1; \
    done \
 && GOPROXY=off go run . -out /sbom.json /in/maven.json /in/qits-node-tunnel.json /in/qits-access-companion.json

# --- sbom -----------------------------------------------------------------------------------------
# Lifted out by the release step with `--opt target=sbom --output type=local`, with the same args and
# secrets as the image build, so every layer above is a cache hit.
FROM scratch AS sbom
COPY --from=sbom-go /sbom.json /sbom.json

# --- runtime --------------------------------------------------------------------------------------
FROM mirror.qits.${QITS_DOMAIN}/redhat/ubi9/ubi-minimal:9.6
WORKDIR /work

# curl, so the container answers the deployer's docker healthcheck. UBI minimal supplies
# curl-minimal; assert it rather than install the conflicting full package.
RUN curl --version >/dev/null

# `quarkus.package.output-name` names the binary `qits-network-access`; spelled again as failsafe's
# native.image.path in service/pom.xml. The three move together.
COPY --from=build --chown=1001:root /src/service/target/qits-network-access /work/qits-network-access
RUN chmod +x /work/qits-network-access

# The node helper GET /nodes/qits-node-tunnel serves (qits.network-access.node-tunnel.path). The
# path moves together with that property.
COPY --from=access-client --chown=1001:root /out/qits-node-tunnel /work/node-tunnel/qits-node-tunnel

# The companion, which the CLI runs from this image with its own entrypoint and user (GET
# /companion; qits.network-access.companion.* in application.properties — the two move together).
# /state is created here, empty, owned by that uid and 0700, so the named volume docker creates on
# first mount inherits both and the unprivileged companion can write its key there. The service
# itself runs as 1001 and never touches /state.
COPY --from=access-client --chown=1001:root /out/qits-access-companion /work/companion/qits-access-companion
RUN mkdir -m 0700 /state && chown 65532:65532 /state

# Nothing to own: every durable fact is a row in the database.
EXPOSE 8080
USER 1001

# Quarkus binds 127.0.0.1 outside dev mode, which inside a container means nothing can reach it.
ENTRYPOINT ["/work/qits-network-access", "-Dquarkus.http.host=0.0.0.0"]
