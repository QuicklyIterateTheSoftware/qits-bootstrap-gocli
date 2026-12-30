# qits-bootstrap-gocli

Brings the qits platform up on your workstation's docker daemon, **through the platform's own
pipeline**, and tells you what it is doing while it does it, and takes it off the machine again.

It is the Go port of qits-bootstrap-cli (qits-4295), the Java CLI it replaced: the same phases, in
the same order, with the same texts, argv and file formats. Only the language changed. The Java CLI
is retired and archived, and this is the only implementation. The operational knowledge — what each
phase does and why, the incidents behind the ordering, how to debug a bootstrap that stops — is in
[CLAUDE.md](CLAUDE.md).

## No real bootstrap has run with it

**This CLI has never brought a platform up.** It replaced the Java CLI without a trial run: the
owner ruled on 2026-12-24 (qits-5099) that there is no trial server, and that tests and reading must
do. What stands behind it instead: the Go plan lists the Java plan's phases in the same order (the
goldens were made by the Java classes, less the two pushes of the repositories retired with it),
every REST call is a contract case against the providers'
recordings, the stack file is the Java one byte for byte, and two line-by-line reviews and a
phase-by-phase walk-through of unwrap, bootstrap and a cold start are on qits-4295. What only a
real run proves (images that build, services that accept each other's tokens, DNS, Let's Encrypt)
has not been proved. Expect the first real bootstrap to stop somewhere, and fix it here.
[KNOWN-GAPS.md](KNOWN-GAPS.md) lists what the reviews and the walk-through found and left open.
Parts of it did run for real, in a virtual machine: see "What was tried for real, and what was not" below.

## Running it

On any machine with Docker and git, and with nothing of the platform:

    git clone https://github.com/QuicklyIterateTheSoftware/qits-bootstrap-gocli.git
    ./qits-bootstrap-gocli/bootstrap.sh                     # bootstrap
    ./qits-bootstrap-gocli/bootstrap.sh unwrap --dry-run    # any mode or flag

Run it from the directory that holds `.env`: the clones, the log and, on a bare machine, the wrapper
land there. In a wrapper checkout the script is
`components/qits-bootstrap/qits-bootstrap-gocli/bootstrap.sh`.

    qits-bootstrap bootstrap  # bring the platform up (the default when no mode is given)
    qits-bootstrap unwrap     # take it off this machine again; the volumes stay

`bootstrap.sh` builds the CLI in a container (the `launcher` stage of `docker/Dockerfile.bootstrap`),
takes the static binary out of that build into `target/launcher`, and starts it on the host. The
launcher then runs the phases in the payload image, the same Dockerfile's last stage, which the CLI
addresses by the digest of its content (`internal/host/payload.go`). An unchanged checkout builds
from Docker's cache.

**That build reaches public addresses only** (qits-4814). go.mod requires
`qits.wohlben.eu/qits-integrations-golib`, which only the platform's own Go registry serves, and that
registry is private, or gone when the platform is. So `docker/cold-build.sh` clones the library from
GitHub at the release tag go.mod pins (Go `v0.20261224.40016` is the tag `2026.1224.40016`), builds a
temporary copy of this module with a `replace` onto that clone, and takes every third-party module
from `proxy.golang.org`. No other platform module is needed: the golden masters go.mod requires are
test-only, and the build never fetches them. The output is `target/qits-bootstrap`, static
(`CGO_ENABLED=0`). With `QITS_ORG_URL` set to another org, in the environment or in `.env`, both
`bootstrap.sh` and the launcher's payload build pass it as a build argument, and the library is
cloned from that org instead.

With the platform's Go registry at hand (a workspace, an agent container), the plain toolchain works
too:

    go build -o target/qits-bootstrap ./cmd/qits-bootstrap
    ./target/qits-bootstrap unwrap --dry-run

## The first account

The closing report ends with one command, to run on your own computer:

    ssh -t -D 1080 <user>@<server> 'docker exec $(docker ps -q -f label=com.docker.swarm.service.name=prod-qits-idp-goservice | head -n1) /work/qits-idp-goservice connect-device && sleep 1h'

(`prod` is `QITS_ENV_NAME`. `<user>` is a user of the server who is allowed to use docker, such as `root`.) It prints a link of the idp that connects one device to the private network
and then makes an account, an admin. It is also the way back for whoever lost every device; the README of
qits-idp-goservice describes it. The bootstrap makes no token itself, so none is left in a file or a log
(qits-5482).

## When `.qits-bootstrap.env` is lost

