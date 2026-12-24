# Known gaps

No real bootstrap has run with this CLI (qits-5099), so this list comes from reading, not from a
run: the two line-by-line reviews and the phase-by-phase walk-through of qits-4295. Every entry
was there in the Java CLI too, unless it says "port difference". When a real run hits one, fix it
here, add a test, and remove the entry.

The high-severity findings are tickets of their own and are not repeated here:

- **qits-5129**: after `unwrap`, the seed deploys and the train skip on a newer ACTIVE row or a
  FINALIZED request without checking that the service still exists.
- **qits-5130**: a run that lost `.qits-bootstrap.env` but kept the volumes: a new postgres
  password against the old database, a new bootstrap secret the kept idp never accepts, this
  host's target judged somebody else's, and a new release sealing key over the deployer's.
- **qits-5131**: one failed probe of a deployer-managed idp client rotates the live client.

The runs named below:

- **A**: `unwrap`, then `bootstrap` over the kept volumes, with `.qits-bootstrap.env` kept.
- **B**: a cold start on a machine with nothing on it.
- **C**: a rerun after a run that failed part way.

Functions are named rather than lines, because lines move.

## Medium

- **The Android key check pulls an image** (port difference, kept on purpose). Checking an
  imported Android key runs `keytool` in `eclipse-temurin:21-jre-alpine`, which docker pulls from
  Docker Hub the first time. Offline or rate-limited, the error blames the key's password. The
  Java CLI opened the PKCS12 file in-process. Where: `host.KeyRefusal`, `host.KeystoreListArgv`,
  `host.KeystoreVerdict` (`internal/host/hostchecks.go`). Shows in: B with an imported key and no
  Docker Hub.
- **seed-idp only waits once the idp is the deployer's.** If the deployer's idp service exists but
  does not serve, seed-idp waits for its health and never falls back to the seed idp, so every
  rerun fails the same way. Where: `(*pipelinePhases).seedIdp` (`internal/phases/pipeline_seed_stack.go`).
  Shows in: C after a failed `seed-deploy-idp`.
- **host-join never rejoins.** While the `qits-node-tunnel` unit is active and its target file
  matches, host-join only waits. If the gateway's or network-access's keys changed, that wait times
  out on every rerun. Where: `(*pipelinePhases).ensureJoined` (`internal/phases/pipeline_host_join.go`).
  Shows in: A when those services came back with new keys.
- **images-publish never replaces a held `latest`.** A rebuilt step, runner or workspace image whose
  tag the store already holds is skipped, so the store keeps the old one. Where:
  `(*pipelinePhases).imagesPublish` (`internal/phases/pipeline_publishes.go`); the test
  `TestPipelineAStoreThatHoldsEveryImageIsPushedNothing` asserts the skip. Shows in: A, and any
  rerun after an image changed.
- **A truncated qits CLI binary is trusted forever.** seed-qits-cli copies the binary straight to
  its final path with `docker cp`, and the next run counts the file as held because it exists.
  Where: `(*seedPhases).qitsCliSeed`, `(*seedPhases).buildCli`
  (`internal/phases/seed_train_images.go`). Shows in: C after a stop during that copy.

## Low

- **The payload is built from the wrapper's gitlinked CLI**, not from the checkout that ran
  `bootstrap.sh`, when the wrapper holds one. Where: `host.ImageContext`
  (`internal/host/launcher.go`); `TestTheWrappersOwnSubmoduleIsTheOrdinaryAnswer` asserts it.
  Shows in: any run from a clone of this repository beside an initialised wrapper.
- **store-seed: a file uploaded without its checksums stays without them.** A file is uploaded
  before its checksum files, and the next run skips the file by a HEAD request. Where:
  `seedUploadScript` (`internal/phases/seed_store.go`). Shows in: C after a stop between the two.
- **store-seed, images-publish and daemon-publish run on every rerun**, even after the train and the
  garbage collection, and reopen the publish window each time. Where: `(*seedPhases).storeSeed`
  (`internal/phases/seed_store.go`), `(*pipelinePhases).imagesPublish`. Shows in: any rerun.
