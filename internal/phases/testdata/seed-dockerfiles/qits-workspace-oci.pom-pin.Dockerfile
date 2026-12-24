# The qits workspace toolchain base image, published as `qits/workspace-base`.
#
# It carries what a workspace container needs to work on a checkout: git and a shell toolchain,
# JDK 25, Go 1.27, node + pnpm, python, a pinned Playwright Chromium with a pinned font stack, the
# coding agent CLIs (Claude Code, Kimi Code), a browser MCP server the agent drives
# (`qits-browser-mcp`), language servers (jdtls, typescript-language-server, gopls), and sqlc.
#
# It carries NO daemon binary and no entrypoint. It is a base, not a runnable workspace.
# `qits-workspace-daemon`'s `docker/Dockerfile.workspace` layers the daemon on top of this image and
# entrypoints to it; that result is the image a workspace container runs.
#
# Provenance: extracted verbatim from the pre-split monolith's `workspace` stage in
# `docker/qits/Dockerfile`. That checkout was the only copy of this recipe and lived outside every
# repository, so no CI could build a workspace image. This repository is that home. The body below
# is unchanged apart from dropping ` AS workspace` from the `FROM` — the stage is the whole image
# now. Keep it that way: every pinned version here is a deliberate pin, and the comments explain
# why each package is installed.

# ---- the base: node and the screenshot renderer ---------------------------------------------
# `qits/build-images/node-browser-base` (qits-build-images-oci) is Debian bookworm with Node 24,
# Playwright's Chromium at a pinned version and a pinned font stack, recorded in
# /etc/qits-renderer-provenance. The `app` archetype's CI QA step runs `npm run test:browser` on the
# SAME image, so screenshot baselines an agent regenerates here match CI byte for byte. That is why
# the renderer is not installed in this file: one definition, two consumers.
#
# ONE LINE, ONE VERSION TOKEN, AND A MACHINE EDITS IT: qits-maintenance reads literal
# `ARG <NAME>=<image>:<tag>` defaults as docker pins and bumps the tag. Keep the value literal. The
# registry host is the public edge name, registry.qits.$QITS_DOMAIN — an address any docker build
# can pull on its own, not an in-network alias a builder's own registry config has to rewrite.
#
# The platform's public domain (qits-731). Global (declared before the first FROM) so BROWSER_BASE's
# default can read it; the release recipes pass `--opt build-arg:QITS_DOMAIN`.
ARG QITS_DOMAIN=wohlben.eu
ARG BROWSER_BASE=registry.qits.${QITS_DOMAIN}/qits/build-images/node-browser-base:2026.1222.134059

# The NDK and build-tools versions are read by two stages: the `android` stage installs them and
# workspace-base points ANDROID_NDK_HOME and PATH (apksigner, zipalign) at them. Declared once,
# here, and redeclared bare in each stage. Same pins as ci-slot's (qits-build-images-oci).
ARG ANDROID_NDK_VERSION=30.0.16248370
ARG ANDROID_BUILD_TOOLS_VERSION=37.0.0