The bootstrap records the passwords and secrets it makes in `.qits-bootstrap.env`, at the root of the
wrapper. Git ignores the file, so a new clone of the wrapper, or another `QITS_WRAPPER_DIR`, does not
have it. The volumes outlive it (`unwrap` keeps both), and the databases in them accept only the old
passwords.

So `bootstrap` refuses to start (exit 2, nothing built or changed) when the volume
`qits-oci-postgresql-private-data` exists, the file has no `PG_SUPERUSER_PASSWORD` line and
`QITS_PG_SUPERUSER_PASSWORD` is not given. There are three ways out:

1. **Bring the file back** to the path that the refusal names, or set `QITS_WRAPPER_DIR` to the
   wrapper that has it.
2. **Give the old values**, in the environment or in `.env`: `QITS_PG_SUPERUSER_PASSWORD` and
   `QITS_IDP_CLIENT_<ENV>_QITS_BOOTSTRAP_SECRET` (`PROD` for an environment called `prod`).
   `docker-compose.qits.yml` beside the state file may still hold them, as `POSTGRES_PASSWORD` and
   `QITS_IDP_SEED_CLIENT_SECRET`; a rerun leaves deployed services out of that file, so it is not
   certain. If this host already had a node in nodes-control, also add the line
   `LOCALHOST_NODE_ID=<its id>` to the state file. Without it `node-localhost` takes the node for
   somebody else's and skips, and `node-agent` stops the run, as this host then cannot join
   nodes-control.
3. **Start over**: `unwrap --with-data-volumes`, then `bootstrap`. **This deletes the platform's
   data.**

The run says the same later when it finds out only then: `seed-postgres` stops at once when postgres
refuses the password, and `idp-bootstrap-client` stops when the idp already has the bootstrap's client
and no secret for it is known. The release sealing key needs nothing from you: `deployment-settings`
reads it back from the deployer's settings.

## Two coordinates, one seam

A repository on this platform has **two** identifiers and only one of them is public.

- The **storage id** is qits-githost's key, and it is a minted **UUID** — opaque, with nothing in it
  that anyone above the seam says. `/git/<storage id>` is the address of the store, and the deployed
  git host serves that scheme to qits-projects' own service client and to nobody else —
  `qits.githost.storage-client` names the client and the guard demands its self-role
  (`clients/<id>`, which qits-idp stamps into that client's bearers and no other's). A caller
  holding a storage url is a defect, not a shortcut.
- The **public identity** is `(projectId, repoName)`. `/git/<projectId>/<repo>.git` is the one clone
  and push url there is — for CI, the daemons, a deploy push and a person alike — and the git
  host's own repository registry is its only authority (epic qits-3368; it used to be qits-projects'
  alias table, copied to the git host). A clone url serves once the repository is adopted into that
  registry. The first segment may be the project's **slug**, which is the public spelling the
  closing report prints (`/git/qits/qits-release-service.git`); the bootstrap uses the slug too.

**This program creates the bares, so it mints the ids — and it registers each pair before it pushes
to it.** The git host's registry answers from the seed on, and qits-projects is a seed service, so
the `qits` project exists minutes before the first push rather than fourteen deploy phases later.
Three consequences, and each is a phase boundary:

1. **`qits-project` comes before the first bare.** It finds the `qits` project in qits-projects, or
   creates it there when there is none (qits-3398: the Go service has no startup self-seed).
2. **`git-repos` does three acts per repository and does them in one order.** Mint the UUID, `PUT
   /git/<uuid>`, then register the pair through
   `POST /githost/api/projects/{projectSlug}/repositories/adopt` with `{repositoryId, name}` — which
   is idempotent on the storage id, so a rerun costs one request per repository. It sends no backup
   url: the git host refuses an absolute one while it holds no wrapper row with a backup url
   (`400 backup-url-refused`), which is a fresh seed, and its wrapper reconcile derives the target
   from `../<name>.git` later. Before creating, a name is resolved by the project's slug at
   `GET /githost/api/projects/{projectSlug}/repositories/{name}`; one that resolves is not created
   again. Only a 404 `no-such-repository` means it is not there; any other answer stops the phase.
   The pairing is written to `.qits-bootstrap.env` *before* the bare is made and read back by
   `recorded-state`: a UUID has nothing to re-derive it from, so a run that lost it would address
   bares it never created.
3. **Every push of the run is name-addressed.** The lifecycle PUT is the only thing this program
   ever addresses by id. Name-addressed pushes are what put `projectId` and `repoName` on the push's
   event, which is what gives every later build its project and a sibling submodule url that
   resolves.

