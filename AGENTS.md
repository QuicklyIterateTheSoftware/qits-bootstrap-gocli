# AGENTS.md — qits-bootstrap-gocli

## What this repository is

The qits platform's bootstrap, as a Go CLI (`cmd/qits-bootstrap`, module
`qits.wohlben.eu/qits-bootstrap-gocli`). It is the Go port of qits-bootstrap-cli (qits-4295): the
same phases, in the same order, with the same texts, argv and file formats. It runs as a container on
`qits-net` and `qits-private` (qits-2811) with the host's docker socket mounted, shells docker and git, calls the platform's HTTP
APIs, and shows a live two-region terminal display of what it is doing. Started on the host it puts
itself in that container: same program, image built from this checkout, exit code relayed. **Every
docker call goes through qits-integrations-golib's `docker` package** (qits-2212; the Go twin of
qits-containers-driver): the argv comes from its builders (`docker.Argv` for docker, swarm and
compose, `docker.HostRunBuilder` over a `docker.HostRunSpec` for a run) and every process, git
included, runs through its `docker.Stream` — the same library the platform's own Go docker callers
use, so a docker behaviour fix lands once.

## The only implementation, and not yet run for real

**The Java CLI is retired.** qits-bootstrap-cli is archived, and so are the two Java libraries
only it linked, qits-bootstrap-javalib and qits-containers-javalib. This repository is the
bootstrap: a bootstrap change is made here and nowhere else. The bootstrap skips all three
repositories whether a wrapper still declares them or not (`model.RetiredRepos`), and reads this
one only for its pacts, as it read the Java CLI (`model.ReadOnlyRepos`).

**No real bootstrap has run with this CLI.** It replaced the Java one without a trial: the owner
ruled on 2026-12-24 (qits-5099) that there is no trial server, and that tests and reading must do.
So the first real run is expected to stop somewhere. When it does, fix it here, add a test for it,
and take its entry out of [KNOWN-GAPS.md](KNOWN-GAPS.md), which lists what the reviews and the
phase-by-phase walk-through of qits-4295 found and left open.

## What the Go port changed

Only the language changed. What replaced each Java-only part:

- **Quarkus command mode and picocli** → `cmd/qits-bootstrap` (`main.go`, `commands.go`): the
  standard library's `flag`, one `command` per mode (`bootstrap`, `unwrap`, `order`, `login`, the
  helper subcommands), the same option names and the same `Missing required option` texts.
- **Quarkus `@ConfigMapping` over `.env`** → `internal/config` (`config.Load`, `config.BootstrapConfig`):
  the same `QITS_*` names, read from the same `.env`.
- **JLine's `Display` and its `exec` terminal provider** → `internal/ui/tui.go` (`ui.TuiUi`) on
  `golang.org/x/term` (`ui/factory.go` asks `term.GetSize`/`term.IsTerminal`). No provider to pin.
- **Quarkus HTTP / Vert.x for the browser view** → `net/http` in `internal/web` (`web.Listen`,
  `web.Handler`), bound by `ui.Create` before the boot starts.
- **`java.net.http`** → `net/http` in `internal/api/http.go` (`api.HTTP`, `api.Requester`).
- **JDBC** → `github.com/jackc/pgx/v5`, plain and unpooled (`internal/platform/pgadmin.go`).
- **The native image and the JVM fast-jar** → one static binary (`CGO_ENABLED=0`), the same file on
  the host and in the payload image (`docker/Dockerfile.bootstrap`'s `launcher` and `payload` stages).
  The private-host probe helper runs that binary as `qits-bootstrap http-probe` instead of
  `java -cp … HttpProbe`.
- **Maven (the pom, `mvnw`, `.sdkmanrc`, the native profile)** → Go modules (`go.mod`, `go.sum`).
  `docker/cold-build.sh` builds without the platform's registry by cloning qits-integrations-golib
  at the tag go.mod pins.
- **qits-bootstrap-javalib (`qits-bootstrap-graph`)** → `internal/graph`, ported into this module.
- **`eu.wohlben.qits.id.Ids.newId()`** → `ids.New()` of `qits.wohlben.eu/qits-integrations-golib/ids`.
- **JUnit, `@QuarkusTest` and the contract tests** → Go tests beside the code; the consumer pacts in
  `internal/contracts` on pact-go v2 (cgo and libpact_ffi), published under the consumer
  `qits-bootstrap-gocli`, the repository's name, because the platform ties a consumer to its
  repository.

The sections that only explained a Java workaround are gone: the packaging switches in the pom
(`quarkus.package.jar.enabled`, `quarkus.build.skip`, `default-jar`), sdkman and the GraalVM pin,
`-Dnative.extra-build-args`, Quarkus' logging setting, the JLine provider pin, the page constant
that had to be in the native image, and the Vert.x event loop. Where a reason behind one of them
still constrains the Go code, it is kept below.

## What a bootstrap build may fetch

A bootstrap first builds everything locally, so that the first services can start. Then it
hands every repository to the platform's own CI/CD, which builds and deploys all of it again.
That second build proves the bootstrap.

The local build fetches external dependencies from the internet: base images from Docker Hub,
quay.io and registry.access.redhat.com, jars from Maven Central, npm packages from
registry.npmjs.org and Go modules from proxy.golang.org. It does not have to work offline.

What a seed build may not use is the platform's own servers: qits-artifacts, qits-mirror and the
git host. They do not exist yet. So the platform's own artifacts (jars, `@qits` npm packages, Go
modules, golden masters, pacts, platform-built base images) come from the `qits-maven-seed`,
`qits-npm-seed` and `qits-oci-seed` volumes, built from the checkouts' release tags. Where this
repository says a seed build dials "no server", it means no server of the platform's.

After the bootstrap, every build runs in the platform's CI/CD and fetches external dependencies
through the platform's mirror.

## Read this first

**This CLI is the bootstrap. There is no second implementation to fall back to.** The Java CLI it
was ported from bootstrapped the real platform, from nothing and over a running one; this one has
not run for real yet (see above). `bootstrap.sh` is the way in on a machine that has only Docker
and git. The 1298-line shell port it replaced is in
the wrapper repository's (qits-qits) git history (`git log -- qits-local-up.sh`).

That changes what care means here:

- **The operational knowledge is in these comments and nowhere else** — ordering constraints, the
  409/PATCH reconcile, the release each deployable is restored to, the wire aliases the seed
  services are named after, the mirror-prefix rewrite, the release requests, the lost-event
  self-heal, the machine-token minting. They were ported from the script on purpose, and the script
  is no longer there to check them against; they were ported from the Java CLI to Go comments on
  purpose too. Do not thin them out.
- **A behaviour change is a change to the only bring-up path there is.** Prove it with a real
  bootstrap, not with reasoning about what the script used to do.

The README's "How it differs from the shell port" lists the deviations that running on the host
forced. Add to that list rather than deviating quietly.

## Layout

    cmd/qits-bootstrap/    the binary: the modes and their options (commands.go), the payload's
                           bootstrap and unwrap runs, login
    internal/engine/       the phase state machine: Phase, PhaseEngine, PhaseContext, Await/AwaitWith
                           (waiter.go), and the Ui interface the engine feeds
    internal/proc/         ProcessRunner and friends: Cmd, streaming, bounded tails (TailBuffer),
                           ANSI cleaning (Clean), the full log (RunLog)
    internal/ui/           the live TuiUi, the PlainUi fallback, the StateUi that keeps the run's
                           state for the browser (Java WebUi), the JournalUi that writes it, the
                           CompositeUi that feeds them all, Create (Java UiFactory), and the
                           EventFeed that follows the platform's own events beside the boot's output
    internal/web/          the browser view's three routes and the one page they serve
    internal/config/       BootstrapConfig (read from .env by Load) and its command-line overrides
    internal/model/        which repositories the platform is made of and what each one is
                           (Java PlatformModel and GoSeed): Core, SeedDeployed, ReadOnlyRepos,
                           RetiredRepos, DeferredToPhase4, NotBuilt, Repo, Application, WireAlias
    internal/platform/     the generated stack file, the deployer settings, the seed-Dockerfile
                           rewrite, the recorded state, the npm and Go seeds, thin Docker and Git facades
    internal/estate/       the estate derived from the wrapper's declarations: Estate, BootOrder,
                           the cutover Rules, GitModules, the `order` command
    internal/graph/        the Go port of qits-bootstrap-javalib (qits-bootstrap-graph): what a
                           repository declares, and the project graph over it
    internal/api/          the platform's HTTP, with net/http, at the platform's own wire aliases
    internal/phases/       the phases themselves (seed_*.go, pipeline_*.go, unwrap_phases.go), the
                           run context Boot, and the plan that orders them (BootstrapPlan)
    internal/ingress/      the disposable bootstrap ingress: the progress page on 80/443
    internal/host/         the half that runs OUTSIDE the container: the payload image's content tag
                           (payload.go), the docker run it composes (containerrun.go), and the
                           Launcher that preflights, builds and relays (launcher.go)
    internal/workstation/  what `qits-bootstrap login` and the git credential helper need
    internal/contracts/    the consumer pacts and the call guard (all in tests)

`internal/phases` holds the Java `SeedPhases`, `PipelinePhases` and `UnwrapPhases` as the types
`seedPhases` (`seed_source_names.go`), `pipelinePhases` (`pipeline_phases.go`) and the unwrap
phases, one file per phase or group. A Java `SeedPhases.x` is `(*seedPhases).x` or a function
`seedX` in a `seed_*.go` file; a Java `PipelinePhases.x` is `(*pipelinePhases).x` or `pipelineX` in a
`pipeline_*.go` file. The Go doc comments say `Java: <Class>.<member>` where they port one; grep for
it.

## Conventions

- **Bootstrap progress is a public, narrow status surface.** The payload publishes `0.0.0.0:8480`
  by default and only `GET /`, `GET /state.json`, and `GET /events` may answer without credentials.
  Keep its state/event text redacted. Do not turn it into a loopback-only default or a general
  proxy. The bootstrap ingress serves those three routes and nothing else: it holds no credential,
  no build resolves through it and no phase pushes through it.

- **Plain Language everywhere** — code comments, commit messages, documentation, and every string
  the display prints. Say only what the reader needs, in as few words as possible.
- **A comment says why, not what.** The ported ones say why an order is what it is; keep that.
- **Every phase is visible and every wait is observable.** A phase that polls something remote must
  go through `engine.Await` (`internal/engine/waiter.go`), which prints what is being polled, what
  was last seen, the elapsed time and the deadline. A silent wait is a bug in this repository,
  whatever it is waiting for.
  A wait on a release request prints the request's state and queue reason on each poll.
  The deploy half of the same wait talks too: `deployLogStream` (`internal/phases/deploy_log_stream.go`)
  relays the deployer's log lines
  about the application being waited for under a `  pd| ` prefix, read from `docker logs
  --timestamps` because what it wants is the deployer's own account of one application — a log line,
  not an event — while the docker socket is always there. Same courtesy rule: a read that fails
  relays nothing and fails nothing.