# THE ANDROID LAYER (epic qits-2397, qits-4163): the SDK, Gradle and the JDK 21 that Gradle and AGP
# run on, built here and copied into workspace-base right after its base apt layer with `COPY --link`, as in
# ci-slot (qits-build-images-oci, ci-slot/Dockerfile, the source of every pin here). Its
# layers' digests then depend on this stage alone, so a bump of anything else in this file does not
# make a slow link re-pull these gigabytes (qits-1809, qits-1650). Everything is pinned by an ARG.
# They are third-party pins, which the dependency bump never moves (qits-1164): bump them by hand.
#
# - JDK 21, Temurin, at /opt/jdk-21. JDK 25 stays the workspace image's JAVA_HOME; Gradle is started with
#   JAVA_HOME=/opt/jdk-21 by the archetype scripts. The command-line tools' Java programs
#   (avdmanager, apkanalyzer, lint) run on it here as well.
# - Gradle, the distribution zip at /opt/gradle. Archetypes run `gradle`, never `./gradlew`, so no
#   build ever downloads a Gradle from services.gradle.org.
# - The SDK at /opt/android-sdk: the command-line tools (cmdline-tools/latest), then exactly the
#   packages below, licenses accepted non-interactively. sdkmanager checks each package against the
#   checksum in Google's repository manifest. Since cmdline-tools 24.0, `sdkmanager` is a shell
#   wrapper over the native "Android CLI" (`cmdline-tools/latest/bin/android`, x86_64 ELF): it
#   unpacks that CLI into $HOME/.android on first use (root's here, removed below; the `build`
#   user's on first use in a container) and needs no `--licenses` any more (kept for an older pin).
#   It collects usage data unless given `--no-metrics`, and even `--list_installed` takes a write
#   lock in /opt/android-sdk/.sdk and reaches dl.google.com, so it runs only here, as root, and
#   the check target checks the install by its package.xml files instead. build-tools carries
#   apksigner and zipalign. `platform-tools` has no versioned package path, so it comes at the
#   newest stable revision when this layer is built.
#
# THIS COPY OF ci-slot's STAGE HAS NO EMULATOR AND NO SYSTEM IMAGE: a workspace builds and signs the
# app but does not run instrumented tests, which need KVM and are CI's. They are the two largest
# trees, and leaving them out keeps every layer well under the registry's 1 GiB compressed layer cap.
#
# arm64: Google publishes no Linux arm64 build of the NDK, platform-tools or build-tools' native
# tools (aapt2, zipalign) — they are x86_64 ELF only. An arm64 build gets the JDK and Gradle and an
# empty /opt/android-sdk, and the check target skips the SDK checks there.
FROM debian:bookworm-slim AS android
ARG TARGETARCH
ARG TEMURIN_21_VERSION=21.0.13.1+2
ARG GRADLE_VERSION=9.9.4
ARG GRADLE_SHA256=b2e9488498a2495d12f499d55c9a16fc48b1961ef051d384e13276e333de9f9b
# The command-line tools zip names a build number (17093898 is cmdline-tools 24.0). There is one
# Linux zip, and the Android CLI inside it is x86_64 only.
ARG ANDROID_CMDLINE_TOOLS_BUILD=17093898
ARG ANDROID_CMDLINE_TOOLS_SHA256=c71a5ad028f8cd0ed744b0876beb0007f93d082a7ba3e215685bb2b6420da9d3
ARG ANDROID_PLATFORM=37.0
ARG ANDROID_BUILD_TOOLS_VERSION
ARG ANDROID_NDK_VERSION
ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl unzip \
    && rm -rf /var/lib/apt/lists/*
RUN set -eu; \
    case "${TARGETARCH}" in \
        amd64) jdk_arch=x64; \
               jdk_sha=bb8a93f9ae6e7a693b2b721e85dbeff26ae1a77447985a8d7afcdd9c7cf6222e ;; \
        arm64) jdk_arch=aarch64; \
               jdk_sha=8c72816a6b308842d5ed1f13e5826b69c567da4784f7238d7e800efa71fe54b1 ;; \
        *) echo "workspace image: no known Temurin 21 asset for TARGETARCH=${TARGETARCH}" >&2; exit 1 ;; \
    esac; \
    release=$(echo "${TEMURIN_21_VERSION}" | sed 's/+/%2B/'); \
    file=$(echo "${TEMURIN_21_VERSION}" | sed 's/+/_/'); \
    curl -fsSL -o /tmp/jdk.tar.gz \
        "https://github.com/adoptium/temurin21-binaries/releases/download/jdk-${release}/OpenJDK21U-jdk_${jdk_arch}_linux_hotspot_${file}.tar.gz"; \
    echo "${jdk_sha}  /tmp/jdk.tar.gz" | sha256sum -c -; \
    mkdir -p /opt/jdk-21; \
    tar -xzf /tmp/jdk.tar.gz --strip-components=1 -C /opt/jdk-21; \
    rm /tmp/jdk.tar.gz; \
    /opt/jdk-21/bin/java -version
RUN set -eu; \
    curl -fsSL -o /tmp/gradle.zip \
        "https://services.gradle.org/distributions/gradle-${GRADLE_VERSION}-bin.zip"; \
    echo "${GRADLE_SHA256}  /tmp/gradle.zip" | sha256sum -c -; \
    unzip -q /tmp/gradle.zip -d /tmp/gradle; \
    mv "/tmp/gradle/gradle-${GRADLE_VERSION}" /opt/gradle; \
    rm -rf /tmp/gradle /tmp/gradle.zip
RUN set -eu; \
    mkdir -p /opt/android-sdk; \
    if [ "${TARGETARCH}" != amd64 ]; then \
        echo "workspace image: no Linux ${TARGETARCH} build of the Android SDK host tools; /opt/android-sdk stays empty" >&2; \
        mkdir -p /opt/android-sdk-core /opt/android-ndk; \
        exit 0; \
    fi; \
    curl -fsSL -o /tmp/cmdline-tools.zip \
        "https://dl.google.com/android/repository/commandlinetools-linux-${ANDROID_CMDLINE_TOOLS_BUILD}_latest.zip"; \
    echo "${ANDROID_CMDLINE_TOOLS_SHA256}  /tmp/cmdline-tools.zip" | sha256sum -c -; \
    unzip -q /tmp/cmdline-tools.zip -d /tmp/cmdline-tools; \
    mkdir -p /opt/android-sdk/cmdline-tools; \
    mv /tmp/cmdline-tools/cmdline-tools /opt/android-sdk/cmdline-tools/latest; \
    rm -rf /tmp/cmdline-tools /tmp/cmdline-tools.zip; \
    export JAVA_HOME=/opt/jdk-21; \
    sdkmanager=/opt/android-sdk/cmdline-tools/latest/bin/sdkmanager; \
    yes | "$sdkmanager" --sdk_root=/opt/android-sdk --licenses >/dev/null; \
    "$sdkmanager" --sdk_root=/opt/android-sdk --install \
        platform-tools \
        "platforms;android-${ANDROID_PLATFORM}" \
        "build-tools;${ANDROID_BUILD_TOOLS_VERSION}" \
        "ndk;${ANDROID_NDK_VERSION}"; \
    "$sdkmanager" --sdk_root=/opt/android-sdk --list_installed; \
    rm -rf /opt/android-sdk/.temp /opt/android-sdk/.downloadIntermediates /root/.android; \
    chmod -R a+rX /opt/android-sdk; \
    mv /opt/android-sdk/ndk /opt/android-ndk; \
    mv /opt/android-sdk /opt/android-sdk-core

# The stage is named only so the `check` target at the foot of this file can build on it; a build
# that names no target gets the last stage, which is this one unchanged.
FROM ${BROWSER_BASE} AS workspace-base

ENV DEBIAN_FRONTEND=noninteractive

# git + a shell toolchain (setsid/kill come from util-linux/procps, needed for the registry's
# process-group termination), python, jq (JSON wrangling in scripts — e.g. the Claude Code
# statusline script on the shared /claude-home volume), and unzip. `inotify-tools` provides
# `inotifywait`, spawned per workspace by WorkspaceWatchService to push live working-tree changes
# (agent scaffolds a module/pom/test without a commit) out over the /events SSE channel so the file
# browser and detection refresh without a reload. `openssh-client` gives git an
# ssh transport for pushing/fetching ssh remotes — qits' own git verbs speak smart-HTTP to the
# in-process git server, but the devcontainer (which extends this image) pushes qits itself to an
# ssh origin, and VS Code only forwards the host ssh-agent into a container that has the client
# installed. `unzip` is required by the Maven wrapper: with
# `distributionType=only-script` the mvnw script silently falls back from the `.zip` distribution to
# `.tar.gz` when unzip is absent, which then fails `distributionSha256Sum` validation (the pinned sum
# is the zip's) — see the retired monolith's docs/issues/2026-07-05_workspace-image-cannot-build-fixture.md.
# `skopeo` is a real OCI client, needed by qits-artifacts' `qits` (OCI) userflow stories: they drive a
# `skopeo copy` push and pull against the registry the suite launches, and skip themselves when the
# binary is absent — so a workspace agent running that suite locally would see three stories quietly
# self-disable rather than fail.
RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        git \
        ca-certificates \
        curl \
        bash \
        gpg \
        jq \
        inotify-tools \
        openssh-client \
        unzip \
        util-linux \
        procps \
        python3 \
        python3-venv \
        tmux \
        ripgrep \
        fd-find \
        skopeo \
    && rm -rf /var/lib/apt/lists/*

# THE ANDROID LAYER (epic qits-2397), right after the base apt layer: the largest and the most
# rarely moved trees of the image, so they sit low. `--link` makes each COPY a layer of its own
# whose digest depends only on the `android` stage. The SDK is split into the core SDK and the NDK
# (and Gradle and JDK 21 are layers of their own) so no single OCI blob passes the registry's 1 GiB
# compressed layer cap (413) and BuildKit can push, pull and cache each tree independently. The
# emulator and the system image are not here: ci-slot has them, a workspace does not need them.
# JDK 21's cacerts joins the trust layout further down, with JDK 25's. JAVA_HOME stays JDK 25.
COPY --link --from=android /opt/android-sdk-core /opt/android-sdk
COPY --link --from=android /opt/android-ndk /opt/android-sdk/ndk
COPY --link --from=android /opt/gradle /opt/gradle
COPY --link --from=android /opt/jdk-21 /opt/jdk-21
ARG ANDROID_NDK_VERSION
ARG ANDROID_BUILD_TOOLS_VERSION
ENV ANDROID_HOME=/opt/android-sdk \
    ANDROID_SDK_ROOT=/opt/android-sdk \
    ANDROID_NDK_HOME=/opt/android-sdk/ndk/${ANDROID_NDK_VERSION}
ENV PATH="/opt/gradle/bin:$ANDROID_HOME/cmdline-tools/latest/bin:$ANDROID_HOME/platform-tools:$ANDROID_HOME/build-tools/${ANDROID_BUILD_TOOLS_VERSION}:$PATH"
# The workspace daemon runs every command as `bash -lc`, and Debian's /etc/profile resets PATH in a
# login shell, so the ENV above reaches only non-login processes. Like go and sqlc, the tools an
# agent types are linked into /usr/local/bin. On arm64 the SDK trees are empty and only gradle links.
RUN ln -s /opt/gradle/bin/gradle /usr/local/bin/gradle \
    && for tool in "cmdline-tools/latest/bin/sdkmanager" "cmdline-tools/latest/bin/avdmanager" \
            "platform-tools/adb" "build-tools/${ANDROID_BUILD_TOOLS_VERSION}/apksigner" \
            "build-tools/${ANDROID_BUILD_TOOLS_VERSION}/zipalign"; do \
         if [ -e "/opt/android-sdk/$tool" ]; then ln -s "/opt/android-sdk/$tool" "/usr/local/bin/$(basename "$tool")"; fi; \
       done

# Git invokes a credential helper for every HTTP remote it needs credentials for.  This one answers
# with the workspace's own QITS_TOKEN, and ONLY for the injected qits-githost authority
# (QITS_GIT_AUTH_HOST).  A checkout
# can contain arbitrary submodule remotes, so a generic helper which answered those too would
# disclose a platform credential to repository-controlled hosts.  Without QITS_TOKEN it answers
# nothing at all, and git falls through to its next helper.
COPY qits-git-credential /usr/local/bin/qits-git-credential
RUN chmod 0755 /usr/local/bin/qits-git-credential \
    && sh -n /usr/local/bin/qits-git-credential \
    # A runner-placed workspace container carries QITS_TOKEN, its own opaque token minted and
    # injected by qits-workspaces — and so does an admin or editor workspace container, even
    # though those stay DIRECT-placed on qits-containers — assert the helper answers straight from
    # it rather than discovering a regression the first time a workspace clones over https.
    && out=$(printf 'protocol=https\nhost=h\n\n' \
         | QITS_TOKEN=t QITS_GIT_AUTH_HOST=h /usr/local/bin/qits-git-credential get) \
    && case "$out" in \
         *"password=t"*) ;; \
         *) echo "qits-git-credential: QITS_TOKEN branch did not answer password=t" >&2; exit 1 ;; \
       esac \
    # Only QITS_GIT_AUTH_HOST answers: a sibling platform host (same estate, a different
    # authority) gets nothing, whether or not QITS_DOMAIN is set alongside it.
    && for no in ci.qits.d.eu; do \
         out=$(printf 'protocol=https\nhost=%s\n\n' "$no" \
           | QITS_TOKEN=t QITS_GIT_AUTH_HOST=githost.qits.d.eu QITS_DOMAIN=d.eu /usr/local/bin/qits-git-credential get); \
         [ -z "$out" ] || { echo "qits-git-credential: answered sibling platform host $no" >&2; exit 1; }; \
       done \
    && for no in a.b.qits.d.eu qits.d.eu githost.qits.d.eu.evil.com evil.com ci.qits.d.eu:8443; do \
         out=$(printf 'protocol=https\nhost=%s\n\n' "$no" \
           | QITS_TOKEN=t QITS_GIT_AUTH_HOST=githost.qits.d.eu /usr/local/bin/qits-git-credential get); \
         [ -z "$out" ] || { echo "qits-git-credential: answered $no" >&2; exit 1; }; \
       done \
    # QITS_TOKEN is the only credential the helper knows: assert no client-credentials mint has
    # come back into it (qits-876 retired the commissioned client pair).
    && { ! grep -q -e QITS_COMMISSIONED_CLIENT -e client_credentials /usr/local/bin/qits-git-credential \
         || { echo "qits-git-credential: the commissioned-pair mint is back" >&2; exit 1; }; }
# qits-3003's git mirror: the runner of a target with it keeps /run/qits-node/gitconfig (a
# read-only mount) pointing reads at the node mirror and pushes at githost. git silently ignores a
# missing include, so a container without the mount behaves exactly as before.
RUN printf '[credential]\n\thelper = /usr/local/bin/qits-git-credential\n[include]\n\tpath = /run/qits-node/gitconfig\n' > /etc/qits-gitconfig
# The same credential, for the hands that are not git: `qits-token` prints the bearer for a platform
# service (the release door, qits-ci's run list, …). Inert without the injected QITS_TOKEN; it
# carries its reasoning in its header. It exists because an agent that could push, build and test
# inside a workspace still could not release from it without reverse-engineering the door
# (integrator.md, ad-hoc workspace 351, 2026-08-20).
#
# THESE TWO EXIST BECAUSE THERE WAS NO CLI, AND THERE IS ONE NOW: `qits`, at the foot of this file.
# It is what an agent should reach for first, and the block down there says why it sits last rather
# than here beside its ancestors. NEITHER IS RETIRED BY IT, which is worth stating so nobody reads
# the new block as a replacement: `qits-git-credential` is the helper /etc/qits-gitconfig names, so
# git itself runs it on every HTTP remote and no agent decision is involved; `qits-token` is named by
# the workspace guide and by action scripts written against it.
#
# There was a third, `qits-npm-ci`, which rewrote a lockfile's `resolved` origins for the duration of
# an install. It is gone (qits-731): the registries are public names that resolve everywhere, so a
# lockfile already names an address a workspace can reach, and nothing rewrites one.
COPY qits-token /usr/local/bin/qits-token
RUN chmod 0755 /usr/local/bin/qits-token \
    && sh -n /usr/local/bin/qits-token \
    # QITS_TOKEN is printed and the audience argument is ignored outright — assert it straight away
    # rather than finding out via a 403 from the wrong audience.
    && out=$(QITS_TOKEN=t /usr/local/bin/qits-token x) \
    && [ "$out" = t ] \
    # Without QITS_TOKEN it must refuse, and no client-credentials mint may have come back into it
    # (qits-876 retired the commissioned client pair).
    && { ! /usr/local/bin/qits-token x 2>/dev/null \
         || { echo "qits-token: answered without QITS_TOKEN" >&2; exit 1; }; } \
    && { ! grep -q -e QITS_COMMISSIONED_CLIENT -e client_credentials /usr/local/bin/qits-token \
         || { echo "qits-token: the commissioned-pair mint is back" >&2; exit 1; }; }
# `ripgrep`/`fd-find` are general CLI tools (they benefit action scripts) and are also where kimi's
# search tools resolve `rg`/`fd` on PATH — the npm-installed kimi bundle below ships only the `kimi`
# CLI itself, not the sidekicks a desktop install carries. Debian names fd `fdfind`, which kimi handles.

# JDK 25 (Temurin, via the Adoptium apt repo). The projects this image builds — the Quarkus+Angular
# fixture and qits itself — target `maven.compiler.release=25`, so JDK 17 (bookworm's default openjdk)
# cannot compile them.
RUN install -d -m 0755 /etc/apt/keyrings \
    && curl -fsSL https://packages.adoptium.net/artifactory/api/gpg/key/public \
        | gpg --dearmor -o /etc/apt/keyrings/adoptium.gpg \
    && echo "deb [signed-by=/etc/apt/keyrings/adoptium.gpg] https://packages.adoptium.net/artifactory/deb bookworm main" \
        > /etc/apt/sources.list.d/adoptium.list \
    && apt-get update \
    && apt-get install -y --no-install-recommends temurin-25-jdk \
    && rm -rf /var/lib/apt/lists/* \
    # The Temurin deb installs to an arch-suffixed path (temurin-25-jdk-amd64 / -arm64) and puts
    # java/javac on PATH via alternatives, but sets no JAVA_HOME. Tools that discover the JDK by
    # JAVA_HOME rather than PATH — the VS Code Java extension / jdtls, and the jdtls-lsp Claude
    # plugin — then report "no Java runtime" despite java being installed. Pin a stable, arch-agnostic
    # symlink and export JAVA_HOME so every consumer (workspace containers + the devcontainer that
    # extends this image) finds it.
    && ln -s /usr/lib/jvm/temurin-25-jdk-* /usr/lib/jvm/temurin-25
ENV JAVA_HOME=/usr/lib/jvm/temurin-25

# Opt out of Quarkus build-time analytics non-interactively. Without a stored consent decision the
# Quarkus Maven plugin prompts "Do you agree to contribute anonymous build time data…" on every
# build — a blocker on a fresh, ephemeral container that has no ~/.redhat consent file yet. This env
# var (the config form of quarkus.analytics.disabled) disables it for every Quarkus build in the
# image: the devcontainer's reactor builds, the app-image build stage below, and each workspace
# container's fixture/agent builds.
ENV QUARKUS_ANALYTICS_DISABLED=true

# Same treatment for the Angular CLI: without a stored decision (~/.angular-config.json) it prompts
# "Would you like to share pseudonymous usage data…" on the first ng invocation. NG_CLI_ANALYTICS=false
# disables it non-interactively for every Angular build (Quinoa's frontend build + fixture builds).
ENV NG_CLI_ANALYTICS=false

# Every frontend's `ng test` runs the @angular/build:unit-test builder, i.e. vitest. A one-shot run
# (no TTY, so watch is off) forks os.availableParallelism() - 1 workers; the container has no CPU
# quota, so that is the host's CPU count minus one: 11 on the 12-CPU host. Each worker loads its
# own jsdom, about 250 MB. Measured in a workspace for qits-1817: qits-ci-frontend's one-shot
# `ng test` took ~3.2 GB of anonymous memory with 11 workers against the workspace's 4 GB memory
# limit, and ~1.2 GB with 2 workers (it ran faster too). Over the limit, the kernel OOM-kills the
# `ng` process or the agent session (`claude`) itself. Vitest reads VITEST_MAX_WORKERS when it
# resolves its config, so this caps every `ng test` in every repository without touching
# package.json or angular.json; an explicit --max-workers still wins. Note that the OOM log names
# the `ng` process `ng test --watch` even for `--watch=false`: the kernel keeps 15 characters of
# the process title. Workers show as `MainThread`.
ENV VITEST_MAX_WORKERS=2

# Node.js comes from the base (NodeSource, Node 24, corepack enabled); pnpm through corepack.
RUN corepack prepare pnpm@latest --activate

# ---- The docker CLI, for admin workspaces ---------------------------------------------------
# THE CLIENT ONLY, AND IT REACHES NOTHING BY ITSELF. `docker-ce-cli` is the `docker` command and
# nothing else: no daemon, no containerd, no socket. A workspace container has no docker socket
# unless it was created in ADMIN MODE (qits-workspaces' Workspace.admin — a per-workspace posture
# somebody asked for at creation, which qits-containers renders as the one bind plus the socket's
# own group), and in every other workspace this binary is inert: `docker ps` there answers "Cannot
# connect to the Docker daemon at unix:///var/run/docker.sock", which is the honest state.
#
# It is in the BASE rather than in a second image, because a second image is a second thing to
# build, tag, pin and keep matched — and the whole difference between the two would be 40 MB of CLI
# that does nothing without a bind only the platform can grant. The privilege is the socket; a
# client with no socket is a client with nothing to talk to.
#
# Docker's own apt repository, keyring-verified, arch-resolved by apt — the same shape as the
# Adoptium and NodeSource repositories above, and the reason this is not a static tarball pinned per
# architecture. The version floats with the repository like node's does: a CLI speaks to a daemon
# older and newer than itself by design (API version negotiation), so a pin here would buy nothing
# and would go stale against whatever docker the host runs.
RUN install -d -m 0755 /etc/apt/keyrings \
    && curl -fsSL https://download.docker.com/linux/debian/gpg \
        | gpg --dearmor -o /etc/apt/keyrings/docker.gpg \
    && echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.gpg] https://download.docker.com/linux/debian bookworm stable" \
        > /etc/apt/sources.list.d/docker.list \
    && apt-get update \
    && apt-get install -y --no-install-recommends docker-ce-cli \
    && rm -rf /var/lib/apt/lists/* \
    # The client, and only the client: a daemon in this image would be a second docker on the host's
    # network with none of the platform's rules, so assert what the layer installed rather than
    # trusting the package name to keep meaning what it means today.
    && [ -x /usr/bin/docker ] \
    && ! command -v dockerd

# ---- Screenshot-test renderer ----------------------------------------------------------------
# Inherited from the base (see the top of this file): Playwright's Chromium under
# PLAYWRIGHT_BROWSERS_PATH=/opt/ms-playwright, the pinned fonts, and /etc/qits-renderer-provenance.
# Check here that the base still carries them, so a base without a renderer fails this build.
RUN test -n "${PLAYWRIGHT_BROWSERS_PATH}" \
    && grep -q '^chromium=' /etc/qits-renderer-provenance \
    && cat /etc/qits-renderer-provenance

# ---- A browser the coding agent can drive ----------------------------------------------------
# Microsoft's Playwright MCP server, so a coding agent can open what it serves (`ng serve`, a
# Quarkus dev server), click through it, take screenshots and read the console and network.
# qits-workspace-daemon attaches `qits-browser-mcp` to every Claude launch as the stdio MCP server
# `browser`; that script holds the flags and points the server at the base's Chromium, so this layer
# adds no second browser.
#
# THE PLAYWRIGHT PIN STAYS ONE PIN: the base's, recorded as `playwright=` in
# /etc/qits-renderer-provenance. @playwright/mcp is built on a Playwright alpha of its own, so its
# version cannot be that pin; PLAYWRIGHT_MCP_VERSION names the release built on the same
# major.minor, and the check below fails the build when the base moves to another one. When it
# does, pick the @playwright/mcp release whose `playwright` dependency has the new major.minor.
# npm-global for the same reason as the language servers below: it lands in /usr/bin for the
# arbitrary runtime uid.
ARG PLAYWRIGHT_MCP_VERSION=0.0.80
RUN npm install -g @playwright/mcp@${PLAYWRIGHT_MCP_VERSION} \
    && rm -rf /root/.npm \
    && base="$(sed -n 's/^playwright=\([0-9]*\.[0-9]*\).*/\1/p' /etc/qits-renderer-provenance)" \
    && mcp="$(node -p "require('$(npm root -g)/@playwright/mcp/node_modules/playwright-core/package.json').version" | cut -d. -f1,2)" \
    && { [ -n "$base" ] && [ "$base" = "$mcp" ] || { \
         echo "@playwright/mcp ${PLAYWRIGHT_MCP_VERSION} is built on Playwright $mcp, the base bakes $base: pick the release on $base" >&2; \
         exit 1; }; } \
    && playwright-mcp --help >/dev/null