**The guard is staged, and the staging is the placement of one key.** The seed git host does not
carry `qits.githost.storage-client` at all — it cannot, because this program creates every
repository on it over the storage scheme, and the credential those PUTs present is the BOOTSTRAP's
while the guard demands one other client's self-role. Seeding qits-projects did not change that and
could not. The key is the deployed git host's own default, so the platform this run leaves behind
is guarded and the run itself is not locked out of its own first phase. A rerun meets the guard at
`git-repos` and asks the git host what each name resolves to before it asks the store for anything.

**The seed qits-projects is the Go service** (qits-3398). It has no startup self-seed and no
wrapper reconcile, so the switches that held the Java service's back for the seed window
(`QITS_STARTUP_SEED_ENABLED`, `QITS_STARTUP_SEED_RECONCILE_REPOSITORIES`) are gone with it. Its
events carry no name prefix: the seed stack and the deployment settings both say so
(`QITS_EVENTSTREAM_NAME_PREFIX`).

## nodes-control and its agent come first

Every service is made by nodes-control, whose agent on the host talks to Docker (qits-5767). So the
bootstrap installs both before the first deployment. After `seed-names` it runs:

| Phase | What it does |
|---|---|
| `nodes-control` | records nodes-control's idp client and databases at the deployer, starts it by hand |
| `node-localhost` | declares this host as a node at nodes-control (`POST /nodes/api/nodes`) |
| `node-agent` | installs the agent of the same build on this host and waits until it manages the swarm |
| `nodes-takeover` | nodes-control takes over itself, postgres and the deployer, as they run. No task restarts |
| `seed-deploy-*` | as before, `nodes-control` first |
| `network-share`, `network-use` | the agent shares `qits-private`, and this host uses that share: see below |
| `device-entrance` | people's devices come in through this host |
| `seed-deploy-artifacts-goservice`, `registry-reached` | the registry leaves this host's 443, and this host reaches it in `qits-private` |
| `node-agent-home` | joins the agent at `https://nodes.<domain>` and removes the temporary way |
| `node-mirror`, `node-allotments` | switches this node's mirror to `agent` and sets default memory allotments for release, deployments and workspaces |
| `placement-nodes` | sets `qits-release` placement nodes to this node when empty, before the train |
| `nodes-homes` | near the end: every service is nodes-control's, and none has a second copy |

**The temporary way.** `nodes.<domain>` is answered inside the private network, and the host is not in
it yet. Until `node-agent-home` the host reaches nodes-control through the container
`qits-bootstrap-node-agent` (127.0.0.1:18091) and one marked line in `/etc/hosts`. A run that stopped
leaves both, because the agent needs them; the next run removes them. `unwrap` does too.

**This host's way into `qits-private`** (qits-5772). The services answer at their addresses in that Docker
network, which the host has no route to. The agent shares the network (port 443, and names from qits-dns),
and the host uses its own share: a trial of ten minutes first, which the bootstrap confirms once it has
passed. A trial that nobody confirms ends by itself, so a run that stops there leaves nothing behind. The
names come from the zone, as for everybody. The seed deploys write them until the train has deployed
qits-egress: `nodes.<domain>` with the first one, `registry.qits.<domain>` with the registry's. Before that
the registry's name has this host's public address. There is no `node.<domain>`.

- What an admin set stays: more ports, another DNS, a share of another network (the run stops and says so).
- `device-entrance` opens the entrance once and writes this node's id as `DEVICE_ENTRANCE_OPENED` into the state
  file, so an admin may close or move it. After `unwrap` and a new `bootstrap` the host has new keys, and
  nodes-control switches the entrance off by itself: then the phase opens it again, and **every device needs a
  new config**. Without a public address it warns and goes on. Devices call a UDP port, which a
  firewall in front of the host has to let in: `qits devices entrance show`.
- Look at `qits nodes shares list` and, on the host, `sudo nodes-agent status`. After `nodes-agent use off` rerun
  the whole bootstrap, not `network-use` alone: `node-agent` first brings the agent back to nodes-control.
- **A platform bootstrapped before** has the old VPN (`qits-network-access`, `qits-gateway`, `qits-node-tunnel`).
  A rerun leaves it alone, and does nothing of the above while the VPN brings the host to the registry. A host
  that uses its own share already, or tries it, goes on with that.
  qits-4989 removes it. `unwrap` takes the program off a host that a bootstrap joined.

**`unwrap` and the agent.** The agent makes every service again that disappears, so `unwrap` takes it off
first. On a machine that has one, give `unwrap` the `QITS_DOMAIN` of the bootstrap: it removes only an
agent that joined `https://nodes.<domain>`. It stops, before it removes any service, when it cannot look for
the agent, when the agent is another platform's, and when the agent does not go. The message says what
to do. A machine without an agent needs no domain.