- **register-token: the token is minted, then written.** A failed write loses a token the idp has
  already issued, and the next run mints another. Where: `(*pipelinePhases).registerToken`
  (`internal/phases/pipeline_first_account.go`). Shows in: C after a failed write.
- **A hold row left Open holds nothing back.** If an earlier run left the bumps or cleanup row
  Open, the next train runs with nothing held. Where: `(*pipelinePhases).holdBack`
  (`internal/phases/pipeline_settings.go`). Shows in: C after a failure between the train and
  `cleanup-on`.
- **Foreign targets: the host loses its registry route.** When the targets are judged somebody
  else's, host-join is skipped, but `seed-deploy-artifacts-goservice` still removes the seed
  registry's port 443, so the host has no route to the registry. Where: `BootstrapPlan`
  (`internal/phases/bootstrap_plan.go`). Shows in: a run against a platform whose targets are not
  this host's.
- **A stale `SEED_DEPLOYED_` key.** A stop between a FINALIZED release and the clearing of that
  key leaves it in `.qits-bootstrap.env`. Only a note reads it. Where:
  `(*pipelinePhases).releaseRequest` (`internal/phases/pipeline_train.go`). Shows in: C mid-train.
- **A "new" Android key deletes an earlier `keystore.p12`** in the output directory before it
  writes the new one. Where: `(*androidSigningKeyPhases).newKey`, `androidSigningKeyWritePrivate`
  (`internal/phases/android_signing_key_phases.go`). Shows in: a rerun with a new key after a data
  reset.
- **A partial jar or tarball counts as held.** The file registry probe is `[ -f ]`, so a file
  that maven's deploy-file left half written is never written again. Where:
  `seedFileRegistryProbeCommand` (`internal/phases/seed_maven.go`), `(*seedPhases).contractPhase`
  (`internal/phases/seed_contracts.go`), `(*seedPhases).toolchainSeed`
  (`internal/phases/seed_toolchain.go`). Shows in: C after a stop during a seed upload.
- **buildkitd is used right after it starts.** The first build of a run starts `qits-buildkitd`
  with `docker run -d` and builds at once, with no wait for it to be ready. Where:
  `(*Docker).ensureBuildkitd` (`internal/platform/docker.go`). Shows in: A and B.
- **A temporary container leaks when `docker cp` fails** after it was created, and it keeps the
  `qits-maven-seed` volume in use. Where: `(*seedPhases).create` and the phases that copy into what
  it made, such as `(*seedPhases).goSources` (`internal/phases/seed_phases.go`). Shows in: any run
  whose copy fails.
- **release-tools may build on a stale `release@latest`.** When `seed-image-release` skipped,
  release-tools uses whatever `release@latest` layout an earlier run left. Where:
  `(*seedPhases).seedImage` (`internal/phases/seed_image.go`), `(*seedPhases).releaseToolsImage`
  (`internal/phases/seed_step_images.go`). Shows in: a run where no release tag is reachable.
- **A held mirror-node image or qits CLI ignores a changed `QITS_DOMAIN`.** The domain is baked
  into the image, and both are skipped when they exist. Where: `(*seedPhases).mirrorNodeImages`,
  `(*seedPhases).qitsCliSeed` (`internal/phases/seed_train_images.go`). Shows in: a rerun with a new
  domain.
- **`--skip-build` after unwrap pulls postgres from Docker Hub.** unwrap removes
  `qits/oci-postgresql`, so the next start asks Docker Hub's `qits/` namespace for it. Where:
  `(*seedPhases).startSeedPostgres` (`internal/phases/seed_postgres.go`). Shows in: A with
  `--skip-build`.
- **unwrap leaves the progress supervisor running.** `qits-bootstrap-progress` is kept, with
  `--restart unless-stopped`, after everything else is removed. Where: `(*unwrapPhases).containers`
  (`internal/phases/unwrap_phases.go`). Shows in: A.
- **The environment phase stops on a refusal** (port difference, benign). The deployer's
  environment PATCH is tried up to 12 times; the Go CLI stops at once when the deployer refuses it,
  where the Java CLI retried a refusal too. Where: `(*pipelinePhases).environment`
  (`internal/phases/pipeline_environment.go`). Shows in: a deployer that refuses the PATCH.