COPY qits-browser-mcp /usr/local/bin/qits-browser-mcp
RUN chmod 0755 /usr/local/bin/qits-browser-mcp && sh -n /usr/local/bin/qits-browser-mcp

# The coding agent (Claude Code) runs inside this container — the single biggest executor of
# arbitrary commands in the sandbox. Bake the CLI in at a pinned version (bump CLAUDE_CODE_VERSION
# to any published release; the build fails loudly if it doesn't exist). The native installer
# (claude.ai/install.sh) downloads the standalone binary into ~/.local/bin; we relocate it to
# /usr/local/bin so it's on PATH for the arbitrary runtime uid the container runs as. Auto-updates
# are disabled (immutable image — bump the ARG to upgrade).
ARG CLAUDE_CODE_VERSION=2.1.337
RUN curl -fsSL https://claude.ai/install.sh | bash -s ${CLAUDE_CODE_VERSION} \
    && cp -L /root/.local/bin/claude /usr/local/bin/claude \
    && rm -rf /root/.local/bin/claude /root/.local/share/claude /root/.claude
ENV DISABLE_AUTOUPDATER=1

# Kimi Code CLI — the second coding-agent harness (the retired monolith's docs/epics/qits-coding-agents/feature-ideas/kimi-code-harness.md).
# Installed from npm, not the vendor's own installer (code.kimi.com/kimi-code/install.sh): that host
# resolves to a Volcengine anti-DDoS address this estate's egress cannot reach (qits-1520, since
# 2026-10-23), so every cold build of this layer failed outright. The same vendor also publishes the
# identical CLI as `@moonshot-ai/kimi-code` on npm — a trusted-publisher release built by GitHub
# Actions in MoonshotAI/kimi-code, not a third-party mirror — so it is fetched the same way the
# @playwright/mcp layer above is: `npm install -g` plus an exact-version check. The version is pinned
# via the ARG below, same as Claude Code; the exact-match check makes a wrong or missing version fail
# the build loudly rather than shipping a silent mismatch — a missing `kimi` fails the comparison on
# its own, since the `kimi --version` capture itself fails first. npm 11 skips the package's own
# postinstall script by default (its allowScripts policy); that's fine here, because all the script
# does is rename a leftover Python `kimi` shim it finds on PATH out of the way. The optional dependency
# node-pty does not install either — no prebuilt binary for this platform/Node combination, and no
# compiler in this image to build one from source — which is also fine: node-pty is only lazily
# imported by the package's web UI terminal, never by the headless agent this image runs, so there's
# no reason to add build-essential just to satisfy it. `rg`/`fd` still come from the base apt layer
# above (see the comment near the top of this file), not from the bundle, so it never reaches out to
# code.kimi.com for them either. The update preflight is disabled (immutable image — bump the ARG to
# upgrade).
ARG KIMI_CODE_VERSION=0.28.1
RUN npm install -g @moonshot-ai/kimi-code@${KIMI_CODE_VERSION} \
    && rm -rf /root/.npm \
    && v="$(kimi --version)" \
    && { [ "$v" = "${KIMI_CODE_VERSION}" ] || { \
         echo "kimi --version printed '${v}', expected ${KIMI_CODE_VERSION}: npm install -g @moonshot-ai/kimi-code@${KIMI_CODE_VERSION} did not land the pinned release" >&2; \
         exit 1; }; }