**A step that waits** says what it waits for and what is still missing. It gives up after 10 minutes,
or after `QITS_EDGE_READY_TIMEOUT` when that is shorter, and says what to look at. Then start the bootstrap again: each
of these phases asks what is there before it changes anything. On a finished platform none of them
restarts a service.

**A first deployment** asks nodes-control before it removes the hand-started copy. `QUEUED` with
`[waiting for nodes-control …]` is a wait, and the copy runs on. `FAILED` with `nodes-control would not
take the successor of …` needs its cause mended first, and the copy runs on too.

**When the deployer restarted after the copy of qits-idp was gone and before it requested the new
service**, it cannot go on by itself. The failed phase says that neither is there; the next run starts
the copy again (`seed-idp`) and repeats the deployment. By hand: first check that
`<env>-qits-idp-goservice` is not there, then start `qits_<env>-qits-idp-goservice` as the stack file has
it, with the same labels and volumes and without `qits.nodes.id`.

**A machine set up again over its kept volumes.** nodes-control's database still wants the services of
before, and the agent would start them. So `node-agent` removes, before the join, each entry whose id
no Docker service carries as the label `qits.nodes.id`. The volumes stay, and the deployments of the
run make the services again. The deployer's list (`service-homes`) outlives the services too and still
says `nodes`, so `nodes-takeover` and `nodes-homes` believe it only for a service that has the label. If the database was restored from a backup, look at the shared networks
afterwards (`qits nodes shares list`): one that was switched on after the backup has to be switched on again.

**Names are the deployer's.** A first deployment refuses a database of another name than it derives from
`deployments.yml`, and starts on empty data when a volume has another name. The release check compares every
hand-started service with its real file (`internal/phases/seed_first_deployment_test.go`). The first releases
with nodes-control called its database `nodes_control`: `seed-postgres` renames it to `qits_nodes_control` with its
data and password, and the phase `nodes-control` tells a running nodes-control. When both databases are
there, the run stops, because only a person can say which one counts.

**The projects' own files** (qits-5916). The git host makes a new wrapper from a template, whose
`project.yml` says that service names carry the environment. nodes-control would then answer only at
`<env>.nodes.<domain>` after its first deployment, and nothing could be deployed any more. So
`project-files` sets `supports_environments` and adds the missing name sources in the wrappers of `qits`
and `nodes`, from the real `project.yml` of qits-qits and nodes-nodes, and waits until qits-deployments
knows it. Everything else in the file stays, on a kept volume too. The desk settings of the real
qits-qits are not taken over: a new platform would start working through a backlog by itself. No boot
makes the project `public`. A platform whose nodes-control was already deployed under the wrong name is not
mended by a rerun: `unwrap` it, keep the volumes, and bootstrap again.

**The deployer still has the Docker socket**, in the seed stack, because it reads and pulls through
Docker until qits-5768. That ticket takes it away.

**The sources** of nodes-control are not in the wrapper: they are of the projects `nodes` and `public`.
`sources` clones `nodes-control-goservice`, `public-ingress-golib` and the wrapper `nodes-nodes` from
GitHub, without a login, and stops when one cannot be read. A checkout in the wrapper's `services/` is
taken instead. `order --wrapper` reads the wrapper only and does not show nodes-control.

**What was tried for real, and what was not** (2026-12-30, qits-5767). In a virtual machine with a
real Docker, nodes-control, agent and deployer: the join through the temporary way and then at the real
address, the takeover of nodes-control, Postgres and the deployer without two writers, the first
deployment of nodes-control and later versions through it, a second run that restarts nothing, a machine
set up again over kept volumes, and `unwrap`. The trial found three severe faults, which are mended
(qits-5899, qits-5902, qits-5916). **Not tried:** a whole installation on an empty machine, with the seed
stack, the image builds, the full set of services, real certificates and DNS, the rights at the real
qits-idp, and a first release; and a real bootstrap that is broken off in the middle and started again.
That is qits-5950.

## How it differs from the shell port

`qits-local-up.sh` was a POSIX shell script run as a throwaway `docker:cli` container with the
docker socket and the wrapper mounted. It is in the wrapper repository's git history. The Java CLI
replaced it, and this Go CLI replaced the Java one with the same list of differences.

Same phases, same order, same idempotence, and the same network position: this CLI is a container
on `qits-net` too, so it reaches the platform at the same wire aliases the script did. One
deliberate difference is left, and it is the one the socket coming back did not undo:

