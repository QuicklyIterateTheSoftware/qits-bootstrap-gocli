# qits-bootstrap-gocli

Brings the qits platform up on your workstation's docker daemon, **through the platform's own
pipeline**, and tells you what it is doing while it does it, and takes it off the machine again.

It is the Go port of [qits-bootstrap-cli](../qits-bootstrap-cli) (qits-4295): the same phases, in
the same order, with the same texts, argv and file formats. Only the language changed. The
operational knowledge — what each phase does and why, the incidents behind the ordering, how to
debug a bootstrap that stops — is in [CLAUDE.md](CLAUDE.md).

## No real bootstrap has run with it

**This CLI has never brought a platform up.** It replaced the Java CLI without a trial run: the
owner ruled on 2026-12-24 (qits-5099) that there is no trial server, and that tests and reading must
do. What stands behind it instead: the Go plan lists the Java plan's phases in the same order (the
goldens were made by the Java classes), every REST call is a contract case against the providers'
recordings, the stack file is the Java one byte for byte, and two line-by-line reviews and a
phase-by-phase walk-through of unwrap, bootstrap and a cold start are on qits-4295. What only a
real run proves (images that build, services that accept each other's tokens, DNS, Let's Encrypt)
has not been proved. Expect the first real bootstrap to stop somewhere, and fix it here.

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
test-only. The output is `target/qits-bootstrap`, static (`CGO_ENABLED=0`).

With the platform's Go registry at hand (a workspace, an agent container), the plain toolchain works
too:

    go build -o target/qits-bootstrap ./cmd/qits-bootstrap
    ./target/qits-bootstrap unwrap --dry-run

## How it is tested

    go vet ./...
    go test ./...

The tests sit beside the code in `internal/`. Two families reach past this repository:

- **The consumer pacts** (`internal/contracts`). Every call the bootstrap makes to a qits service
  runs through its real client code against the provider's golden masters, and `TestOwnPacts` writes
  `pacts/qits-bootstrap-gocli_<provider>.json`. They are committed; a stale pact fails the build.
  The pact mock server needs CGO, as the release's `build and test` runs it.
- **The seeds' sibling files** (`internal/platform/seed_siblings_test.go`, qits-4728). A bootstrap
  builds its seed images from files of other repositories, which the other tests only read copies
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

- **check the seeds' sibling files**: clones main of the wrapper and of every submodule from the
  node's git mirror and runs `TestSeedSiblings` on them, so a file a sibling moved stops the next
  release here rather than the next bootstrap.
- **build without the platform registry**: runs `docker/cold-build.sh` against the node's git mirror
  with an empty Go module cache, and fails when the binary is missing or the build fetched any
  `qits.wohlben.eu` module.