ENV KIMI_CODE_NO_AUTO_UPDATE=1

# Language servers for the coding agent's LSP plugins (jdtls-lsp / typescript-lsp from the
# claude-plugins-official marketplace — see the retired monolith's docs/epics/qits-coding-agents/features/2026-07-07_agent-lsp-plugins.md). The
# plugins only *wire up* a language server that must already be on PATH; they do not bundle one. The
# binaries are HOME-independent common toolchain (unlike the plugins themselves, which live on the
# shared /claude-home volume and are installed at runtime), so they belong in the image next to the
# JDK/Node they build on.
#
# typescript-lsp -> `typescript-language-server` (+ `typescript`) on PATH, installed npm-global so
# it lands in /usr/bin for the arbitrary runtime uid.
RUN npm install -g typescript-language-server typescript

# jdtls-lsp -> `jdtls` on PATH (Eclipse JDT language server; needs a JDK — temurin-25 above). The
# distribution ships a `bin/jdtls` python launcher; unpack it under /opt and symlink the launcher
# onto PATH. Pinned to a snapshot tarball via ARG so a build can bump/repin without editing the
# recipe; `bin/jdtls` presence is asserted so a structure change fails the build loudly rather than
# at agent runtime.
ARG JDTLS_URL=https://download.eclipse.org/jdtls/snapshots/jdt-language-server-latest.tar.gz
# `--no-same-owner`: every entry in Eclipse's tarball is owned by 1001380000:1001380000 (their
# OpenShift build host), which is outside a rootless/user-namespaced docker's id map — buildkitd on
# such a runner fails the extract with "failed to Lchown ... (Hint: try increasing the number of
# subordinate IDs in /etc/subuid and /etc/subgid)". There is no host-side fix for that; the image
# just must not produce files above the mappable range in the first place (qits-556).
RUN mkdir -p /opt/jdtls \
    && curl -fsSL "${JDTLS_URL}" -o /tmp/jdtls.tar.gz \
    && tar -xz --no-same-owner -C /opt/jdtls -f /tmp/jdtls.tar.gz \
    && rm -f /tmp/jdtls.tar.gz \
    && test -f /opt/jdtls/bin/jdtls \
    && ln -s /opt/jdtls/bin/jdtls /usr/local/bin/jdtls

# Go and gopls (qits-3104, qits-3163, epic qits-3101), so agents can build and navigate Go repositories.
# gopls-lsp from the same marketplace wires up `gopls` the way the plugins above wire up theirs.
#
# Go comes from go.dev's release tarball, pinned by version AND by sha256 per architecture, so a
# changed or truncated download fails the build. gopls is built with that Go at a pinned version:
# gopls v0.24 needs Go 1.27, so move gopls with Go: its go.mod names the Go it needs. Both dial the open internet,
# like the Temurin and jdtls layers: the build has no platform credential (see the qits CLI layer).
# To move Go, change GO_VERSION and both sums from https://go.dev/dl/?mode=json&include=all.
#
# go, gofmt and gopls are symlinked into /usr/local/bin, not added to PATH by ENV: the daemon runs
# every command as `bash -lc`, and Debian's /etc/profile resets PATH in a login shell.
#
# GOPATH (the module cache) and GOCACHE (the build cache) sit at fixed, world-writable paths beside
# the other build caches. Not under HOME: agent launches set HOME to /claude-home, a volume every
# container on the estate shares, and in a project agent container /workspace is the checkout.
# GOTOOLCHAIN=local keeps the pinned Go: a go.mod that asks for a newer one fails loudly instead of
# downloading a toolchain at run time.
#
# sqlc (qits-3131, owner ruling 2026-12-04): a Go service on Postgres generates its data layer on
# pgx from SQL files with it, so an agent regenerates what CI checks. Same version as ci-slot: the
# static release binary from GitHub, pinned by version and sha256 per architecture.
ARG GO_VERSION=1.27.4
ARG GO_SHA256_AMD64=7226736c2339719cda28fbf3a54d71aa63bcefe376e98cef00034268dab24840
ARG GO_SHA256_ARM64=3392582988a273a87ab5043ee1b2c9c17a2c3c00580bf9326c47a2e0aaaeac92
ARG GOPLS_VERSION=v0.24.0
ARG SQLC_VERSION=1.31.1
ARG SQLC_SHA256_AMD64=497ae4fcdfa64c5b0c311ffe4c2bd991e43991e82e5367792ed78bc2dca27354
ARG SQLC_SHA256_ARM64=b7cae247740d0c51a1e657479e5b2d21e6fef428f596682a01bc55bf4ab8a23d
ENV GOPATH=/caches/go \
    GOCACHE=/caches/go-build \
    GOTOOLCHAIN=local
RUN arch="$(dpkg --print-architecture)" \
    && case "$arch" in \
         amd64) sum="${GO_SHA256_AMD64}"; sqlc_sum="${SQLC_SHA256_AMD64}" ;; \
         arm64) sum="${GO_SHA256_ARM64}"; sqlc_sum="${SQLC_SHA256_ARM64}" ;; \
         *) echo "go: no pinned sha256 for architecture $arch" >&2; exit 1 ;; \
       esac \
    && curl -fsSL "https://go.dev/dl/go${GO_VERSION}.linux-${arch}.tar.gz" -o /tmp/go.tar.gz \
    && echo "${sum}  /tmp/go.tar.gz" | sha256sum -c - \
    && tar -xz --no-same-owner -C /usr/local -f /tmp/go.tar.gz \
    && rm -f /tmp/go.tar.gz \
    && ln -s /usr/local/go/bin/go /usr/local/bin/go \
    && ln -s /usr/local/go/bin/gofmt /usr/local/bin/gofmt \
    && [ "$(go env GOVERSION)" = "go${GO_VERSION}" ] \
    && GOBIN=/usr/local/bin go install "golang.org/x/tools/gopls@${GOPLS_VERSION}" \
    && gopls version | grep -qF "golang.org/x/tools/gopls ${GOPLS_VERSION}" \
    && curl -fsSL "https://github.com/sqlc-dev/sqlc/releases/download/v${SQLC_VERSION}/sqlc_${SQLC_VERSION}_linux_${arch}.tar.gz" \
         -o /tmp/sqlc.tar.gz \
    && echo "${sqlc_sum}  /tmp/sqlc.tar.gz" | sha256sum -c - \
    && install -d /opt/sqlc \
    && tar -xz --no-same-owner -C /opt/sqlc -f /tmp/sqlc.tar.gz sqlc \
    && rm -f /tmp/sqlc.tar.gz \
    && ln -s /opt/sqlc/sqlc /usr/local/bin/sqlc \
    && [ "$(sqlc version)" = "v${SQLC_VERSION}" ] \
    # Drop the caches the gopls build filled, then leave both empty and writable for any uid.
    && rm -rf "${GOPATH}" "${GOCACHE}" \
    && install -d -m 1777 "${GOPATH}" "${GOCACHE}"