- **No `/out` mount and no worktree gitdir contortions.** The wrapper's checkouts are read where
  they are, and the stack file and `.qits-bootstrap.env` are written back beside them. That holds
  because nearly every path this program puts on a docker command line is read by the CLIENT —
  `docker cp` reads the source here, and `docker stack deploy -c` is parsed here. The image builds
  are the one exception, and they pay for it: they go through a buildctl CONTAINER, whose `-v`
  paths the host daemon resolves, so their scratch directories sit under `QITS_SRC` — a path the
  launcher mounts at its own name.

The two addressing differences the Java CLI listed here — ci and the deployer dialled at the edge,
and an idp reached only through a throwaway container — are gone: the edges are retired
(qits-3261) and every service serves its own name.

Five additions:

- **The container is the program's own doing.** The script was started as a `docker:cli` container
  by the shim around it; this binary is started on the host and puts itself inside an image it
  builds. Nothing outside has to know the mounts, the socket group or the marker, so there is one
  place where the run's shape is decided and it is under test.
- A platform service is only counted live when its container is not `unhealthy`. The shell port's
  docker-based check once counted a `running/unhealthy` idp as live, and the rollback that followed
  looked like a success.
- **A source that cannot be trusted stops the boot.** The script, and the Java CLI until
  2026-08-08, answered a wrapper path that was not a checkout by cloning from GitHub instead, and a
  refresh that would not fast-forward by building what was already on disk. Both produced a
  working-looking run of the wrong commit. Now: an ABSENT directory still falls back to the org URL
  — not every repository in the model has to be a submodule of this wrapper — and so does an EMPTY
  one, which is what git leaves at a gitlink whose submodule was never checked out. A directory that
  holds something and is not a checkout, or a refresh that fails, ends the run and names the fix.
- **The platform host gets its own way into the private network** (qits-2830, qits-5772). The script never
  had to: the byte plane was public then. Since the registry moved behind the private network, every
  host pull after the registry's seed deploy needs a route there, which nodes-control's agent makes
  (see above).
- **A machine with nothing on it is enough.** The script had to be run from a wrapper checkout, and
  so did the Java CLI at first: no checkout was "no wrapper directory at …" and a stopped boot. A
  cold machine cannot have one — the git host that would serve it is what the bootstrap creates —
  so the `wrapper` phase clones qits-qits from the org into the working directory and the run
  carries on with it. Without its submodules, on purpose: `sources` clones each repository from the
  org anyway. A cold start ends with a platform and with a checkout to rerun from.

## How it is tested

    go vet ./...
    go test ./...

The tests sit beside the code in `internal/`. Two families reach past this repository:

- **The consumer pacts** (`internal/contracts`). Every call the bootstrap makes to a qits service
  runs through its real client code against the provider's golden masters, and `TestOwnPacts` writes
  `pacts/qits-bootstrap-gocli_<provider>.json`. They are committed; a stale pact fails the build.
  The pact mock server needs CGO, as the release's `build and test` runs it.
- **The seeds' sibling files** (`internal/platform/seed_siblings_test.go`, qits-4728). A bootstrap
  builds its seed images from files of other repositories, nodes-control's among them, which the other tests only read copies
  of. `TestSeedSiblings` reads the real ones, from a checkout of the wrapper with every submodule:

      QITS_SEED_SIBLINGS=<a qits-qits checkout> go test ./internal/platform/ -run '^TestSeedSiblings$' -count=1 -v

  Without the variable it skips.

## How it is released

`.config/qits/release.yml` names the `go-library` archetype and **no artifact**: the CLI publishes no
binary and no image, because a person runs it from a clone of main. The release publishes only the
consumer pacts, as `eu.wohlben.qits:qits-bootstrap-gocli-pacts-<provider>`, and the changelog.

That shape is load-bearing. The repository is catalogued as a `CLI` (`.config/qits/repository.yml`),
and qits-maintenance counts the newest release of a CLI whose releases carry only contracts as the
version in use (qits-4840). That is how the providers come to verify these pacts at all: publish
anything else, or catalogue it as a library, and they silently stop.

The release gate is go-library's `build and test` (go vet and gotestsum, with CGO) and two steps of
this repository's own (`.config/qits/release-steps.yml`):

- **check the seeds' sibling files**: clones main of the wrapper, of every submodule and of the two
  repositories of nodes-control from GitHub (`https://github.com/QuicklyIterateTheSoftware`) and runs `TestSeedSiblings` on them, so a file a sibling moved stops the next
  release here rather than the next bootstrap.
- **build without the platform registry**: runs `docker/cold-build.sh` against GitHub
  with an empty Go module cache, and fails when the binary is missing or the build fetched any
  `qits.wohlben.eu` module.