- **The train releases through qits-release and nothing else** (qits-4061, owner decision
  2026-12-17). Per repository, in `estate.BootOrder`'s order: push main, push `bootstrap/<main sha>` (one
  commit on main adding `BOOTSTRAP.md`, made by `(*platform.Git).CommitAddingFile` with main's date so a rerun
  makes the same commit), wait for qits-maintenance to list what the producers released earlier in
  the train (a consumer only), open the request and wait for `FINALIZED`. A request that needs a
  person stops the boot with its own words (`pipelineRequestVerdict`, `internal/phases/pipeline_train.go`)
  and with commands that work on that server (`(*pipelinePhases).requestHelp`); never work around
  one. The one exception is a failure an EARLIER run left (qits-4849): `(*pipelinePhases).rerunFailed`
  reruns it once, never in a loop, and never one that happened in the same run.
  A rerun's FINALIZED request skips a deployable only while docker shows it serving that release
  or a newer one; otherwise the release goes to the deployer's manual door again (qits-5129).
  That door answers 202 before the deployer has read the release. A version it then refuses gets a
  deployment request with the reason and no deployment row, so every wait reads both
  (`(*pipelinePhases).handOver` and `refusal`, qits-5531).
  The consumer's owed pin bump is qits-maintenance's to join to the open request (qits-4064), not
  this program's. Older pinned versions are not rebuilt.
- **After `edge-ready`, the bearer-only APIs go through the edge, latched** (qits-1430, epic
  qits-428). `api.EdgeAddresses` (`internal/api/edge.go`, the `Boot.Addresses` field) is the one
  resolver: qits-release, qits-projects, the idp
  and qits-artifacts are dialled at their aliases during the bootstrap and at
  `https://<label>.qits.<domain>` once `edge-ready` has proved that name, never back — but only a
  label whose application is PUBLIC moves (`model.PublicLabel`, qits-2811): today all four
  are `exposure: private`, so they stay on their aliases over `qits-private` for the whole run, and
  `(*api.EdgeAddresses).Proven` is what still gates the registry pushes. qits-deployments
  stays on its alias (its name is projected only after its own self-update), and so do qits-system's
  forwarded-identity doors and git pushes. A new routed client is built with `b.Addresses.Route(...)`
  (`newBootWith`, `internal/phases/boot.go`);
  no phase picks an address for itself. The seed pullers' `config.json` names
  `registry.qits.<domain>` and `mirror.qits.<domain>`. The bullet below describes the half
  before `edge-ready`.
- **Every address this CLI dials is a wire alias, and there is no second set.** The run joins
  `qits-net` and `qits-private` in its second phase (the `network` phase ensures `qits-private`
  with the deployer's own argv; every seed twin of a private application is on both networks, so
  twins and the deployer's qits-private-only successors reach each other, qits-2811) and reaches
  the platform the way every other member does:
  `<env>-qits-artifacts:8080`, `<env>-qits-platform-mirror:8080`, `<env>-qits-githost:8080`, the
  postgres alias on 5432, `<env>-qits-platform-idp:8080`, and ci and
  the deployer through `<env>-qits-platform-edge:8080` — the edge rather than the service, so the run
  keeps exercising the gateway's route table. Do NOT add a host-addressed mode beside it: one set of
  addresses is what keeps the branching out of the code. The host's own addresses are still
  configured, and they are now TWO ports and three NAMES: `QITS_PORT` is the edge, which every
  browser and every host-side client arrives at, and the byte plane is reached through it at
  `registry.<env>.localhost`, `mirror.<env>.localhost` and `githost.<env>.localhost` — **every
  method on all three behind a credential since 2026-08-14, reads included.** docker does the
  Distribution spec's Bearer dance (a 401 naming a realm, HTTP Basic to it, Bearer back); maven,
  npm and git send Basic and nothing else, and the edge validates it against the same issuer. What
  a machine presents is its own service client; what a PERSON presents is COMMISSIONED from the
  idp per workstation, and the closing report prints the one-liner that asks for one. Neither the
  seed nor a deployed service of the byte plane publishes a port, so there is no registry or mirror
  port knob: a seed build reaches nothing of the platform over the network at all.
  The container orchestrator (qits-containers-service) was the one service dialled at its own
  alias, off the gateway's route table; it is retired (epic qits-3745) and this CLI neither seeds,
  probes nor deploys it (qits-4264).
- **Every network this program creates is an ATTACHABLE OVERLAY, and preflight makes the daemon a
  swarm manager.** A swarm service cannot attach a local bridge — measured — and an attachable
  overlay carries plain `docker run` containers just as well: the ci steps, the workspace and agent
  containers, and this run itself, with DNS answering both ways. So preflight initialises an
  INACTIVE daemon with `docker swarm init --task-history-limit 2` and stops on every other state with
  the state named (`pending`, `locked`, a WORKER), because initialising over somebody else's swarm
  tears a machine out of a cluster. The limit keeps one stopped task per replica: with Docker's 5 the
  images of old versions stay in use and the image GC cannot remove them (qits-5382). An existing BRIDGE called `qits-net` stops the run too: it cannot be converted
  in place, and the platform is re-bootstrapped rather than migrated — `unwrap` removes it.
- **The edge publishes in swarm INGRESS mode, and that is what lets it redeploy itself.** Under
  `mode: host` a cutover is stop-first — the old task gives the port up before the new one takes it
  — and the successor's image is now pulled THROUGH the edge, so it would have to be down to come
  up. Ingress puts the port on the swarm rather than the task, so the predecessor keeps answering
  while its successor pulls, starts and passes health. Two host settings follow from it and neither
  comes from a run's own configuration: the daemon needs the two registry names in
  `insecure-registries` (preflight asks the daemon and WARNS), and the host needs
  `ip6tables … --dport <edge port> -j REJECT --reject-with tcp-reset` on `lo`, because a
  `*.localhost` name resolves to `::1` first and the ingress mesh is IPv4-only — the listener
  accepts and never answers, so clients hang instead of failing over. **The bootstrap installs the
  second one itself**, in the `ipv6-loopback` phase (`(*seedPhases).ipv6Loopback` in
  `internal/phases/seed_host.go`), through the privileged helper: it checks for the rule, writes it
  when it is missing, and a helper that cannot run stops the boot. On EVERY run, because the rule
  does not survive a reboot and a past run's is no evidence — one that was gone let a release run's
  SBOM upload hang forty minutes on 2026-09-02. The launcher no longer owns it, and
  `host.ReportIPv6Loopback` (`internal/host/launcher.go`) says so.
- **Memory pressure must cost a workload and never the host, and the bootstrap owns that setting
  too.** The `host-oom` phase (`(*seedPhases).hostOom` in `internal/phases/seed_host.go`, its script in `host_oomd.go`) installs `systemd-oomd`, writes `ManagedOOMMemoryPressure=kill` at 50%
  on `system.slice` and `ManagedOOMSwap=kill` on the root slice, puts `ManagedOOMPreference=omit` on
  docker, containerd, ssh and journald, and makes an 8G `/swapfile` where the host has no swap at
  all. Without it a squeeze LIVELOCKS the machine — measured 2026-09-11: ping answered, ssh and the
  console did not, and the kernel's own killer never fired because with swap the host crawls to a
  halt before an allocation fails. **containerd's omit is the load-bearing one**: every container's
  shim lives in its cgroup, so oomd killing it stops every container at once. oomd ignores
  `oom_score_adj` and `ManagedOOMPreference` cannot be set durably on a docker scope, so the later
  refinement is putting every spawned workload under one `--cgroup-parent` slice and that slice
  carrying the pressure rule. It applies through the SAME privileged `nsenter` helper the
  ipv6 rule uses, and unlike that rule it **warns rather than stops**: the platform comes up without
  an early killer, so a host with no systemd is skipped and a gap is named with the commands in the
  closing report. Everything it writes is written only where it differs, any existing swap is left
  alone, and `vm.swappiness` is appended to `/etc/sysctl.d/99-qits.conf` rather than written over it.
- **A send must survive a lossy route, so the bootstrap owns the host's congestion control too.**
  The `host-bbr` phase (`(*seedPhases).hostBbr` in `internal/phases/seed_host.go`, its script in `host_bbr.go`) runs `modprobe tcp_bbr` first, writes `tcp_bbr` to
  `/etc/modules-load.d/qits-bbr.conf` and `net.ipv4.tcp_congestion_control=bbr` to
  `/etc/sysctl.d/90-qits-bbr.conf` (each only where it differs), and `sysctl -w`s the running host.
  Cubic collapsed to 0.4 MB/s on a route dropping 1–2%; BBR moved the same bytes about twenty times
  faster. Since Linux 4.15 a new network namespace copies the host's value, so setting it before
  docker starts covers every container created after; a running container keeps its own until it
  is recreated, and the phase never enters one. Any OTHER sysctl file applied after ours that sets a
  different value is named and never edited. `net.core.default_qdisc` is left alone — BBR paces in TCP since 4.13.
  Same helper as `host-oom`, same rule: it **warns rather than stops**, and the closing report
  prints the commands. `QITS_HOST_BBR=0` turns it off.
- **Every image this run builds goes through `qits-buildkitd`.** The
  first build ensures the container (`internal/platform/docker.go`) — `moby/buildkit:v0.33.0`, `--privileged`, host network,
  `--restart unless-stopped`, `--oom-score-adj 500`, the 9 GB / 4 cpu bounds the old buildx
  driver-opts carried, and the named volume `qits-buildkitd-state` — and the teardown phase leaves
  it standing, so a rerun's seed builds find the warm cache. The container orchestrator used to
  re-ensure the same name, image and cache volume for the CI builds; it is retired (epic
  qits-3745), every release build now runs on a target's own buildkitd, and nothing re-ensures
  this one any more. Host network is how the client dials the daemon on
  the loopback and how a build's `RUN` reaches the internet (upstream bases, Maven Central) — and it
  binds `0.0.0.0:1234`, which kept the same container usable when the orchestrator moved it onto
  `qits-net`. Three things follow and none of them may be quietly undone: the host has no
  `buildctl`, so the client is `docker run --rm --entrypoint buildctl` of the SAME image (a
  `docker.HostRunSpec` like every other run; only buildctl's own arguments after the image are this
  program's list);
  `--output type=docker,dest=…` plus `docker load` is what replaces buildx's `--load`, which is why
  every `docker tag`, `docker create` and `stack deploy --resolve-image never` after a build is
  untouched; and a build's scratch directories sit under `QITS_SRC` rather than `/tmp`, because
  those `-v` paths are the one place in the `platform.Docker` facade a path is resolved by the DAEMON and
  not by the client. A named context is a docker VOLUME for the same reason
  (`-v <volume>:/named/<name>:ro`, `--local <name>=/named/<name>`,
  `--opt context:<name>=local:<name>`). No build carries a secret or a build argument the caller did
  not name. The old `qits-bootstrap-builder*` buildx builders are swept and nothing
  creates one again.
- **A seed build resolves the platform's own jars from the `qits-maven-seed` VOLUME, and from no
  server.** That volume is a file-layout Maven repository: `maven-seed` (`internal/phases/seed_maven.go`) deploys every seed library
  into it with `mvn deploy … file:///repo`, `seed-golden-masters`/`seed-pacts` (`internal/phases/seed_contracts.go`) pack the contract
  jars into it; after the idp, `store-seed` uploads its `eu/wohlben/qits` subtree into the store.
  No mirror runs: the rest comes from Maven Central direct. The buildctl client mounts
  it read-only as the named context `qits-m2` for every seed service image, the runner's and the
  node mirror's. The committed Dockerfiles cannot know that: each service's build `RUN` derives
  `https://registry.qits.$QITS_DOMAIN/artifacts/maven/maven` and
  `https://mirror.qits.$QITS_DOMAIN/mirror/maven/central` from `ARG QITS_DOMAIN=wohlben.eu`, which
  during a bootstrap is the LIVE platform. So `platform.SeedLocalMaven` (`internal/platform/seed_dockerfile.go`) bind-mounts the volume into that `RUN`
  (`--mount=type=bind,from=qits-m2,target=/qits-m2`) and replaces the two urls with
  `file:///qits-m2` and `https://repo.maven.apache.org/maven2`. A Go stage
  beside a Maven build (qits-network-access's helpers) has its `go mod download` replaced by
  per-directory downloads from proxy.golang.org (`platform.SeedLocalGo`). The `qits` CLI
  pins platform modules: `(*seedPhases).qitsCliSeed` (`internal/phases/seed_train_images.go`)
  copies their sources into the volume before
  the build, as a Go seed image does, and passes `QITS_DOMAIN`, which that Dockerfile requires. **Both
  refuse rather than guess** (`platform.SeedRefuseServers`): a Dockerfile with no line they match, or with `registry.qits.` or
  `mirror.qits.` left in a `RUN` or `ADD` afterwards, stops the phase naming the file and the line.
  Teach the rewrite the new shape; never let a seed build fall back to a server. A seed build
  passes no `qits-client-*` secret: the Dockerfiles' secret mounts then mount nothing, their
  `|| true` reads an empty credential, and a file repository asks for none.
- **The node mirror is the release qits-system's `MIRROR_NODE` line names** (qits-5049;
  `internal/phases/seed_mirror_node.go`): `qits/qits-mirror-node-go`, from qits-mirror-node-godaemon, built
  as the target's runner is (`buildGoDaemon`). Any other name, or a wrapper that does not declare that
  repository, stops the boot in `sources`. That includes `qits/qits-mirror-node`, the retired Java mirror:
  an older estate whose qits-system still pins it cannot be booted with this version. A wrapper that
  still declares qits-mirror-node-daemon can: the repository is skipped (`model.RetiredRepos`). While main
  of qits-system pins another release than the one the seed runs, both are built.
- **The `qits` of a workspace base comes from the image its `QITS_CLI_IMAGE` names** (qits-4393), which
  `seed-qits-cli` builds. A base from before that argument carries the retired Java `qits`, and `sources`
  refuses it (`seedCliPinOf`, `internal/phases/seed_workspace_images.go`).
- **Everything a seed service's poms pin is PRODUCED into that volume before its image, and the
  image's preflight proves it** (qits-889). `-DskipTests` resolves test scope, so that is more than
  the libraries: `seed-golden-masters` and `seed-pacts` (before `maven-seed`; no platform
  server, and only the deploy plugin from Maven Central) pack every golden-masters and pact coordinate the seed builds pin from the PUBLISHING
  repository's release — the provider's for golden masters, the consumer's for pacts, because the
  platform publishes a contract under that repository's `$QITS_VERSION`, its release tag — by
  `git archive` of the tag, or of its `release(<version>):` commit where the tag is gone (four pact
  pins on 2026-10-30), in `ContractPackager`'s layout (the platform packager's;
  `(*seedPhases).packContract` follows it). `maven-seed` resolves what it did not build
  from the volume too (`-Dqits.maven.repository.url=file:///repo`). No seed service is a Maven build
  since qits-system and qits-idp are Go (qits-4784, qits-4785), so no protocol jar is seeded either.
  qits-ci's daemon protocol and `qits-platform-access-cli-binary` left with qits-ci (qits-4058). Three pact consumers and the
  binary's producer are no pipeline repositories — `model.ReadOnlyRepos` is cloned and
  nothing else. Then `(*seedPhases).seedImage` (`internal/phases/seed_image.go`) reads the checkout's poms with
  `platform.MavenPins` (`internal/platform/maven_pins.go`) and asks the volume for
  every coordinate in ONE container, failing with the whole list. A new pin a seed image takes is
  therefore a preflight failure naming it: teach a phase to PRODUCE it — never let the build reach
  for a server, and never widen the preflight's skip list to get past it.
- **A seed image carries its REAL client, and there is no placeholder to fall back to**
  (qits-889). A seed service is deployed and serves browsers until the train replaces it, so the
  bundle at `model.SeedUIPath` is its webui gitlink built with `npm ci && npm run build` —
  in a throwaway `platform.NpmNodeImage` container on the committed tree (`git archive HEAD`), never
  in the checkout, whose package.json, lock and `.npmrc` stay byte-identical. Every `@qits` package
  a seed client's lock installs is built by `seed-npm-packages` (`internal/phases/seed_npm.go`, before the first image with a
  client) from the release its version names — a jslib's tag, whose release run refuses a manifest
  that is not `$QITS_VERSION`; a provider's golden masters under its `$QITS_VERSION` — into the
  `qits-npm-seed` volume, a jslib's own `@qits` pins first. **The LOCK is retargeted, not
  package.json**: `@qits` entries to the local tarball with its digest, the npmjs cache to npmjs
  (same path, same integrity), `tarball: file:` resolutions in a pnpm lock, so `npm ci` and
  `--frozen-lockfile` still hold the build to the committed versions. npm `overrides` cannot do
  it: every `@qits` pin is direct, and npm refuses to override a direct dependency (EOVERRIDE).
  The scope's registry is an address nothing answers at, so a `@qits` package nobody built fails
  by name instead of resolving from npmjs, where the scope is not ours; `platform.NpmRefuseServers`
  (`internal/platform/npm_seed.go`) is
  the generated `.npmrc`'s last word, and both lock rewrites stop on any platform host left. **A
  pin this boot cannot build stops the boot by name** — teach `internal/platform/npm_seed.go`/
  `(*seedPhases).npmClosure` to produce it; never bring a placeholder back.