# gomobile and gobind (epic qits-2397): `gomobile bind` builds the Go core of the Android app into an
# .aar and execs gobind for the Java bindings, so both go next to go. Same pseudo-version as ci-slot
# (golang.org/x/mobile has no tags). No `gomobile init`: with the NDK installed, `gomobile bind`
# reads ANDROID_NDK_HOME. The build caches are emptied again for any uid, as above.
ARG GOMOBILE_VERSION=v0.0.0-20261210021432-8278c22f72ca
RUN GOBIN=/usr/local/bin go install -trimpath \
        "golang.org/x/mobile/cmd/gomobile@${GOMOBILE_VERSION}" \
        "golang.org/x/mobile/cmd/gobind@${GOMOBILE_VERSION}" \
    && rm -rf "${GOPATH}" "${GOCACHE}" \
    && install -d -m 1777 "${GOPATH}" "${GOCACHE}"

# Mount point for the shared credential volume (qits.workspace.claude-volume, default
# qits_shared_dot_claude). Agent launches set HOME here so `claude` reads the operator's one-time
# OAuth login (~/.claude) off the volume — see docker/workspace/agent-login.sh. World-writable so
# the empty named volume initializes writable and the arbitrary-uid container can write to it.
RUN mkdir -p /claude-home && chmod 0777 /claude-home

# Mount points for the shared build caches (qits.workspace.maven-volume / pnpm-volume, default
# qits_shared_m2 / qits_shared_pnpm). qits mounts these into every workspace container AND its own
# devcontainer, and points Maven (-Dmaven.repo.local=/caches/m2 via MAVEN_OPTS) and pnpm
# (npm_config_store_dir=/caches/pnpm/store) at them — so a dependency downloaded by one build is
# reused by every other. World-writable for the same reason as /claude-home (empty named volume,
# arbitrary-uid container).
# /caches/gradle is the Gradle user home's place beside them (epic qits-2397). The image sets no
# GRADLE_USER_HOME: whoever runs Gradle names it.
RUN mkdir -p /caches/m2 /caches/pnpm/store /caches/gradle && chmod -R 0777 /caches

# Cloned repositories live here; DockerExecutor execs commands with -w /workspace. The container
# runs as an arbitrary host uid (--user $(id -u)) with no matching passwd entry, so make /workspace
# world-writable (the clone happens as that uid) and point HOME at it so git/tools have somewhere to
# write. Git only ever uses the repo-local config qits sets after cloning.
RUN mkdir -p /workspace && chmod 0777 /workspace
ENV HOME=/workspace
WORKDIR /workspace

# The container runs as an arbitrary uid that owns neither /workspace (created here as root) nor
# necessarily every cloned file, which trips git's "detected dubious ownership" guard and would fail
# every container-side git verb. The whole container is a single-tenant sandbox, so mark all
# directories safe (system-wide, at build time as root).
RUN git config --system --add safe.directory '*'

# --- what a build inside a workspace needs ---------------------------------------------------------
# Everything above equips the container to RUN a toolchain. These two lines are what let it BUILD
# the platform's own repositories, and both address the same root cause: this image is entered as an
# arbitrary uid on a network whose addresses it does not know, and Maven and PostgreSQL each refuse
# to work under exactly one of those conditions. Measured on the live platform, where
# `./mvnw verify` on a qits repository failed in three seconds on the first and, once past it, went
# on to fail every embedded-PostgreSQL test on the second.
#
# The reasoning for each is in the script and the settings file; they are commented at length
# because both failures name a symptom far from the cause.
#
# /etc/passwd IS GROUP-WRITABLE, WHICH IS A DELIBERATE TRADE. Group 0 is the group the container
# runs with, so the profile snippet can append its own entry; this is the arbitrary-uid convention
# Red Hat documents for OpenShift images (`chmod g=u /etc/passwd`) and it is the only mechanism that
# works for a uid chosen after the image is built, short of preloading an NSS shim into every
# process. What it costs: a container process can write a passwd entry, and `su` is setuid, so
# in-container root is reachable from inside. That is judged acceptable HERE and would not be
# elsewhere — this container is a single-tenant sandbox whose entire purpose is executing arbitrary
# agent code, it already runs with a world-writable /workspace and holds its own platform
# credential, and it mounts no docker socket, so in-container root grants no reach the session did
# not already have. If that judgement is ever revisited, libnss-wrapper is the alternative and the
# profile snippet is the only caller to change.
# The settings carry QITS_TOKEN as a bearer header, no username or password at all, and the
# profile snippet below applies them whenever a workspace carries a token. See the file's own header
# for the full reasoning.
#
# qits-node-artifacts.sh (qits-3004) is the one shared reader of /run/qits-node/artifacts.env — the
# node-routed lease's own mirror addresses — for both this profile and the npm shim below. It is
# installed under /etc/qits/ beside the settings file it is not: those two scripts `.` it, they
# never `.` artifacts.env itself. See its own header for why.
#
# qits-goauth (qits-3356) is the command the profile names as GOAUTH: it answers the two https
# platform hosts with QITS_TOKEN, as a CI step's does. It holds no token. test-go-profile.sh, run by
# the `check` target, proves the Go part of the profile.
COPY qits-node-artifacts.sh /etc/qits/qits-node-artifacts.sh
COPY qits-maven-settings-token.xml /etc/qits/maven-settings-token.xml
COPY qits-goauth /etc/qits/qits-goauth
COPY qits-workspace-profile.sh /etc/profile.d/qits-workspace.sh
RUN chmod 0644 /etc/qits/qits-node-artifacts.sh /etc/qits/maven-settings-token.xml /etc/profile.d/qits-workspace.sh \
    && chmod 0755 /etc/qits/qits-goauth \
    && sh -n /etc/qits/qits-goauth \
    && chmod g=u /etc/passwd \
    # Sourced by two different scripts below; a syntax error in it has to break the BUILD too.
    && bash -n /etc/qits/qits-node-artifacts.sh \
    # A login shell must survive this file, so a syntax error has to break the BUILD, not every
    # command in every workspace: bash -n parses without executing.
    && bash -n /etc/profile.d/qits-workspace.sh \
    # QITS_TOKEN must select the token settings: assert the profile names them rather than
    # discovering at run time that a workspace build is quietly going to stock Maven Central.
    && out=$(QITS_TOKEN=t bash -c '. /etc/profile.d/qits-workspace.sh; echo $MAVEN_ARGS') \
    && case "$out" in \
         *maven-settings-token.xml*) ;; \
         *) echo "qits-workspace-profile.sh: QITS_TOKEN did not select the token settings (MAVEN_ARGS=$out)" >&2; exit 1 ;; \
       esac \
    # QITS_TOKEN is the only credential the profile knows: a container holding a commissioned
    # client pair and no token must get no settings at all (qits-876 retired the pair and its
    # HTTP-Basic settings file, which must not come back either).
    && out=$(env -u QITS_TOKEN -u MAVEN_ARGS QITS_COMMISSIONED_CLIENT_ID=i QITS_COMMISSIONED_CLIENT_SECRET=s \
         bash -c '. /etc/profile.d/qits-workspace.sh; echo $MAVEN_ARGS') \
    && { [ -z "$out" ] \
         || { echo "qits-workspace-profile.sh: a commissioned pair selected settings (MAVEN_ARGS=$out)" >&2; exit 1; }; } \
    && { [ ! -e /etc/qits/maven-settings.xml ] \
         || { echo "/etc/qits/maven-settings.xml: the commissioned-pair settings are back" >&2; exit 1; }; } \
    # The settings file must be well-formed and carry the httpHeaders block on both <server>
    # entries — xmllint where the image has it (it does not, by default), a grep count otherwise.
    && if command -v xmllint >/dev/null 2>&1; then \
         xmllint --noout /etc/qits/maven-settings-token.xml; \
       else \
         [ "$(grep -c '<httpHeaders>' /etc/qits/maven-settings-token.xml)" = 2 ]; \
       fi \
    # qits-3004: a node-routed lease's /run/qits-node/artifacts.env overrides either Maven URL;
    # absent or empty must change nothing (byte for byte what the profile derived on its own), a
    # key set empty or a junk line must be ignored, and a key that is there must win.
    && rm -f /run/qits-node/artifacts.env \
    && out=$(QITS_DOMAIN=t.example bash -c '. /etc/profile.d/qits-workspace.sh; printf "%s|%s" "$QITS_MAVEN_REPOSITORY_URL" "$QITS_MAVEN_CENTRAL_URL"') \
    && derived="https://registry.qits.t.example/artifacts/maven/maven|https://registry.qits.t.example/artifacts/maven/central" \
    && { [ "$out" = "$derived" ] \
         || { echo "qits-workspace-profile.sh: no artifacts.env changed the derived URLs ($out)" >&2; exit 1; }; } \
    && mkdir -p /run/qits-node && : > /run/qits-node/artifacts.env \
    && out=$(QITS_DOMAIN=t.example bash -c '. /etc/profile.d/qits-workspace.sh; printf "%s|%s" "$QITS_MAVEN_REPOSITORY_URL" "$QITS_MAVEN_CENTRAL_URL"') \
    && { [ "$out" = "$derived" ] \
         || { echo "qits-workspace-profile.sh: an empty artifacts.env changed the derived URLs ($out)" >&2; exit 1; }; } \
    && printf 'JUNK LINE WITH NO EQUALS\n# a comment\nQITS_NODE_MAVEN_REPOSITORY_URL=http://10.0.0.5:47380/artifacts/registry/artifacts/maven/maven\nQITS_NODE_MAVEN_CENTRAL_URL=\n' \
         > /run/qits-node/artifacts.env \
    && out=$(QITS_DOMAIN=t.example bash -c '. /etc/profile.d/qits-workspace.sh; printf "%s|%s" "$QITS_MAVEN_REPOSITORY_URL" "$QITS_MAVEN_CENTRAL_URL"') \
    && { [ "$out" = "http://10.0.0.5:47380/artifacts/registry/artifacts/maven/maven|https://registry.qits.t.example/artifacts/maven/central" ] \
         || { echo "qits-workspace-profile.sh: artifacts.env did not override only the repository URL ($out)" >&2; exit 1; }; } \
    && printf 'QITS_NODE_MAVEN_REPOSITORY_URL=http://10.0.0.5:47380/artifacts/registry/artifacts/maven/maven\nQITS_NODE_MAVEN_CENTRAL_URL=http://10.0.0.5:47380/artifacts/registry/artifacts/maven/central\n' \
         > /run/qits-node/artifacts.env \
    && out=$(QITS_DOMAIN=t.example bash -c '. /etc/profile.d/qits-workspace.sh; printf "%s|%s" "$QITS_MAVEN_REPOSITORY_URL" "$QITS_MAVEN_CENTRAL_URL"') \
    && { [ "$out" = "http://10.0.0.5:47380/artifacts/registry/artifacts/maven/maven|http://10.0.0.5:47380/artifacts/registry/artifacts/maven/central" ] \
         || { echo "qits-workspace-profile.sh: artifacts.env did not override both Maven URLs ($out)" >&2; exit 1; }; } \
    && rm -rf /run/qits-node

# The same settings for the language server (qits-2962). jdt.ls resolves dependencies through its
# embedded m2e, which never reads MAVEN_ARGS, so the profile above never reached it: it dialled both
# hosts with no credential and got 401. `jdtls` on PATH becomes a launcher that hands m2e the token
# settings as its global settings, through a plugin customization, whenever QITS_TOKEN is set; the
# launcher's header has the reasoning, including why no settings.xml path in the image or in HOME
# could do this. `mvn` and `./mvnw` are untouched and keep getting the file once, via MAVEN_ARGS.
# The jdtls layer above still installs its symlink; it is repointed here rather than there so a
# change to this launcher does not re-download jdtls and rebuild every layer after it.
COPY qits-jdtls-plugin-customization.ini /etc/qits/jdtls-plugin-customization.ini
COPY qits-jdtls.sh /usr/local/libexec/qits/jdtls
RUN chmod 0644 /etc/qits/jdtls-plugin-customization.ini \
    && chmod 0755 /usr/local/libexec/qits/jdtls \
    && ln -sfn /usr/local/libexec/qits/jdtls /usr/local/bin/jdtls \
    && sh -n /usr/local/bin/jdtls \
    && grep -qxF 'org.eclipse.m2e.core/eclipse.m2.globalSettingsFile=/etc/qits/maven-settings-token.xml' \
         /etc/qits/jdtls-plugin-customization.ini \
    # Run the real python launcher end to end against a stub java that prints the JVM's arguments:
    # with QITS_TOKEN the customization must reach the JVM...
    && printf '%s\n' '#!/bin/sh' \
         'if [ "$1" = -version ]; then echo "openjdk version \"25\""; else printf "%s\n" "$@"; fi' \
         > /tmp/stub-java \
    && chmod 0755 /tmp/stub-java \
    && out=$(QITS_TOKEN=t /usr/local/bin/jdtls --java-executable=/tmp/stub-java) \
    && { printf '%s\n' "$out" | grep -qxF -- '-Declipse.pluginCustomization=/etc/qits/jdtls-plugin-customization.ini' \
         || { echo "jdtls: QITS_TOKEN did not hand m2e the token settings" >&2; exit 1; }; } \
    # ...and without it, a commissioned client pair included, nothing may (the profile's rule), while
    # the launcher still starts the server.
    && out=$(env -u QITS_TOKEN QITS_COMMISSIONED_CLIENT_ID=i QITS_COMMISSIONED_CLIENT_SECRET=s \
         /usr/local/bin/jdtls --java-executable=/tmp/stub-java) \
    && { printf '%s\n' "$out" | grep -qxF -- '-jar' \
         || { echo "jdtls: the launcher did not start the server without QITS_TOKEN" >&2; exit 1; }; } \
    && { ! printf '%s\n' "$out" | grep -q pluginCustomization \
         || { echo "jdtls: settings were applied without QITS_TOKEN" >&2; exit 1; }; } \
    && rm -f /tmp/stub-java

# npm's registries, which the environment cannot fully carry. `npm_config_@qits:registry` is npm's
# only spelling for the scope and is neither a POSIX env name (qits-containers refuses it,
# deliberately) nor something a shell can export — so it is injected per-invocation by a shim ahead
# of the real npm on PATH. The shim's header carries the full reasoning, including why a .npmrc
# cannot do this job.
#
# It shadows `npm`, which is worth stating plainly: `command -v npm` reports /usr/local/bin/npm here.
# That is the cost of covering the invocations nobody types — Quinoa resolves `npm` from PATH and
# spawns it straight from the Maven JVM, so a shell function or alias would miss exactly the builds
# that matter most.
#
# It shadows `npx` too (qits-2254), via a symlink to the same script: /usr/bin/npx is the real npm's
# own npx-cli.js, a separate executable that bypassed the npm shim entirely, so a fetching npx inside
# a repository whose project .npmrc names the platform hosts went out with no credential and answered
# E401. The symlink keeps the invoked name, which is how the shim tells npm and npx apart.
#
# Both registries are code plus QITS_DOMAIN (qits-731): the @qits scope at
# https://registry.qits.<domain>/artifacts/npm/npm/ and everything else through the npmjs cache at
# https://registry.qits.<domain>/artifacts/npm/npmjs/. The host wants the container's QITS_TOKEN as a bearer,
# and npm's per-host `//<host>/:_authToken` key is the same non-exportable kind of name as the
# scope's, so the shim carries that too.
COPY qits-npm-shim.sh /usr/local/bin/npm
# Every npm call below writes a debug log to $HOME/.npm/_logs, and HOME is /workspace in this image.
# /workspace must ship empty: a desk's work volume is seeded from it and `git clone` refuses a
# non-empty target (qits-3767). So npm gets a throwaway HOME for this RUN only.
RUN export HOME=/tmp/qits-npm-selftest \
    && mkdir -p "$HOME" \
    && chmod 0755 /usr/local/bin/npm \
    && ln -s npm /usr/local/bin/npx \
    && bash -n /usr/local/bin/npm \
    # QITS_TOKEN is the only credential the shim carries: assert the commissioned pair's HTTP-Basic
    # `_auth` has not come back into it (qits-876 retired the pair).
    && { ! grep -q -e QITS_COMMISSIONED_CLIENT -e ':_auth=' /usr/local/bin/npm \
         || { echo "npm shim: the commissioned-pair _auth is back" >&2; exit 1; }; } \
    # A host-level _authToken alone loses to a path-level key in a lower layer (qits-1918): assert
    # the shim still carries both registries' path-level keys alongside the host-level ones.
    && { grep -qF '/artifacts/npm/npm/:_authToken=' /usr/local/bin/npm \
         && grep -qF '/artifacts/npm/npmjs/:_authToken=' /usr/local/bin/npm \
         || { echo "npm shim: the path-level _authToken keys are gone (qits-1918)" >&2; exit 1; }; } \
    # The shim must sit AHEAD of the real npm, not behind it: if PATH ever puts /usr/bin first this
    # silently stops applying, and a workspace goes back to resolving @qits from the public
    # registry. Assert the resolution at build time rather than discovering it in a build log.
    && [ "$(command -v npm)" = /usr/local/bin/npm ] \
    && [ -x /usr/bin/npm ] \
    # npx gets the same treatment as npm, by the same symlink: assert it resolves ahead of the real
    # npx and that the real binary is still there underneath for the shim to exec (qits-2254).
    && [ "$(command -v npx)" = /usr/local/bin/npx ] && [ "$(readlink /usr/local/bin/npx)" = npm ] && [ -x /usr/bin/npx ] \
    # And assert the shim itself still routes an npx invocation to the real npx rather than falling
    # through to npm's own default — the one line that makes the symlink above actually do its job.
    && { grep -qF 'npx) qits_real=/usr/bin/npx' /usr/local/bin/npm \
         || { echo "npm shim: npx is no longer routed to the real npx (qits-2254)" >&2; exit 1; }; } \
    # qits-3004: a node-routed lease's /run/qits-node/artifacts.env overrides either registry —
    # run the real `npm config get`, so what is asserted is what npm itself resolves, not a string
    # in the shim. Absent or empty must change nothing; a key set empty or a junk line is ignored;
    # a key that is there wins, and only the registry it names.
    && rm -f /run/qits-node/artifacts.env \
    && { [ "$(QITS_DOMAIN=t.example QITS_TOKEN=t npm config get registry)" = "https://registry.qits.t.example/artifacts/npm/npmjs/" ] \
         && [ "$(QITS_DOMAIN=t.example QITS_TOKEN=t npm config get @qits:registry)" = "https://registry.qits.t.example/artifacts/npm/npm/" ] \
         && [ "$(QITS_DOMAIN=t.example QITS_TOKEN=t npm config get replace-registry-host)" = npmjs ] \
         || { echo "npm shim: no artifacts.env changed the derived registries" >&2; exit 1; }; } \
    && mkdir -p /run/qits-node && : > /run/qits-node/artifacts.env \
    && { [ "$(QITS_DOMAIN=t.example QITS_TOKEN=t npm config get registry)" = "https://registry.qits.t.example/artifacts/npm/npmjs/" ] \
         && [ "$(QITS_DOMAIN=t.example QITS_TOKEN=t npm config get @qits:registry)" = "https://registry.qits.t.example/artifacts/npm/npm/" ] \
         || { echo "npm shim: an empty artifacts.env changed the derived registries" >&2; exit 1; }; } \
    && printf 'JUNK LINE WITH NO EQUALS\n# a comment\nQITS_NODE_NPM_PROXY_URL=http://10.0.0.5:47380/artifacts/registry/artifacts/npm/npmjs/\nQITS_NODE_NPM_REGISTRY_URL=\n' \
         > /run/qits-node/artifacts.env \
    && { [ "$(QITS_DOMAIN=t.example QITS_TOKEN=t npm config get registry)" = "http://10.0.0.5:47380/artifacts/registry/artifacts/npm/npmjs/" ] \
         && [ "$(QITS_DOMAIN=t.example QITS_TOKEN=t npm config get @qits:registry)" = "https://registry.qits.t.example/artifacts/npm/npm/" ] \
         || { echo "npm shim: artifacts.env did not override only the proxy registry" >&2; exit 1; }; } \
    && printf 'QITS_NODE_NPM_PROXY_URL=http://10.0.0.5:47380/artifacts/registry/artifacts/npm/npmjs/\nQITS_NODE_NPM_REGISTRY_URL=http://10.0.0.5:47380/artifacts/registry/artifacts/npm/npm/\n' \
         > /run/qits-node/artifacts.env \
    && { [ "$(QITS_DOMAIN=t.example QITS_TOKEN=t npm config get registry)" = "http://10.0.0.5:47380/artifacts/registry/artifacts/npm/npmjs/" ] \
         && [ "$(QITS_DOMAIN=t.example QITS_TOKEN=t npm config get @qits:registry)" = "http://10.0.0.5:47380/artifacts/registry/artifacts/npm/npm/" ] \
         || { echo "npm shim: artifacts.env did not override both registries" >&2; exit 1; }; } \
    # qits-3294: a routed default registry swaps every lockfile tarball host onto it, so `npm ci`
    # reads through the node mirror; only the proxy URL being routed turns it on.
    && { [ "$(QITS_DOMAIN=t.example QITS_TOKEN=t npm config get replace-registry-host)" = always ] \
         || { echo "npm shim: a routed lease did not set replace-registry-host=always (qits-3294)" >&2; exit 1; }; } \
    && printf 'QITS_NODE_NPM_REGISTRY_URL=http://10.0.0.5:47380/artifacts/registry/artifacts/npm/npm/\n' \
         > /run/qits-node/artifacts.env \
    && { [ "$(QITS_DOMAIN=t.example QITS_TOKEN=t npm config get replace-registry-host)" = npmjs ] \
         || { echo "npm shim: replace-registry-host changed without a routed proxy registry (qits-3294)" >&2; exit 1; }; } \
    && printf 'QITS_NODE_NPM_PROXY_URL=http://10.0.0.5:47380/artifacts/registry/artifacts/npm/npmjs/\nQITS_NODE_NPM_REGISTRY_URL=http://10.0.0.5:47380/artifacts/registry/artifacts/npm/npm/\n' \
         > /run/qits-node/artifacts.env \
    # npm matches noproxy by host, never by CIDR, so the routed shim must name the gateway itself
    # or npm sends the node mirror through the egress proxy (qits-3004 verification).
    && { NO_PROXY=localhost,192.168.0.0/16 QITS_DOMAIN=t.example QITS_TOKEN=t npm config get noproxy | grep -qx 'localhost,192.168.0.0/16,10.0.0.5,10.0.0.5' \
         || { echo "npm shim: a routed lease did not add the node mirror to npm's noproxy ($(NO_PROXY=localhost,192.168.0.0/16 npm config get noproxy))" >&2; exit 1; }; } \
    # The _authToken keys stay keyed to the platform hostnames even while routed — npm only ever
    # sends a host's key to that host, so the node gateway in the two checks above got none and
    # needed none; nothing in the registered keys should ever name it.
    && { ! npm config list 2>/dev/null | grep -q '10\.0\.0\.5.*_authToken' \
         || { echo "npm shim: an _authToken key was added for the node mirror gateway" >&2; exit 1; }; } \
    && rm -rf /run/qits-node \
    && rm -rf /tmp/qits-npm-selftest