- **Phase 1 builds EVERYTHING the platform runs, and what it does not is a named list**
  (qits-889). The seed is every service the platform runs in steady state — `model.Core`,
  qits-workspaces included, qits-configuration not since its retirement — and the images it
  starts workspaces and agents from are built too: `qits/workspace-base`, `qits/workspace`, `qits/projects-daemon`,
  `qits/project-agent`, and the `qits` binary and browser base the workspace base carries
  (`seed-qits-cli` … `seed-project-agent`). Their versions are READ, never chosen:
  `(*seedPhases).workspaceImages` (`internal/phases/seed_workspace_images.go`) starts from the consumers' `qits.workspace-daemon-protocol.version`
  / `qits.projects-daemon-protocol.version` pins (the jar's version IS the image tag) and closes
  over the `ARG WORKSPACE_BASE`/`ARG BASE`/`ARG BROWSER_BASE`/`ARG QITS_CLI_IMAGE` pins each release
  tag names. A workspace base from before qits-4393 pins the CLI in its pom instead
  (`qits.platform-access-cli-binary.version`): `seedCliPinOf` reads both, and only such a CLI is
  built with Maven. What phase 1 leaves to phase 4 is
  `model.DeferredToPhase4` — satellites the train deploys — and what this boot never
  releases is `model.NotBuilt`; each entry
  of either carries its reason, and the summary prints both under their own headings.
  `TestBootstrapPlanEveryRepositoryIsBuiltInPhaseOneOrDeferredOrNotBuilt`
  (`internal/phases/bootstrap_plan_test.go`) fails a repository the model clones that is in none of the three:
  `seedPhaseOneBuilds` (`internal/phases/seed_system_runner.go`), `DeferredToPhase4` or `NotBuilt`. Add to one of the three, with
  the reason — never let a repository drop out of all of them.
- **A PLATFORM-BUILT BASE comes from this run's own build, through `qits-oci-seed`, never a
  registry.** qits-buildkitd is its own daemon and cannot read the host's image store, so a `FROM`
  of an image this run `docker load`ed would be a pull — from Docker Hub, or from the live
  registry the committed `ARG` default names. A base is therefore exported a second time as an OCI
  layout into the `qits-oci-seed` volume (`--output type=oci,tar=false`), and a dependent build
  reads it back as a named context (`--oci-layout base<i>=…`,
  `context:<ref>=oci-layout://base<i>@<digest>`, `(*platform.Docker).BuildSeedImage`). `platform.SeedLocalBase`
  rewrites the base argument's default to that local reference and refuses a file that declares
  none; `platform.SeedRefusePlatformBases` refuses a build any stage of which would still start
  from `registry.qits.`/`mirror.qits.`. A `docker-image://` context is NOT the answer: on a
  standalone buildkitd it resolves from a registry too.
- **No docker argv is spelled here — qits-integrations-golib's `docker` package spells them all**
  (qits-2212). `platform.Docker` (`internal/platform/docker.go`)
  names what to run and the library's builders render it, belting every name, volume, network,
  mount, image and label on the way out, so a name read back off `ps`/`ls` that would read as a
  flag is refused rather than run. Names read back from docker go through the REFERENCE-belted
  builders (`docker.Argv.StartByReference`, `RmReferences`, `ServiceRmReferences`, `NetworkRm`), never the
  DNS-label ones, which refuse a swarm task's `qits_x.1.abc` or a versioned runner name. A shape the
  `platform.Docker` facade does not offer is built with the library in the phase and handed to
  `(*platform.Docker).Run(ctx, *proc.Cmd, …)`, which exists only for that: a library argv plus a mask, stdin, timeout or
  environment. `proc.ProcessRunner` (`internal/proc/runner.go`) keeps its contract (the `$ ` echo, ANSI cleaning, masking, the
  capture limit and tail, the run log) and hands spawning, stdin, the deadline and the
  kill-and-reap on cancel to `docker.Stream`. The one process this program still
  spawns itself is the launcher's attached payload run (`host.Launcher`, `internal/host/launcher.go`,
  with the terminal's own stdin, stdout and stderr), whose argv is
  `internal/host/containerrun.go`'s `Plan` rendered from a `docker.HostRunSpec`.
- **The seed is a docker STACK, and four compose words do not survive the move.** The generated
  file carries no root `name:` and no `group_add:` — either one makes `docker stack deploy` refuse
  it outright, measured — no `container_name:` (ignored; a task's container is
  `qits_<service>.<slot>.<taskid>`) and no `restart:` (it is `deploy.restart_policy`). The two
  socket-holding seed services take the socket's group as their PRIMARY group, `user:
  "1001:<gid>"`, because a stack file has no way to say a supplementary one; their deployed
  successors get the socket's group from the deployer itself, for the socket bind their own
  `deployments.yml` declares. Two is the SEED's count: a third
  service holds the socket among the DEPLOYED ones — see the bullet below. **Every name-based check went with
  it**: a seed service is found through `docker service ls`, under `qits_<alias>` or the bare
  `<alias>`, never through `docker ps`. A container name is still the right question for a
  DEPLOYMENT — the deployer runs `docker run` containers named `qits-pd-…` until phase 3 of the
  swarm migration lands — so the two lists are asked together and neither replaced the other.
- **Never a seed service beside a deployed container.** That is the rule the stack file has no
  `depends_on` for, and swarm made its second half necessary: a compose sibling stayed down once a
  cutover removed its container, while a SERVICE's task is restarted within seconds. So a rerun
  leaves a deployer-managed application out of the FILE (a stack deploy takes no service list) and
  removes any seed service of it outright. The deployer itself is the exception: its release runs
  under the seed's own service name, and only the label it writes tells the two apart.
- **A bootstrap is FOUR STEPS, in the owner's order, and `phases.BootstrapPlan` (`internal/phases/bootstrap_plan.go`) is built around them.**
  (1) Build locally everything the platform needs, out of the `qits-maven-seed`, `qits-npm-seed`
  and `qits-oci-seed` volumes and upstream sources only, with the temporary bootstrap ingress
  serving the progress page the whole time. (2) Bring the platform up as it
  runs in steady state: `seed-images-publish` puts each `model.SeedDeployed` application's
  seed build in the store as `qits/<application>:<real release tag>`, and `seed-deploy-*` (`internal/phases/pipeline_seed_deploy.go`) hands the
  deployer that version at its manual door — nodes-control first, the registry last, once the host
  has its way into the private network. The old VPN and qits-public are part of no boot (qits-5772):
  `model.SupersededRepos` are read while the wrapper declares them, and move to `RetiredRepos` once
  they are archived (qits-4989). A Go
  seed build resolves a pinned `qits-<app>-golden-masters` module from the provider's
  `golden-masters/` at that release, packed the way the CLI's contract packager publishes it. (3) `edge-ready`, then this host's target, with the
  host's way into the private network made before its runner starts (`network-use`, see the
  bullet below). qits-maintenance and qits-release are seed-deployed after the target, because
  the train needs both. (4) Only then the train: one qits-release request per publisher, then per
  deployable, in which the seed-deployed applications are deployed AGAIN from their release's
  image. Three things hold it together and none may be quietly undone. **The version is the real
  tag**, never a stand-in: the deployer reads `deployments.yml` at it, and a
  missing tag deploys the defaults. **`SEED_DEPLOYED_<APP>` in `.qits-bootstrap.env` is written
  BEFORE the door is posted** (`platform.BootstrapSeedDeployedPrefix`) and emptied only when the release image's row is ACTIVE; it is the
  only thing that tells the train a healthy ACTIVE row at the right version is a placeholder. **The
  deployer is not seed-deployed**: its self-update stays last of the train.
  Before the first seed deploy come `qits-project`, `git-repos`, `project-files` (qits-5916), `environment`,
  `deployment-settings` and `certificate-ready` — the spec is read name-addressed, the manual door
  deploys nothing without a platform environment, every deployment takes its environment from the
  settings store, and every `tls: wildcard` one takes the certificate qits-certificates holds
  (qits-4836: nothing after that phase accepts the temporary one). Then the target's declaration,
  nodes-control and its agent (next bullet).
- **nodes-control AND ITS AGENT ARE THERE BEFORE THE FIRST DEPLOYMENT** (qits-5767;
  `internal/phases/pipeline_nodes.go`, `internal/phases/node_agent.go`; the README has the steps). The
  deployer makes services at nodes-control (`QITS_DEPLOYMENTS_NEW_SERVICE_HOME=nodes`, in the seed stack
  and in its settings). Six rules. **Every hand-started service has
  `qits.platform.deployments.application=<env>:<application>`** and never the deployment label: the
  deployer finds the copy it replaces by it. **What has the label `qits.nodes.id` is out of every stack
  file** (`(*Boot).deployedServices`): `docker stack deploy` would take the label off, and the agent
  would lose the service. **nodes-control is a service of its own, not of the stack**, under the name the
  deployer uses, and its credentials are the deployer's rows before it starts: its first deployment
  updates it in place, and a new password would cut it off in the middle. **A service is nodes-control's
  only when the deployer's list says `nodes` and Docker's service has the label `qits.nodes.id`**: the list
  survives with its volume. **What a hand-started
  service has is named as the deployer derives it** (qits-5902), and `seed_first_deployment_test.go` compares
  it with the real `deployments.yml` in the release check. **The calls of the homes are
  in `pipeline_nodes.go` only.**
- **The door the target dials is proved before it dials it, and a domain boot needs a real
  certificate.** `edge-ready` (`internal/phases/pipeline_edge.go`) polls `https://{system,idp,registry,projects}.qits.<domain>` — the
  names the target's runner dials (qits-system's target install script, the token endpoint,
  `/v2/`) — until each answers over a certificate
  this process trusts (`internal/api/trust.go`), bounded by
  `QITS_EDGE_READY_TIMEOUT`. A private host is probed the way its dialler reaches it: through the
  resolver edge's VIP (`platform.PrivateEdgeResolvers`, a port of the system-runner's `PrivateEdge`), from a
  helper container of the payload image on `qits-private` running `qits-bootstrap http-probe`
  (`api.ProbeMain`, `internal/api/probe.go`; `pipelineResolverEdgeProbe`); a public one from
  this process. A `421` (a host withdrawn to the private edge) is never served. **A boot without a domain can never pass** — the platform is addressed
  by subdomain and CI reaches it only through its public names — and neither can `QITS_ACME_MODE`
  staging or off, so the `bootstrap` command refuses both before anything runs
  (`refuseWhatLeavesTheMachine` in `cmd/qits-bootstrap/commands.go`; `config.DomainMissingRefusal`,
  `config.AcmeEdgeRunnerRefusal`, exit 2) and `edge-ready` again (`pipelineRefuseEdgeRunner`).