# ---- the qits CLI, on PATH in every agent container ------------------------------------------
# `qits` is the platform's own command line, and it is the thing an agent should reach for before
# either of the two shell helpers above: projects and repositories, tickets, epics, release requests,
# CI runs and their logs, domain events, live telemetry, and `qits artifacts publish` for a CI step.
# It needs no login here — inside a container it signs ITSELF in from the $QITS_TOKEN that
# qits-workspaces injects, so there is nothing for a session to hand it. Every agent container —
# workspace, editor, project-agent — is built FROM this image, which is the whole reason the binary
# belongs in the base rather than in three consuming Dockerfiles that would each pin it separately.
#
# THE BUILD FETCHES THE BINARY ITSELF, THROUGH THE NODE MIRROR, WITH NO CREDENTIAL (qits-3748). It
# used to arrive with the build context: a CI step holding the run's own QITS_TOKEN curled it into
# the context and passed the version as a build arg, and this file only COPYed it. qits-release
# (the release flow since the qits-3381 cutover, 2026-12-11) has no such step to give it. An image
# there is built by a platform-owned IMAGE_BUILD lease of qits-system: the context is the checked-out
# worktree as it is, the build args are the platform's, and no step of the repository's ever holds a
# token (qits-release-service docs/release-dsl.md, "Image builds"). The first post-cutover release
# failed at `COPY qits` with `"/qits": not found`.
#
# What that lease DOES pass is the node mirror's address, as the build arg QITS_MAVEN_REPOSITORY_URL
# (`http://<gateway>:47380/artifacts/registry/artifacts/maven/maven`, qits-system-runner's
# SlotPolicy.imageBuildWrapper; the Go services' Dockerfiles read GOPROXY the same way). The node
# mirror forwards everything under /artifacts/registry/ to qits-artifacts with its OWN bearer, so the
# daemons store answers this RUN without the build holding any credential at all. That is the
# opposite trade from the one this block used to defend — a hermetic build fed by a step with a
# token — and the platform made it: a step with a token no longer exists to feed it.
#
# THE VERSION IS READ OUT OF pom.xml, HERE, AND NOWHERE ELSE. It is a maven property pin —
# `qits.platform-access-cli-binary.version`, on a dependency of
# `eu.wohlben.qits:qits-platform-access-cli-binary` — and the pom is bind-mounted into the RUN rather
# than COPYed, so it adds no layer and still keys the cache: the RUN reruns exactly when the pom
# changes. There is no `ARG QITS_CLI_VERSION` any more: IMAGE_BUILD passes no build arg of the
# repository's, and a second channel for one string is the drift this file was rewritten to end.
#
# WHY IT IS A POM PIN AND NOT AN ARG DEFAULT, since the `ARG` was the more obvious home and held it
# for months. Nothing bumped it and nothing kept it alive. qits-platform-maintenance DOES read this
# Dockerfile — its DockerParser walks ARG lines — but the ARG arm only records a value shaped like an
# image reference, and a bare version has no slash in it; DockerParserTest says it outright, "a plain
# version names no image". Meanwhile the daemons store collects at `window=P0D` behind
# RELEASES_KEPT=2 and files pins for maven, npm and docker only, so nothing held the pinned version
# back either: the second qits-platform-access-cli release after a pin evicted it, twice in three days
# (10599c6, 2d2ddd6). A maven property pin is both halves at once: PomParser records it, the bump
# step's maven arm edits it on a maintenance/* branch, this repository's release request gates the
# move, and the GC keeps the binary because a released maven pin names it. pom.xml carries the
# argument in full. Ticket d0b1965f.
#
# PINNED INTO THE IMAGE, NOT DOWNLOADED AT CONTAINER START — the decision, and it matches ticket
# ead74408's direction for CI: a container runs the version its image was built with, and it starts
# with no download, no store to be reachable and no latest-version lookup to answer differently on
# two consecutive container creations.
#
# IT SITS AT THE FOOT OF THE FILE, AND THAT IS DELIBERATE. A layer is cache-keyed on its inputs, so
# every layer BELOW this one rebuilds when the pin moves. Higher up it would sit above the JDK, node,
# the docker client, the Playwright Chromium, Claude Code, Kimi and jdtls — so bumping the CLI would
# re-assemble ~3.4 GB of toolchain from the network. Here, a bump costs one layer.
#
# A HAND-RUN `docker build` has no node mirror: it passes a bearer as the secret `qits_token`, and
# the RUN sends it to the public store (README.md, "Building by hand"). The secret is optional and the
# release flow passes none; the bearer goes to curl on stdin, so it is on no command line and in no
# layer.
ARG QITS_DOMAIN
ARG QITS_MAVEN_REPOSITORY_URL
RUN --mount=type=bind,source=pom.xml,target=/tmp/qits-cli-pin/pom.xml \
    --mount=type=secret,id=qits_token \
    set -eu; \
    # One property element, whole, on one line — the shape qits-platform-maintenance's bump step
    # insists on when it edits this same line, so a pom this expression cannot read is a pom the
    # bump cannot write either.
    version=$(sed -nE 's#^[[:space:]]*<qits\.platform-access-cli-binary\.version>(.+)</qits\.platform-access-cli-binary\.version>[[:space:]]*$#\1#p' /tmp/qits-cli-pin/pom.xml); \
    case "$version" in \
      '') echo "pom.xml declares no <qits.platform-access-cli-binary.version>; the image pins no qits CLI" >&2; exit 1 ;; \
      *[!A-Za-z0-9._+-]*) echo "pom.xml's qits CLI pin '$version' is not a version" >&2; exit 1 ;; \
    esac; \
    registry=${QITS_MAVEN_REPOSITORY_URL:-https://registry.qits.${QITS_DOMAIN:?no QITS_DOMAIN}/artifacts/maven/maven}; \
    case "$registry" in \
      */artifacts/maven/maven) ;; \
      *) echo "QITS_MAVEN_REPOSITORY_URL ($registry) does not end in /artifacts/maven/maven; the daemons store cannot be derived from it" >&2; exit 1 ;; \
    esac; \
    # THE FILE IS CALLED `qits` BECAUSE THAT IS WHAT THE IMAGE PUTS ON $PATH. The ARTIFACT it comes
    # from is `qits-platform-access-cli`; the two names differ on purpose.
    url="${registry%/artifacts/maven/maven}/artifacts/daemons/qits-platform-access-cli/$version"; \
    echo "fetching the qits CLI $version from $url" >&2; \
    if [ -s /run/secrets/qits_token ]; then \
      printf 'Authorization: Bearer %s\n' "$(cat /run/secrets/qits_token)" \
        | curl -fsSL --retry 3 --retry-delay 3 -H @- -o /usr/local/bin/qits "$url"; \
    else \
      curl -fsSL --retry 3 --retry-delay 3 -o /usr/local/bin/qits "$url"; \
    fi \
      || { echo "could not fetch eu.wohlben.qits:qits-platform-access-cli $version from the daemons store: a 404 is a pin the store no longer holds, a 401 a build with neither the node mirror nor a qits_token secret" >&2; exit 1; }; \
    chmod 0755 /usr/local/bin/qits; \
    # A download is the step that goes wrong QUIETLY: a truncated body, an error page answered 200, a
    # binary built for the other architecture. Run it once, here, so a bad fetch breaks THIS BUILD
    # rather than every agent container that ever starts from the image — `--help` is the cheapest
    # invocation that still has to load and start the whole picocli command surface.
    #
    # The version is NOT asserted out of the binary: the CLI takes picocli's
    # `mixinStandardHelpOptions` with no `versionProvider`, so `qits --version` prints NOTHING and
    # exits 0 (measured 2026-09-14). The pom's pin is therefore the only statement of which version
    # this image ships, and recording it in a file is what makes it answerable from INSIDE a
    # container, as /etc/qits-renderer-provenance does for the renderer.
    # From qits-4482 on the CLI unpacks a 46 MB part of itself on first use, below $TMPDIR or the
    # home. Both are a throwaway folder here, so that nothing of it stays in the image.
    scratch=$(mktemp -d); \
    HOME="$scratch" TMPDIR="$scratch" /usr/local/bin/qits --help >/dev/null; \
    rm -rf "$scratch"; \
    echo "qits=$version" > /etc/qits-cli-version