- **A rerun over a deployer-managed edge starts no bootstrap ingress.** Both ingress phases skip
  when the edge is a service under its bare alias or a `qits-pd-` container — `pipelineSeedPlan`'s
  (`internal/phases/pipeline_seed_plan.go`) own test
  (`TestSeedPhasesARerunOverADeployedEdgeStartsNoBootstrapIngress`, `internal/phases/seed_ingress_test.go`)
  — because a second door would bind 80/443 against the platform's. With the edge deployed in the
  middle of the boot, that is the common rerun.
- **Deployment configuration is the deployer's own settings store, and the bootstrap writes it
  once the deployer answers** (qits-765). qits-deployments takes every deployment's environment
  from its `pd_setting` rows and its shape — volumes, binds, publishes, aliases — from the
  repository's own `.config/qits/deployments.yml`. There is no extras file and no
  qits-configuration any more (retired in qits-1396): nothing here renders, imports or flips either,
  and `TestDeploymentSettingsNothingInTheProgramWritesOrDialsQitsConfiguration`
  (`internal/platform/deployment_settings_test.go`, Java's `DeploymentSettingsGuardTest`) fails the build on any code that dials or writes
  qits-configuration again. What the image defaults cannot know is `platform.DeploymentSettingsOf`
  (`internal/platform/deployment_settings.go`) — the
  domain, the passwords this run generated, the push token, the ACME account, the
  daemon override, the port when it is not 8080, the names the sources carry where they are not this
  platform's — and `deployment-settings` (`(*pipelinePhases).deploymentSettings`, `internal/phases/pipeline_settings.go`) PUTs each row to
  `/deployments/api/settings/{application}/{environment}/{key}` under the bootstrap's `qits:system`
  bearer, values never printed. **The TLS PEM paths, the reload period, and ACME on/production are
  the edge image's own defaults now (qits-2009)**: a row is stated only where this installation
  differs from them — `QITS_EDGE_ACME_ENABLED` only to turn ACME off, `QITS_EDGE_ACME_MODE` only
  for a mode other than production — and the email and the extra SANs are stated whenever ACME is
  on, because the image has no default for either. The Hetzner token is stated beside them but is
  **qits-egress's** row, `QITS_EGRESS_SECRET_HETZNER_DNS` (qits-2618): the deployed edge calls
  Hetzner through qits-egress and holds no token. The SEED edge alone talks to Hetzner directly —
  the swarm secret, `QITS_EDGE_ACME_HETZNER_TOKEN_FILE` and `QITS_EDGE_ACME_HETZNER_API_URL` in the
  stack file — because qits-egress is deployed by the train, which needs the certificate the seed
  edge orders. qits-dns gets no node address, because there is no `node.<domain>` (qits-5772), and
  qits-certificates its own `QITS_CERTIFICATES_ACME_ADDITIONAL_NAMES` beside the edge's extra SANs
  (qits-3256, qits-3273). **The edges forward to qits-dns and write no records, on every boot**:
  `QITS_EDGE_PRIVATE_DNS_FORWARD_TO=<env>-qits-dns:5300`,
  `QITS_EDGE_OVERLAY_DNS_FORWARD_TO=<env>-qits-dns:53`, `QITS_EDGE_DNS_RECORDS_ENABLED=false`, and
  qits-dns's `QITS_DNS_ZONE_MODE=write`. Each variant inherits its key and the deployer refuses a
  variant whose key has no row. No flip: qits-dns is seed-deployed before the edges. The SEED edge
  still writes the zone in the compose window, and is retired before qits-dns can write. **Its place is the
  whole ordering argument**: after `environment`, which proves the seed deployer answers writes,
  and before the first `seed-deploy-*` with only `certificate-ready` between, because every deployment reads the rows — the
  edge's ACME account rows above all, or its cutover orders no certificate for the domain it is
  given. The seed deployer itself reads none: it is started from the stack
  file, which therefore spells its own `QITS_PLATFORM_DEPLOYMENTS_*` env, and its successor reads
  its own rows at the self-update last of the train. A PUT is an upsert, so a rerun writes the same
  rows again. The seed pullers no longer get a config volume at all: the deployer and
  qits-system each write their own `config.json` under `/tmp/qits-docker` from
  their `QITS_RESOURCE_IDP_CLIENT_ID`/`_SECRET` pair at boot (qits-2266).
- **A DEPLOYMENT IS A RELEASE, and there is no ref that deploys.** qits-release builds a release
  request, tags it, publishes `qits/<app>:<version>` and announces `SoftwareRelease`;
  qits-deployments enters a deployment request and pulls that image into the one designated
  platform environment. So this program seeds NO `environment/*` ref, derives none, and
  spells none in a generated file — the deployer's environments have no branch column to hold one.
  What a bring-up does instead is open one ordinary release request per repository.
- **One binary, two halves, ONE configuration contract.** Outside a container the binary launches
  itself inside one; inside it, it runs the phases. The host half reads the same `config.BootstrapConfig`
  and re-interprets no `QITS_*` value: the container's working directory is the launcher's, so
  `.env` is the same file and a relative path is the same path, and every state directory is
  bind-mounted at its own path so an absolute one is too. Do NOT give the launcher knobs of its own.
  The two names it sets — `QITS_IN_CONTAINER` and `QITS_WEB_BIND` (`internal/host/containerrun.go`) — are plumbing, not knobs: the
  first says which half this is, the second says which half may hold the browser view's port, and a
  person sets neither.
- **`unwrap` must never remove what the run is standing on.** Its `containers` phase (`internal/phases/unwrap_phases.go`) excludes the
  container it is running in, and the payload image is `qits-bootstrap:<content sha>` (`internal/host/payload.go`) rather than
  `qits/…` so the image sweep leaves it. Both are the same bug — `docker rm -f` on yourself — and
  both are fixed by exclusion rather than by narrowing a pattern, because the patterns are what a
  machine's qits objects look like and must keep matching.
- **A repository has TWO identifiers and this program mints one of them.** The STORAGE id is
  qits-githost's key — an opaque UUID, `/git/<id>` is the address of the store, and the deployed git
  host serves that scheme to qits-projects' service client alone (`qits.githost.storage-client`,
  whose guard demands the client's self-role). The PUBLIC identity is `(projectId, repoName)`, and
  `/git/<projectId>/<repo>.git` is the one clone url there is — with the project's SLUG as the
  public spelling of the first segment, which qits-projects resolves as readily as the id.
  **The registry that resolves a name is the git host's (epic qits-3368), and qits-projects is a
  seed service, so both answer before the first push.** `git-repos` (`internal/phases/pipeline_git_repos.go`) does all three acts per
  repository, in this order and no other: mint the uuid, `PUT /git/<uuid>`, hand the git host the
  pair through `POST /githost/api/projects/{projectId}/repositories/adopt` (no backup url: the git
  host refuses one on a fresh seed, and its wrapper reconcile derives it later). A name is resolved
  first through `GET /githost/api/projects/{projectSlug}/repositories/{name}`, so a rerun creates
  nothing that already resolves. The pairing is written to
  `.qits-bootstrap.env` before the bare is made (`(*platform.BootstrapState).PutRepositoryID`) and read back by `recorded-state`, so a resumed run
  addresses the bares it created — a uuid has nothing to re-derive it from, and `(*Boot).StorageID`
  (`internal/phases/boot.go`, minting with `model.SeedStorageID`) is
  the one place that mints and the one place that remembers.
  **`(*Boot).GitURL` is the one place that decides which address a push uses**, and it flips once per
  boot in that phase; no phase may decide it for itself. The lifecycle PUT is the only thing this
  run ever addresses by id, and every PUSH is name-addressed — which is what puts `projectId` and
  `repoName` on each push's event. Two things hold the shape together and each is a boot that fails
  if it moves: everything after `seed-deploy-githost` MUST be name-addressed, because that deployment
  closes the storage scheme behind it; and the guard is therefore the deployed git host's own
  default and never on the seed stack — seeding qits-projects did not change that and could not, because
  the credential the PUTs present is the BOOTSTRAP's and the guard demands one other client's
  self-role. `README.md`'s "Two coordinates, one seam" is the long form.
- **The seed qits-projects is the Go service, and it holds back nothing.** The Java service had a
  startup self-seed and a wrapper reconcile, and the seed stack started it with both held
  (`QITS_STARTUP_SEED_ENABLED=false`, `QITS_STARTUP_SEED_RECONCILE_REPOSITORIES=false`): a self-seed
  that fired while the idp was still coming up rolled its own project row back, and a reconcile in
  the seed window mirrored every repository in from the org minutes before this program had created
  a single bare. The Go service (qits-3398) has neither, so the stack spells neither key, and
  `internal/platform/compose_template_test.go` asserts the projects block carries no
  `QITS_STARTUP_SEED`. The `qits-project` phase (`internal/phases/pipeline_project.go`) finds the
  `qits` project or creates it. If a later qits-projects grows a startup seed or a reconcile again,
  it has to be held for the seed window the same way.
- **Phases are rerun-safe**, the same way the script's were: 409s tolerated, existing networks
  adopted, an already-attached container accepted, up-to-date pushes no-ops, publishes probed
  before they are made. Ask what runs now, never what this process did: from the registry's seed
  deploy on, the seed's 443, its record and its place on qits-net are gone (Java's `RerunTest`, ported
  whole as `internal/phases/rerun_test.go`, which runs the plan's own phases; more rerun cases sit
  beside each phase's tests, e.g. `TestARerunOverTheSeedRegistryTakesPort80Alone`
  in `internal/ingress/ingress_test.go` and
  `TestBootstrapPlanAWarmRerunStillRegistersTheRepositoriesAndWritesTheSettings`).