# PLATFORM TRUST ANCHORS (epic qits-2524). node-browser-base ships qits-trust-layout and
# qits-trust-init and has already pointed the system bundle at /etc/ssl/qits/ca-bundle.pem; it had no
# JDK, so the Temurin `cacerts` above is still the JDK's own. Running the layout again, after every
# apt and JDK layer, links $JAVA_HOME/lib/security/cacerts to /etc/ssl/qits/java-cacerts (and
# re-links the system bundle if an apt layer rewrote it). JDK 21 (/opt/jdk-21, Gradle's) is laid
# out FIRST and JDK 25 second, whose run re-seeds public-cacerts and java-cacerts from its own store,
# so both cacerts resolve to the one java-cacerts that qits-trust-init rewrites (as in ci-slot). The images built on this one start through
# qits-trust-init, which fills both from QITS_TRUST_ANCHORS. The check fails the build when the base
# predates the hook or the JDK store did not get linked.
RUN test -x /usr/local/bin/qits-trust-layout \
        || { echo "the base image has no qits-trust-layout: BROWSER_BASE predates qits-2524" >&2; exit 1; } \
    && JAVA_HOME=/opt/jdk-21 /usr/local/bin/qits-trust-layout \
    && /usr/local/bin/qits-trust-layout \
    && test "$(readlink -f /opt/jdk-21/lib/security/cacerts)" = /etc/ssl/qits/java-cacerts \
    && test "$(readlink /etc/ssl/certs/ca-certificates.crt)" = /etc/ssl/qits/ca-bundle.pem \
    && test "$(readlink -f "$JAVA_HOME/lib/security/cacerts")" = /etc/ssl/qits/java-cacerts \
    && keytool -list -cacerts -storepass changeit >/dev/null

# THE EGRESS INIT HOOK (epic qits-2525, qits-2657). qits-trust-init, the ENTRYPOINT of every image
# built on this one (workspace, agents and projects daemons), sources /etc/qits/init.d/*.sh just
# before it execs the daemon (qits-build-images-oci, qits-2656) — after it has already rewritten
# /etc/ssl/qits/anchors.pem from QITS_TRUST_ANCHORS (the trust block above). This hook starts
# `qits egress forward --listen 127.0.0.1:3128` and points HTTPS_PROXY/HTTP_PROXY, NO_PROXY (which
# names the apex qits.<domain> beside .qits.<domain>, qits-2943), NODE_USE_ENV_PROXY and the JVM's
# proxy properties at it — but only when the platform trust anchor is actually in anchors.pem, the
# CLI really has the command, and the listener accepts, since a proxy variable naming a dead
# listener cuts a container off from everything outside, and the proxy still pointed somewhere live
# but with no platform CA to trust failed TLS to the hosts qits-egress fronts with a platform-CA
# leaf (the live outage qits-2525 fixes). QITS_EGRESS=off is the creator's kill switch. qits-egress-hook.sh carries the reasoning; test-egress-hook.sh, run by the `check` target
# below, proves it.
#
# THE LABEL IS A PROMISE: qits-system-runner hands the Claude login over to qits-egress only when every
# container mounting the credential volume runs an image carrying it, because a container without the
# hook would still talk to Anthropic directly with a credential that is about to become a placeholder.
# That is why the `check` target also fails when the base's qits-trust-init sources no hooks or the
# pinned CLI has no `egress forward`: the label must never ship on an image where the hook cannot work.
COPY qits-egress-hook.sh /etc/qits/init.d/50-egress.sh
RUN chmod 0644 /etc/qits/init.d/50-egress.sh && sh -n /etc/qits/init.d/50-egress.sh
LABEL eu.wohlben.qits.egress-hook="1"

# Guard of last resort, run last so it sees every layer above: fail the build if anything on the
# image landed owned by a uid or gid above 65535 — the jdtls extraction above is fixed with
# `--no-same-owner`, but a future upstream tarball (or anything added later in this file) could
# reintroduce the same shape. A CI runner whose docker lives in a user namespace cannot map such an
# id and fails to even mount the image (qits-556); catching it here fails THIS build's own gate
# instead of every consumer's, on whatever runner happens to build them. `-xdev` stays within this
# image's one filesystem (no bind mounts are active at build time, so there is nothing else to
# cross into) and so never descends into /proc or /sys, which are not part of the image anyway.
RUN bad="$(find / -xdev \( -uid +65535 -o -gid +65535 \) -print 2>/dev/null | head -20)"; \
    if [ -n "$bad" ]; then \
        echo "Files owned by an id above 65535 (a CI runner in a user namespace cannot map them - qits-556):" >&2; \
        echo "$bad" >&2; \
        exit 1; \
    fi

# Guard of last resort, like the one above: /workspace must ship empty and world-writable. The
# runner mounts a desk's work volume there without nocopy, so Docker seeds a fresh volume from the
# image's /workspace, and the projects daemon's `git clone <url> /workspace` refuses a non-empty
# target (qits-3767: npm self-tests under HOME=/workspace left a root-owned .npm).
RUN if [ -n "$(ls -A /workspace)" ]; then \
        echo "/workspace must ship empty: a desk's work volume is seeded from it and git clone refuses a non-empty target (qits-3767):" >&2; \
        ls -la /workspace >&2; \
        exit 1; \
    fi \
    && [ "$(stat -c %a /workspace)" = 777 ] \
    || { echo "/workspace must stay mode 0777 (qits-3767), is $(stat -c %a /workspace)" >&2; exit 1; }

# THE CHECK TARGET (qits-2657), exported nowhere and built by every build of the image (below):
# test-egress-hook.sh --installed runs the real qits-trust-init and /etc/qits/init.d with a
# stub `qits` first on PATH, as `nobody` because a container's daemon need not be root. It also fails
# when the base predates hook sourcing or the pinned CLI lacks `egress forward` (see the label above).
#
# test-go-profile.sh (qits-3356) runs first, as root, because it writes /run/qits-node/artifacts.env,
# the path the profile reads.
FROM workspace-base AS check
COPY test-go-profile.sh /tmp/test-go-profile.sh
RUN sh /tmp/test-go-profile.sh
# test-android-toolchain.sh (epic qits-2397) runs as `nobody`, like the hook check: the toolchain
# must work for an arbitrary uid, which is why it never calls `sdkmanager --list_installed`.
COPY test-android-toolchain.sh /tmp/test-android-toolchain.sh
COPY test-egress-hook.sh /tmp/test-egress-hook.sh
USER nobody
RUN sh /tmp/test-android-toolchain.sh
RUN sh /tmp/test-egress-hook.sh --installed && : > /tmp/qits-checked

# THE IMAGE IS THE LAST STAGE: a build that names no target gets workspace-base itself. It used to
# leave `check` unbuilt, and the release recipes built `--opt target=check` first. qits-release's
# IMAGE_BUILD lease builds one target, the default, so the image now depends on `check` itself
# (qits-3748): the bind mount below makes BuildKit build that stage, and fail this build when it
# fails, while the RUN writes nothing, so the image is workspace-base unchanged.
FROM workspace-base
RUN --mount=type=bind,from=check,source=/tmp/qits-checked,target=/tmp/qits-checked true