- **Every push to the git host survives a bounded flux window** — `(*Boot).Push`, retried every 5
  seconds for 90, through `engine.Await` so each failed attempt is on the screen. The boot deploys the
  platform's own postgres mid-run and that cutover severs every connection pool for seconds:
  measured on 2026-08-11, phase 52's push of qits-platform-idp met phase 51's postgres and exited
  128, killing a 30-minute boot at 52/67. The retry is on ANY failure because a push is idempotent
  and rerun-safe; a real misconfiguration costs the window and then fails with git's own last
  words, the attempt count and the elapsed time. Push through `(*Boot).Push`, never `(*platform.Git).Push`: the
  token is masked there once, for every attempt.
- **Rerun-safe is not rename-safe, and the `environment` phase (`internal/phases/pipeline_environment.go`) is where that line is drawn.**
  `--platform-env` names the standing environment, which is also the PLATFORM environment: the one
  tier whose branch deploys the platform plane. Bootstrapping over a platform whose environment
  carries another name is **refused**, and the refusal is the feature. The name is inside every wire
  alias, every deployed container name and every recorded idp secret key, so a PATCH would leave the
  platform running as `<old>-qits-*` while every generated file addresses `<new>-qits-*` and the idp
  is handed clients nothing holds credentials for. This phase repairs none of that, and half of it
  is only repaired by redeploying everything. It stops instead, names what stands there, and points
  at `unwrap`. The old `List.of("qits", "dev")` rename was right for a migration with two known
  names and one destination; it is wrong for a knob that makes every name reachable.
  Moving the plane on a live platform is a PATCH on the deployer's `pd_environment.platform` — with
  the undeploy and redeploy that implies — and is deliberately not here.
- **`unwrap` keeps the retired platform's patterns forever.** Cleaning a pre-merge-back machine is
  in scope, so the qits-cd labels and the pre-rename name prefixes stay beside the current ones.
  Adding a pattern is how this changes; removing one is not.
- **A volume is data, config or CACHE, and the three sweeps differ.** `--with-data-volumes` starts
  this platform's state from nothing, so it takes `qits-*-data`, `qits-maven-seed` (the run's
  file repository of seed-built qits jars and Go module sources), `qits-npm-seed` (the `@qits`
  tarballs and seed client bundles) and `qits-oci-seed` (the platform-built bases as OCI layouts)
  and keeps
  `qits-*-config` and `qits-maven-cache`; `--with-volumes` takes every `qits-*` volume. The cache
  holds third-party jars the bootstrap's own maven containers pulled from Maven Central — one
  `/cache` mount named by `-Dmaven.repo.local`, shared by the seed and every phase-1 build
  (`phases.SeedMavenCacheVolume`) — and re-fetching that world on each re-bootstrap is what throttled this host on
  2026-08-11. **Every one of those scripts deletes `eu/wohlben/qits` out of the cache first**: a
  third-party jar is immutable at its version and a seed-built qits jar is not, because seed
  builds reuse calvers across runs.
- **A name in `internal/model` is the APPLICATION name without `qits-`, and it is load-bearing
  three times over**: the wire alias, the seed image tag and the deployer's application key.
  **The REPOSITORY is a second name, and `model`'s `repositories` map is where the two part
  company.** It used to be one name doing both jobs; the phase-2 renames moved the repository into
  the `<component>-<role>` grammar and moved nothing the running platform answers to, which is what
  `deployments.yml`'s `application:` key pins from the repository's own side. So `model.Repo(name)`
  answers the git-host repository, the clone url, the `.gitmodules` entry and the checkout
  directory, while `model.Application(name)` answers everything the platform is addressed by — and
  `model.WireAlias`, `model.PdNamePrefix` and the settings rows are the only callers of the second. Getting
  them the wrong way round points the boot's own database at a host nothing serves.
  **The wrapper DIRECTORY is no longer one of them, and that is deliberate.** The wrapper moved
  from six archetype directories to `components/<component>/<repo>`, and a component is not
  derivable from a name — `qits-ci-frontend` belongs to component `qits-ci`. So the wrapper's own
  `.gitmodules` is the authority on where a repository sits: `estate.GitModules` (`internal/estate/gitmodules.go`) reads it, `platform.RunState`
  (`internal/platform/runstate.go`) looks each repository up by name, by the path's last segment and by the url's, and
  `model.RepoPath` is only the fallback for a wrapper this machine has not cloned yet.
  Nothing here spells a layout that a checkout could contradict. There is no plane any more: every
  service is an ordinary service in the one environment, and the tier lives in the WIRE ALIAS
  (`prod-qits-ci`) that `model.WireAlias` derives.
- **Which repositories the platform has, and what each one is to the boot, is DERIVED — there is
  no list to add a repository to** (qits-3). Membership is the wrapper's `.gitmodules` less
  `model.ReadOnlyRepos` (`(*platform.RunState).PlatformRepos`, what `sources` clones), and what each
  repository is comes from its own declarations through `internal/graph` (the port of `qits-bootstrap-graph`): a repository with
  a `deployments.yml` is deployed (less the database the seed holds), every other one is pushed,
  and a pushed one another repository pins at a release version gets a release request. `(*Boot).Estate`
  derives that once per run (`estate.Estate`, `estate.BootOrder`); the `plan-train` phase (`internal/phases/pipeline_plan_train.go`) turns it into one
  `push-`, `release-` and `deploy-` phase each, deploys ordered by the RUNTIME edges and
  the cutover rules (`estate.Rules`, `internal/estate/cutover.go`; Java `CutoverRules`) — the one place a cutover reason no declaration carries is written down. A new
  repository joins by being a submodule with honest declarations; a new deploy-order reason is a
  rule entry quoting it, never a position. `qits-bootstrap order --wrapper <checkout>` (`estate.RunOrder`) prints the derivation.
- **The seed stack grants the host's docker socket to TWO services, and every grant is a socket
  bind somebody wrote on purpose.** qits-deployments is a deployer, and qits-system owns the admin
  console's terminals. (The container orchestrator was a third until it retired, qits-4264.)
  Another is a decision, not a mount: it needs `binds: /var/run/docker.sock:/var/run/docker.sock`
  in that repository's own `deployments.yml` — the deployer adds the socket's group itself, which
  is what makes the socket usable by a container running as uid 1001 — plus a comment saying why
  the power belongs there rather than behind an endpoint on one of the two. The seed stack grants
  the two by hand (`user: "1001:<gid>"`); the deployer's goes with qits-5768. A socket holder that also PULLS needs a `config.json` of its
  own, and each writes it itself now (qits-2266): at boot, under `/tmp/qits-docker`,
  from the `QITS_RESOURCE_IDP_CLIENT_ID`/`_SECRET` pair the seed stack already hands it, naming
  the hosts that holder pulls from. The bootstrap no longer
  writes any of them — Java's `SeedPhases.dockerConfig` and the `docker-configs` phase are gone, and
  neither was ported.
- **This host's TARGET holds the socket as a CONTAINER, and never as a deployment.** Every CI run
  is a lease on a qits-system target since qits-1547 (and every workspace one since qits-1535), so
  `target-localhost` (`internal/phases/pipeline_target.go`) declares a target at `POST /system/api/targets` (named after the host, or
  `QITS_TARGET_NAME`; an unusable name is refused, never altered, qits-4999; reservations:
  workspace 1, desk 1; total slots from `platform.TargetSlotsFor`, `internal/platform/target_slots.go`), offers release memory on it with a `PATCH`
  (qits-4827: the create takes none; a target that registered or offers some is never changed), and
  `target-runner` starts the
  runner image qits-system pins — `qits/qits-system-runner-go`; a pin of any other image, the
  retired Java runner's included, stops the boot in `sources` (`seedSystemRunnerPin`, `internal/phases/seed_system_runner.go`,
  qits-4858) — the way
  qits-2775 starts its successor: `docker create` with the resolver edge's VIP and upstreams as
  `--dns`, `docker network connect qits-private`, `docker start` (qits-2811; no resolver edge fails
  the phase) — the install line's container contract, plus the three shared volumes of this
  host (`QITS_SYSTEM_RUNNER_CREDENTIAL_VOLUME=qits_shared_dot_claude`, `_M2_VOLUME`,
  `_PNPM_VOLUME`) — and the runner rolls itself over from then on. It runs before the first release
  request, so qits-system is a seed service. `target-mirrors` then waits until the runner has routed
  the node to its mirror, whose image `seed-image-mirror-node` built; the Java and the Go mirror look the same here, because
  the runner's own `nodeMirror` check answers for either. It stays as the platform's own target; nothing
  decommissions it. Do not give it a settings row, a deployments.yml or a stack service: a
  deployer replacing the container would race the runner's own rollover. It replaced the CI runner
  (`runner-localhost`, `qits/qits-ci-runner`) and the workspaces runner.
  **Whose target it is decides whether anything is started**: the phase acts only when qits-system
  lists no target, or one of its targets carries the `LOCALHOST_TARGET_ID` this installation
  recorded in `.qits-bootstrap.env`, whatever its name (plus the crash window: a lone target that
  never registered and was never seen, named as this run would name it or `localhost`, the name
  before qits-4999). Find our target by its id, never by its name: a person may rename it.
  Every other listing is somebody's and a skip —
  `pipelineTargetDecision` (`internal/phases/pipeline_target.go`) is the one place that decides it, and its tests
  (`internal/phases/pipeline_target_test.go`) are the live
  platform's protection.
- **The platform host gets its way into the private network before the target's runner starts** (qits-2830,
  qits-5772). From `seed-deploy-artifacts-goservice` on, `registry.qits.<domain>` answers only in
  `qits-private`, so every host-dockerd pull after it needs a route there. nodes-control's agent makes it
  (`internal/phases/pipeline_network.go`): `network-share`, `network-use` (a trial, then for good),
  `device-entrance`, the registry's seed deploy, `registry-reached`. **The order is load-bearing**: after
  `seed-deploy-dns`, which the share names; before the registry leaves the host's 443; and before
  `node-agent-home`, because the agent confirms the trial over the temporary way. **The agent makes routes and
  no names**: the seed deploys write `nodes.<domain>` and `registry.qits.<domain>` into the zone
  (`seedRecord`), and the probe runs in the host's network, with its resolver. The seed containers dial
  nodes-control at its alias, because a lookup before the record exists is remembered for up to an hour.
  **A platform that still has the old VPN keeps it**: `oldVPNCarries` makes the first two phases stand aside,
  unless the host uses its own share already. **`on` at nodes-control is no proof**: it keeps the last report of
  an agent that is cut off, so `network-use` also asks the host for the route. **The entrance is opened again
  only when nodes-control says that this host's new keys or its leaving switched it off** (`entranceLostWith`),
  never because it is off.
  The pact with nodes-control is made from a copy of its golden masters
  (`internal/contracts/foreign/nodescontrol`, refreshed by hand); the fakes in `pipeline_nodes_test.go` and
  `pipeline_network_test.go` have their shape.
  There is no `registry-mirrors` advice either — dockerd sends no credential to a mirror, so the
  entry gave no cache; preflight only says so when a daemon still names `mirror.qits.<domain>`.
- **THE ADDRESS AND THE IDENTITY ARE ONE NAME NOW, and a copy of it is a silent 401.** They were
  two while the platform plane existed: the Java `PlatformModel.dialAlias` was what a peer dialled,
  `<env>-qits-platform-idp`, and the wire alias, the seed stack's service key and the idp client id,
  went bare on that plane. The plane is deleted, so `model.WireAlias` answers both questions,
  `<env>-qits-<app>` for every application
  (`TestEveryApplicationIsReachedAndIdentifiedByTheSameQualifiedName` in
  `internal/model/model_test.go`). Every URL in a generated file, in `config.BootstrapConfig` and in
  a health wait, the `QITS_RESOURCE_IDP_CLIENT_ID` lines, the stack's service keys and
  `(*seedPhases).idpClients` (`internal/phases/seed_idp.go`) all take it. Qualifying a client id
  that a live platform holds bare does not rename the client — it mints a second one beside the
  live `pd_resource` row and leaves every deployed peer holding a credential for the first. The
  templates (`internal/platform/compose_template_text.go`) still carry the Java stack's two
  placeholders, `${DIAL_<APP>}` and `${ALIAS_<APP>}`, which now hold the same value, and
  `${SEED_NETWORKS_<APP>}` puts a seed service on the networks its peers dial it on.
  **The idp's old issuer variable is gone (qits-730).** The idp derives its own issuer —
  `https://idp.qits.<domain>` — from `QITS_DOMAIN` in code and reads no environment variable for
  it any more, so this program writes nothing for it: no bare placeholder, no seed stack entry,
  no setting.
- **Nothing outside `internal/model` decides a wire alias or whether a service is told its tier.**
  Both change when an application moves plane, so `model.WireAlias`, `model.PdNamePrefix` and
  `model.ModelTokens` are the only places either is built — the generated stack
  carries `${ALIAS_<APP>}` and `${TIER_ENV_<APP>}` placeholders, and `config.BootstrapConfig`'s urls derive
  too. A concatenated copy is a peer dialling a name nothing answers to, or an audience the idp
  never mints, and both fail as a silent 401. **A client id is one of those aliases and not a third
  family**: the seed stack spells `QITS_RESOURCE_IDP_CLIENT_ID: ${ALIAS_<APP>}`, which is exactly
  what the deployer's own `PdNetworks.alias` derives. The retired `${CLIENT_KEY_<APP>}` family was
  the env-var infix of the idp's per-client config keys, and it went with them.
- **IDENTITY IS CREATED AGAINST A RUNNING IDP AND NEVER WRITTEN INTO A GENERATED FILE.** Three
  phases in this order, and every gap is load-bearing: `idp-bootstrap-client` resolves the ONE pair
  this program owns (recorded in `.qits-bootstrap.env` as `IDP_SECRET_<ENV>_QITS_BOOTSTRAP`), and
  makes a new secret only while the idp has no `idp_seed` row (qits-5130);
  `seed-idp` brings qits-platform-idp up alone, seeding its first database service client from that
  pair through `QITS_IDP_SEED_CLIENT_ID`/`_SECRET` — once per installation, gated by an `idp_seed`
  marker row rather than by the variables, so the pair stays spelled on every boot; and
  `idp-clients` creates the five seed services' clients at `POST /idp/api/service-clients`,
  recording each secret in qits-deployments' `pd_resource` registry. Only then is the stack file
  generated, because until then the values do not exist.
  **The seed stack carries what this run knows and the settings carry nothing of it.** A seed block
  gets `QITS_RESOURCE_IDP_URL` / `_CLIENT_ID` / `_CLIENT_SECRET` because it starts before anything
  could inject one; a deployed application is handed the same triple by the deployer off the same
  registry row, and those variables are written BEFORE an application's own settings where the
  last assignment wins — so a credential in the settings would not configure the deployment, it
  would SHADOW the row that is kept current and outlive every rotation of it.
  `TestDeploymentSettingsNoSettingCarriesAnIdentity` (`internal/platform/deployment_settings_test.go`) fails the build on `QITS_RESOURCE_*`,
  `QITS_IDP_CLIENT*`, `QITS_OIDC_CLIENT_*` and `QUARKUS_OIDC_CLIENT_*` in what this run writes.
  **No service is told which audience to validate either.** Every image ships
  `quarkus.oidc.token.audience=qits-platform` as one literal name, and the idp puts that name on
  every token it mints whatever the caller asked for, so there is no per-service audience for a
  variable to name. What stays on both sides is `QITS_AUTH_MACHINE_REQUIRED` — the gate — and
  `QUARKUS_OIDC_AUTH_SERVER_URL` — the issuer, one address per platform. (Those are the services'
  names, Quarkus or not; the port of this CLI changed none of them.)
- **ONLY CI MAY PUBLISH TO qits-artifacts, and this run's exception is a credential it hands back.**
  The store's anonymous publishing door is closed (user ruling 2026-09-13) and `qits:ci-run` is the
  only role that opens it. The bootstrap publishes before any CI exists, so it commissions ITSELF
  one (`internal/api/publishcredential.go`): `POST /idp/api/clients` with `contextKind: bootstrap-publish` and `gitRefs: []` — the idp's
  `CommissionRoles` gives that kind `qits:ci-run`, and the empty list says it may push nothing.
  **Phase 1 publishes NOTHING, and no phase before `seed-idp` talks to a store or a mirror**
  (qits-889): every seed build resolves the platform's jars from the `qits-maven-seed` file
  repository and the rest from upstream, and no `seed-artifacts`/`seed-mirror` is started by hand.
  The store is filled ONCE, by `store-seed` (`internal/phases/seed_store.go` `(*seedPhases).storeSeed`) — after `seed-health`, before `images-publish` —
  which uploads the volume's whole `eu/wohlben/qits` subtree in one container, a `curl -T` PUT per
  file with the bearer on every request (preemptively: the maven surface answers an uncredentialed
  PUT with a plain 401 and no challenge). It HEADs each file first and leaves what the store holds
  alone, because a release path is immutable and a rebuilt seed jar's bytes differ (403). The same
  phase then uploads the platform's Go modules (qits-4819, `(*seedPhases).goStoreSeed`): a release reads them from
  the store alone, and several services pin each other's golden masters, so no release order fills
  it. `platform.GoModuleZip` (`internal/platform/go_module_zip.go`) packs a module as `internal/publish` of qits-release-service does, and only one
  that hashes to the consumers' `go.sum` is sent: change the two together. **The modules carry the
  domain of the SOURCES, not this platform's** (qits-4823): `platform.SourceNames` (`internal/platform/source_names.go`) holds what the sources call
  the platform, read from their files, and is the one list of the services told it, for the deployer's
  rows and the seed stack alike. It states nothing on the sources' own domain. A further such name
  goes there. Last come the `@qits` npm
  versions the train's `package-lock.json` files pin (qits-4824, `(*seedPhases).npmStoreSeed`), out of
  `qits-npm-seed`: only a tarball with the integrity of every lock is sent, and under the dist-tag
  `bootstrap`, because the store never moves `latest` back. `platform.NpmNodeImage` is an exact version
  because Node and npm decide those bytes. Then the
  image pushes, through docker's token dance with the pair, and the daemon binary on its PUT.
  **`(*Boot).PublishAuthorization` never answers an empty credential**: no idp, no recorded bootstrap secret, or a
  refused commission fails the phase (an error); with the machine gate OFF the credential is still
  commissioned and presented — the store ignores it, and no branch of this program knows how to
  publish bare. **The lifetime is this program's to keep and nothing else's**: the
  `publish-credential-release` phase (`internal/phases/pipeline_publishes.go`) hands it back the moment the daemon binary is up — the last
  publish of the boot — and `(*Boot).RunPhases` hands it back in a `defer` as well, because a
  publish that FAILED ends the run before that phase and is exactly when one would be left standing.
  READS at the store are gated too and carry the run's OWN machine token instead, because they go
  on long after the publishing credential is gone; `health` is the one call that stays bare, since
  every wait polls it before any idp exists.
- **`QITS_ENVIRONMENT` is a statement of tier membership, and a platform service is handed none.**
  The deployer records a resource row per application under that environment, `orElse(null)`, and
  looks a platform-target service's rows up by the null key. Tell a platform service it has a tier
  and its rows land under one: its own first self-deploy finds nothing, reconciles instead, and
  rotates the database passwords this bootstrap issued, mid-boot. The line is a
  `${TIER_ENV_<APP>}` fragment that renders empty for the platform plane — never spelled by hand.
- **`QITS_DOMAIN` IS STATED ONCE AND NEVER FANNED OUT — and it has TWO WRITERS.** The seed stack
  states it to **every seed service** the bootstrap starts (all but the upstream postgres image,
  which is no qits application); **qits-deployments** reads it into
  `qits.deployments.platform-domain` and writes it into every container it deploys thereafter,
  beside `QITS_ENVIRONMENT`. Both halves are needed because on the seed stack qits-deployments is
  not the deployer, this program is — and the failure is silent, not loud: `qits.edge.domain`
  defaults to `localhost`, so a seed edge told nothing reads every name one tier out. The deployer
  is the only application whose SETTINGS name the variable, because nothing propagates to the
  propagator. Every service derives its own browser names, origins, allow-lists, cookie domain and
  passkey rp id from it. **Never add a
  composed hostname to a generated file again**, whatever it is for. Eight keys used to be there —
  the edge's `QITS_EDGE_SESSIONS_CANONICAL_ORIGIN` and `_BROWSER_HOSTS`, the idp's
  `QITS_IDP_BROWSER_SSO_CANONICAL_ORIGIN`, `_BROWSER_HOSTS` and `_COOKIE_DOMAIN`, its
  `QITS_IDP_WEBAUTHN_RP_ID` and `_ORIGINS`, and `QITS_EDGE_ACME_DOMAIN` — every one the same
  stated domain read a different way, and each free to go stale alone. Two did: the edge's
  return-host list and the idp's drifted apart and sign-in broke on the live platform. Like the
  tier line it is a fragment (`${SEED_DOMAIN}` from `platform.DomainTokens`, `internal/platform/domain_tokens.go`), and a settings row
  (`platform.DeploymentSettingsOf`) for the deployer. The domain is REQUIRED — `config.BootstrapConfig.RequiredDomain()`
  (`internal/config/addresses.go`) is the one place it
  stops being optional (it answers an error rather than an empty domain), and a boot without it is refused up front — so the fragments are always
  filled and nothing here has a no-domain branch. What still spells a browser name is the CLOSING
  REPORT — `PublicOrigin`, `IdpOrigin`, `EnvAuthority`, `ProjectAuthority`, `WebauthnRpID`,
  `BrowserSsoCookieDomain` on `config.BootstrapConfig` — and that is the whole of what those accessors are
  for now. Telling a person where to go is not configuring a service.
- **A source this program cannot trust stops the boot.** It decides which sha the whole platform is
  built from, so a wrapper path that is not a checkout and a refresh that will not fast-forward are
  both failures, not log lines. What is ABSENT is a different question and has a different answer:
  a missing wrapper is cloned from the org by the `wrapper` phase (`(*seedPhases).wrapper`,
  `internal/phases/seed_preflight.go`), and a missing component checkout
  is cloned by `sources` (`(*seedPhases).sources`). An EMPTY directory counts as absent — git leaves one at every gitlink of
  a wrapper cloned without its submodules, and it hides no local work — while a directory with
  anything in it still stops the boot.
  **The org fallback is now allowed only where it hides nothing**, and `seedLocalSourceRefusal`
  (`internal/phases/seed_preflight.go`)
  is where that line is drawn. A repository the wrapper DECLARES whose directory holds no checkout,
  in a wrapper whose other submodules ARE checked out, stops the boot and names
  `git submodule update --init <path>`: that is a half-initialised checkout, and cloning the org's
  last push instead would build last week's platform and say so in one line among thousands. A
  wrapper with NO submodule checked out is the cold start, and every repository of it comes from the
  org in silence, as it must.
- **A cold start is a supported start, and the wrapper is not special.** A bare box has
  no wrapper checkout and no platform git host to clone one from, so the wrapper comes from the org
  like any other repository, into the working directory. Its submodules are deliberately NOT
  initialised: `sources` clones every platform repository from the org anyway, so
  `--recurse-submodules` there would clone the platform twice and put tens of minutes in front of
  the first phase. The launcher mounts **only paths that already exist** for the same family of
  reason — docker creates a missing bind source as root, and the run is a plain uid — so an absent
  wrapper is not mounted and is cloned inside the working directory, which is.
- **Failure stops the boot** (exit 2). A seed deployment that does not land is one (qits-4849):
  every phase after it needs the service. Only the redeployments after the train (`bumps-on`,
  `cleanup-on`) warn (`pc.Warn` on the `engine.PhaseContext`, exit 1), because the platform is up by then.
- **What a service must not do by itself during the train is held back by a deployment setting**
  (`pipelineHeldBack`, `internal/phases/pipeline_settings.go`): `deployment-settings` writes it before the service is first deployed,
  and a phase after the train opens it, redeploys the service and deletes the row last. The value
  must be one no person writes, or a rerun takes a person's own setting for this program's.
- **Secrets never reach the screen or the log.** Put them through `(*proc.Cmd).Mask`. The browser view
  shows the same lines the screen does, so that one rule covers it too.
- **The displays are fed, never asked.** A new display implements `ui.Ui` (`engine.Ui`) and is added to the
  `ui.CompositeUi` in `ui.Create` (`internal/ui/factory.go`); the engine knows nothing about how many there are. A display that
  panics must not end the boot — the composite swallows a watcher's failure on purpose.
- **The platform's own account of itself is a SECOND stream, never mixed into the first.**
  `ui.EventFeed` (`internal/ui/eventfeed.go`) polls qits-events through the edge on its own goroutine for the whole run and
  feeds `Ui.Event`, which the live display puts in a column of its own, the plain one marks
  `  ev| `, and the browser view puts beside the step output. Two reasons it is a poll and not the
  bus's socket: a subscriber is a durable consumer with a name, and this run is a spectator that
  comes and goes; and the service is one the boot DEPLOYS and redeploys, so there is nothing to
  stay connected to. Its rules are `deployLogStream`'s courtesy rule taken further — a read that does
  not answer says nothing and changes nothing, arriving and going away are both silent, and the
  feed starts at the HEAD of the log because a reseeded platform's history is not this run's.
  It must never be given a way to fail or slow a phase.
- go.mod requires only qits-integrations-golib, `gopkg.in/yaml.v3`, `golang.org/x/term` and
  `github.com/jackc/pgx/v5`, plus the providers' golden-masters modules, which only the tests import.
  Prefer the standard library. A new `qits.wohlben.eu` module the binary needs must also be cloned by
  `docker/cold-build.sh` (see "Build forms").
- **New ids are UUIDv7**: mint them with `ids.New()` of `qits.wohlben.eu/qits-integrations-golib/ids`;
  a SQL backfill that mints ids uses `uuidv7()`. Random values only for secrets, nonces or kept
  prefixes, from `crypto/rand` (qits-2910). Java marked those `@RandomUuid` and a rule checked the
  marker; Go has neither, so the rule is held by review alone.

## Build forms

    ./bootstrap.sh [mode] [flags]                     builds the CLI in Docker (the `launcher` stage)
                                                      and starts the launcher on the host
    docker/Dockerfile.bootstrap                       three stages: `build` (cold-build.sh),
                                                      `launcher` (scratch, the binary alone, for
                                                      bootstrap.sh), `payload` (alpine:3.22 with
                                                      docker-cli, buildx, compose, git and tzdata)
    docker/cold-build.sh                              the static binary, target/qits-bootstrap,
                                                      without the platform's registry
    go build -o target/qits-bootstrap ./cmd/qits-bootstrap
                                                      the same, with the platform's Go registry at hand
    go vet ./... && gotestsum -- ./...                the tests (go test ./... works too)
    go run ./cmd/qits-bootstrap unwrap --dry-run      the working loop

**One binary, static, for both halves.** `CGO_ENABLED=0`, so the same file runs in the scratch
`launcher` stage, on the host and in the alpine payload. That is not only convenience: every address
this CLI dials is a wire alias on `qits-net` or `qits-private`, and a binary linked statically
against glibc resolves no names — glibc reaches the name services through `dlopen` — so a cgo build
of the binary must never come back. Go's own resolver needs neither. (The reason is the Java CLI's
old note on a static musl native payload, and it still holds.) Only the contract tests use cgo, and
the binary never imports them.

- **The payload image's tag is its content** (`host.PayloadReference`/`host.PayloadTag`, `internal/host/payload.go`): the
  hash covers `go.mod`, `go.sum`, `docker/cold-build.sh`, `cmd/` and `internal/` whole, which is what
  `Dockerfile.bootstrap`'s `build` stage copies. Keep the two lists in lockstep. A test-only edit is
  still a new image.
- **The payload image and `bootstrap.sh` need nothing of the platform** (qits-4814).
  go.mod requires `qits.wohlben.eu/qits-integrations-golib`, which only the platform's own Go
  registry serves. `docker/cold-build.sh` clones the library from GitHub (or `QITS_ORG_URL`) at the
  release tag go.mod pins (`v0.20261224.40016` is the tag `2026.1224.40016`), builds a temporary
  copy of this module with a `replace` onto that clone, and takes every third-party module from
  `GOPROXY` (proxy.golang.org by default). The checkout's go.mod and go.sum are never edited. No other
  platform module is needed: the golden masters are test-only. A new `qits.wohlben.eu` module
  outside the tests needs a clone in the script — the release step "build without the platform
  registry" (`.config/qits/release-steps.yml`, Java's `ColdBuildTest`) fails when the cold build
  fetched any `qits.wohlben.eu` module — and its repository must build from public addresses alone.
- **The release publishes no binary and no image.** `.config/qits/release.yml` is the `go-library`
  archetype with no artifact: a person runs the CLI from a clone of main through `bootstrap.sh`. The
  release publishes the changelog and the consumer pacts, as
  `eu.wohlben.qits:qits-bootstrap-gocli-pacts-<provider>`. Keep it that way: the repository is
  catalogued `CLI` (`.config/qits/repository.yml`), and qits-maintenance counts the newest release
  of a CLI whose releases carry only contracts as the version in use (qits-4840) — publish anything
  else, or catalogue it as a library, and the providers silently stop verifying its pacts.

## Tests

`go vet ./...` and `go test ./...` must be green on a clone, with **no docker**. What is tested is what can be:
the engine (ordering, failure, warnings, skips, timing), the process runner (streaming, bounded
memory, exit codes, timeouts, masking), the configuration mapping from `.env` names, the plan's
shape and order (`internal/phases/bootstrap_plan_test.go` against the goldens in
`internal/phases/testdata/plan-*.golden`, which are the Java plan's less the two pushes of the
repositories retired with it), the stack-file generation and the deployer settings, the stack and service argv, the
seed-Dockerfile rewrite, the recorded
state file, the plain renderer's output, and **the launcher's `docker run` argv** (`TestTheWholeCommand`,
`internal/host/containerrun_test.go`) — asserted whole,
because a flag dropped there is a bootstrap that gets further than it should before it breaks.

The release's gate is go-library's `build and test` — `go vet` and gotestsum over every package,
with CGO on, which the consumer pacts need — and the two steps of `.config/qits/release-steps.yml`
below.

The event feed is tested the same way the ci relay is: the pure parts here (one event to one line,
the column arithmetic, the watermark and the ids that stop a row arriving twice) and the rest on a
real bootstrap. **What only a real bootstrap proves** is that the edge routes `/events/api/events`
to a bus that answers this run unauthenticated, that the head-then-forward pair reads a live log the
way the query API's cursor is documented to, and that the column keeps up across the bus's own
redeployment.

**Every REST call to a qits service is a row in `internal/contracts/cases_test.go`**
(qits-1149; Java's `BootstrapContract`): the request, the provider state, the status and the JSON paths the code reads. A row
whose provider's golden masters (a test-only require in go.mod, read by golib's `contracts`) record its state WITH THE SAME
REQUEST — method, path, query and body, a pact matches a body exactly — is written into
`pacts/qits-bootstrap-gocli_<provider>.json` by `TestOwnPacts`, which `release.yml`'s `contracts:` publishes under
the consumer `qits-bootstrap-gocli`; any other
row is skipped, naming the state it needs and how the recorded request differs. A new call without
its row fails `internal/contracts/callguard_test.go` (Java's `BootstrapCallGuardTest`):
`TestEveryRequestAnAPITypeMakesHasARow` runs every exported method of the `internal/api` types and
`api.TokenClient` against a recording server, and `TestEveryDirectCallSiteIsNamed` reads the code for
direct `net/http` calls; health probes and the rest are named exclusions there.
`QITS_GOLDEN_UPDATE=true go test ./internal/contracts/` rewrites the pact files
after a deliberate change. The pact mock server is pact-go v2's, so this package needs
`CGO_ENABLED=1` and libpact_ffi on the library path (pact-go's `install` puts it there); only this
test package imports pact-go, never the binary.

**`TestSeedSiblings` reads the siblings' real files** (qits-4728; Java's `SeedSiblingsTest`). The tests above read copies under
`testdata/`, so a file that moves in its own repository breaks the next bootstrap and none
of them. This one hands the real files to the phases' own code, one subtest per seed, and a failure
names the seed, the repository and the file. It needs a wrapper checkout with its submodules and
their tags, and is skipped without one. The cases are split by package — those that need only the
model, the estate and `internal/platform` in `internal/platform/seed_siblings_test.go`, those that
call the seed phases (and the pipeline phases' `storeImages`) in `internal/phases/seed_siblings_test.go`:

    QITS_SEED_SIBLINGS=<wrapper checkout> go test ./internal/platform/ ./internal/phases/ -run '^TestSeedSiblings' -count=1 -v

`.config/qits/release-steps.yml` ("check the seeds' sibling files") runs it in this repository's release gate on every sibling's main,
cloned from the node's git mirror, in both packages.
It fails for a repository the wrapper no longer declares, for an application that is not the one its
`deployments.yml` declares (qits-4789), and for a seed stack block without what the service's own
files ask for: databases, idp client, binds, volumes, tier (qits-4784, qits-4785). It fails for a
platform Go module version that a `go.mod` or `go.sum` names and no release provides (qits-4819):
the repair is in the repository that pins it. It fails for a platform image version that a
Dockerfile, compose file or `.config/qits` file of the train's repositories pins and this boot does
not push (qits-4828): correct the pin, or teach the seed the image (`phases.SeedPinnedImages`,
`internal/phases/seed_workspace_images.go`).
It fails when the `go.mod` files disagree on the prefix of the platform's modules, and when a
deployable reads a setting for that prefix that `platform.SourceNames` does not give it (qits-4823).
When a seed reads
a new file of a sibling, put the reading in a plain function and add a case that calls it.

It also fails for an `@qits` npm version that a `package-lock.json` of the train pins and no release
provides, and for one that `platform.NpmPackagesScript`, run there with the machine's node and pnpm,
builds with another sha512 than the lock names (qits-4824). Other bytes from an unchanged tag mean
the tools moved: a train release of that library before its consumer is the way out then.

The phases that shell docker are deliberately not unit-tested — a fake docker daemon would prove
that the fake works. **A real bootstrap is their test**, and it is the gate a change to them has to
pass. `unwrap` then `bootstrap` on a machine whose volumes stayed is the cheap form of it: the
registry blobs and the databases survive, so the seed images rebuild from docker's layer cache and
the deployables are pulled rather than rebuilt.

## Gotchas

- **`api.HTTP` builds a fresh client per request, and pooling must not come back**
  (`internal/api/http.go`, `DisableKeepAlives`). A pooled
  connection is a cached answer to "who is this name", and every peer on qits-net is a container
  this run restarts or replaces. Measured: a poll that connected during qits-platform-idp's
  crash-restart landed on a wrong peer, the shared client reused that connection, and the wait
  read ninety seconds of 404 from a service that was healthy the whole time.

- This program repaints the screen, so nothing else may write to the terminal while the live
  display holds it. Anything worth saying goes through the display or the run log (`proc.RunLog`).
- The live display's frame arithmetic breaks on wrapped lines, so every line is cut to the terminal width
  and subprocess ANSI escapes are stripped (`proc.Clean`, `internal/proc/ansi.go`). **The lower region is two columns, so the
  cut is now PER COLUMN** (`ui.Row`, `internal/ui/tui.go`): each side is cut to its own width and the left one is padded to a fixed
  split, because cutting the joined pair would cut the event column away rather than the overlong
  build line that caused it, and an unpadded left column would move the divider every frame. Under
  100 columns the split is not made at all — `ui.EventColumn` answers 0 and the event pane is
  dropped, which is the only honest thing to do with forty characters.
- The output of a command is read on its own goroutine (`docker.Stream`). Without that, the timeout is not a deadline: a
  command that prints nothing is waited on inside a read, where no clock is looking.
- **The browser view's port is bound before the boot starts, so a port in use ends the run** with
  the listen error (`ui.Create` → `web.Listen`). `QITS_WEB_PORT` moves it, `QITS_WEB=0` stops it binding
  at all. Two runs at once need one of the two.
- The browser view's page is a Go string constant (`web.HTML`, `internal/web/page.go`), not a file read at runtime. A constant is in the
  binary by construction; a file can be right in the source tree under the tests and missing in
  the binary people run. Keep it that way. `web_test.go` holds the bytes to `testdata/page.html`,
  the Java page.
- The SSE stream is drained by each connection's own ticker (every 250 ms, `internal/web/routes.go`), never written from the boot goroutine: a
  response belongs to the handler that serves it. `(*ui.StateUi).Close` waits up to 600 ms (6 × 100 ms) while
  someone is connected so the last frames leave before the process does.
