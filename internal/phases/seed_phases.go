//go:build port_seed

package phases

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-integrations-golib/docker"
)

// seedPhases is the hand-built part: everything the pipeline cannot make for itself on the first
// boot, plus the files the seed stack is started from. Java: phases.SeedPhases.
//
// EVERY ONE OF THESE BUILDS READS A CHECKOUT THE sources PHASE HAS ALREADY STOOD AT THIS BOOT'S
// IDENTITY — the newest release tag in a restore, main under --ship-mains. The seed containers are
// scaffolding and are replaced within the hour, but scaffolding that migrates a database or
// publishes a coordinate has to agree with the successor that replaces it, so there is one commit
// per repository per boot and no phase here picks its own.
type seedPhases struct {
	boot *Boot
}

func newSeedPhases(b *Boot) *seedPhases {
	return &seedPhases{boot: b}
}

// SeedSeedRepoVolume is THE RUN'S LOCAL FILE REPOSITORY, AND WHAT EVERY SEED BUILD RESOLVES THE
// PLATFORM'S OWN JARS THROUGH. maven-seed deploys every SeedSeedLibraries entry into it with
// `mvn deploy … file:///repo`, the protocol, golden-master, pact and runner seeds write it, and
// seed-toolchain puts the musl tarballs in it. No server fronts it: a seed image build reads it as
// the named context platform.SeedM2Context (see platform.SeedLocalMaven), and the probes ask the
// bytes with a `test -f` in a throwaway container.
//
// IT IS ALSO WHERE THE STORE'S FIRST CONTENTS COME FROM. Phase 1 publishes nothing (qits-889);
// storeSeed uploads its eu/wohlben/qits subtree into the registry once the idp exists to
// commission the publishing credential.
const SeedSeedRepoVolume = "qits-maven-seed"

// SeedSeedLibraries is the qits libraries a seed image build resolves, in DEPENDENCY ORDER, and
// the repository each one is built from. Every one of them is deployed into the file repository
// below before the first seed image is built, and reaches the store through store-seed.
//
// Every pair here is forced by a pom:
//   - qits-registries carries the blob store as a module since 2026-08-30, and that module is
//     written against qits-db-core, a module of qits-integrations-quarkus, since its DbRetry
//     release (2026.813.161828) — so the integrations come FIRST. The same class of break as the
//     2026-08-11 one below, bought a second time on 2026-08-13: every earlier green run had a blob
//     store with no qits dependency at all, and the day it grew one the seed resolved qits-db-core
//     against a registry that does not exist yet — "Connection refused" on localhost:8081, seconds
//     into the phase.
//   - QITS-BLOBSTORE NEEDS NO ENTRY OF ITS OWN ANY MORE. Its repository is retired and its jar is
//     a module of the qits-registries reactor, which is published WHOLE — so this one entry puts
//     qits-blobstore and every registries jar in the registry, in the reactor's own order, before
//     the first seed image is built. The pair that used to be spelled here (registries against
//     the blob store's entities) is now inside one pom.
//   - QITS-CONTAINERS-JAVALIB JOINED ON 2026-10-04 (qits-796) — it resolves nothing of ours, so
//     nothing above forces an order on it.
//   - QITS-EVENTSTREAM AND QITS-USERFLOWS LEFT WITH qits-4978: no pom resolves either any more.
//     Two lessons of theirs stay. A library that grows a dependency on another one has to move
//     behind it here: qits-eventstream grew one on qits-db-core and broke the 2026-08-11 proving
//     run. And a TEST-scoped library belongs here as well, because `mvn package -DskipTests`
//     resolves test scope all the same: without qits-userflows the first seed image build died on
//     2026-09-05. The phase's own skip probe asks for the LAST entry.
//   - QITS-CODING-AGENTS IS SECOND AND DEPENDS ON NOTHING OF OURS EITHER — vertx-core and junit.
//     No seed image resolves it today: the two agent daemons that do are built by their release
//     replays, which resolve from the store. It is here anyway because the file repository holds
//     every qits jar a seed image could ask for, and a daemon that becomes a seed image must not be
//     able to turn that into a failed build.
//
// EVERY ENTRY IS A LIBRARY REPOSITORY, PUBLISHED WHOLE. containers-driver is
// qits-containers-javalib, the docker driver.
//
// QITS-GITHOST-EVENTS IS NOT SEEDED ANY MORE (qits-3182). No consumer pins it: qits-ci and
// qits-projects dropped their unused qits.githost-events.version pins, and the git host builds the
// module inside its own reactor.
//
// EACH ENTRY IS A SET OF VERSIONS, NOT ONE. The checkout's own version is published, and so is
// every version of that library some pom in the estate still pins — see platform.PinnedVersions,
// and the bootstrap of 2026-09-05 that died on a githost-events pin four hours behind the
// eventstream checkout. The order above still decides which library is built before which; within
// one library the pinned versions are built oldest first and the checkout last. An older version
// of a library depends only on libraries ABOVE it here, whose own pinned versions this same
// container has already deployed.
var SeedSeedLibraries = []string{"integrations-quarkus", "containers-driver"}

// SeedMavenCacheVolume is THE THIRD-PARTY DOWNLOAD CACHE EVERY MAVEN CONTAINER THIS PROGRAM STARTS
// SHARES.
//
// These containers are stock maven images with an empty local repository, so each one used to
// pull the whole dependency world from Maven Central again — the seed phase, then one publish per
// library, then the native builds. Four bootstraps in one evening on 2026-08-11 and Central's CDN
// throttled this host: the maven phases crawled for hours and attempt 4 died at the qits-blobstore
// publish on a 502 from the mirror's central proxy. A named volume outlives both the phase and the
// run, so the second bootstrap of an evening downloads nothing.
//
// It is NOT qits-maven-seed, which holds what this platform publishes. This one holds what the
// internet publishes, and `unwrap --with-data-volumes` keeps it for that reason.
const SeedMavenCacheVolume = "qits-maven-cache"

// SeedMavenCacheMount is the mount, and SeedMavenRepoLocal the -D that points maven at it.
// Together, once, everywhere.
const SeedMavenCacheMount = SeedMavenCacheVolume + ":/cache"

// SeedMavenRepoLocal: the local repository is named on the command line rather than left to HOME,
// so the mount point is the same fact in every container whatever user it runs as.
const SeedMavenRepoLocal = " -Dmaven.repo.local=/cache/repository"

// SeedMavenPurgeQits: THIS RUN'S QITS BYTES ARE ALWAYS BUILT, NEVER REMEMBERED. A cache that
// outlives the run is right for third-party jars, which are immutable at their version, and wrong
// for ours: a seed build stamps a calver that a later checkout reuses, so yesterday's
// qits-db-core:2026.811.165001 can satisfy a resolution that today's source would answer
// differently — and the version says nothing about it. The restamp recovery made that real. Only a
// released artifact is unique per bytes, and these are not released.
//
// The purge takes only eu/wohlben/qits, so every third-party jar in the cache stays.
const SeedMavenPurgeQits = "rm -rf /cache/repository/eu/wohlben/qits\n"

// --- the Go module sources (shared by every Go seed build) --------------------------------------

// seedGoSeedModules is the platform Go modules a Go checkout's go.mod pins.
func seedGoSeedModules(repo string) ([]model.GoModule, error) {
	content, err := os.ReadFile(filepath.Join(repo, "go.mod"))
	if err != nil {
		return nil, err
	}
	return model.GoModules(string(content))
}

// seedSeedImageDockerfile is THE DOCKERFILE seed-image-<name> BUILDS: the checkout's own, with
// everything of the platform's servers taken out, or a refusal that names the file. An image
// repository is only checked for them, a Go service gets platform.SeedLocalGo, a Quarkus service
// platform.SeedLocalMaven.
//
// THE JARS COME OUT OF THE qits-maven-seed VOLUME, never off a server. The committed build RUN
// derives https://registry.qits.$QITS_DOMAIN — the live platform, during a bootstrap — and the
// rewrite points it at the volume, mounted as a named context, and refuses to build a Dockerfile it
// cannot point there.
func seedSeedImageDockerfile(name, repo string) (string, error) {
	path := model.DockerfilePath(name)
	origin := model.Repo(name) + "/" + path
	dockerfile, err := platform.SeedRead(filepath.Join(repo, path))
	if err != nil {
		return "", err
	}
	if model.GoSeedImage(name) {
		modules, err := seedGoSeedModules(repo)
		if err != nil {
			return "", err
		}
		return platform.SeedLocalGo(dockerfile, origin, modules)
	}
	if path == "Dockerfile" {
		return platform.SeedRefuseServers(dockerfile, origin)
	}
	return platform.SeedLocalMaven(dockerfile, origin, nil)
}

// SeedGoSource is where one platform Go module's source is: a repository this boot clones, and a
// ref of it. Java: SeedPhases.GoSource.
type SeedGoSource struct {
	Repository string
	Ref        string
}

// goSource is the SeedGoSource of one module, or a refusal that names the module and the
// repository.
func (s *seedPhases) goSource(ctx context.Context, module model.GoModule) (SeedGoSource, error) {
	b := s.boot
	// A golden-masters module is packed from its PROVIDER's release (qits-3256): it is no
	// repository of its own.
	provider, isGoldenMasters := model.GoldenMastersProvider(module)
	// A Go service that took a Java one's place publishes the golden masters under the host it
	// serves (qits-workspaces-golden-masters from qits-workspaces-goservice), and the Java
	// repository is no longer cloned (qits-3560).
	if isGoldenMasters && !seedContains(b.State.SourceRepos(), provider) {
		provider = model.ContractProvider(provider)
	}
	var source string
	known := false
	if isGoldenMasters {
		source, known = provider, true
	} else {
		source, known = model.SourceNameOf(module.Repository)
	}
	if !known || !seedContains(b.State.SourceRepos(), source) {
		from := module.Repository
		if isGoldenMasters {
			from = model.Repo(provider)
		}
		return SeedGoSource{}, errors.New(module.Path + " " + module.Version + " is released from " +
			from + ", which this boot does not clone")
	}
	ref, found := b.Git.ReleaseRef(ctx, b.State.RepoDir(source), module.Release())
	if !found && isGoldenMasters {
		ref = seedNextRelease(b.Git.TagsNewestFirst(ctx, b.State.RepoDir(source), "HEAD"), module.Release())
		found = ref != ""
	}
	if !found {
		return SeedGoSource{}, errors.New(module.Path + " " + module.Version + " — " + model.Repo(source) +
			" has neither the tag " + module.Release() + " nor a release(" + module.Release() + ") commit")
	}
	return SeedGoSource{Repository: source, Ref: ref}, nil
}

// seedNextRelease is THE OLDEST RELEASE AFTER ONE WHOSE TAG IS GONE, or "" when there is none — for
// golden masters only (qits-4728). The git host deletes old release tags, and a provider publishes
// its golden masters only when they change, so a pin stays at a release long after its tag went.
// The next release that is left holds the same files unless they changed in between. Only tests
// read them, so no seed binary differs either way. Any other module is compiled in, and a boot
// stops without its exact release.
func seedNextRelease(tagsNewestFirst []string, release string) string {
	next := ""
	for _, tag := range tagsNewestFirst {
		if !seedReleaseTag(tag) {
			continue
		}
		if seedCompareReleases(tag, release) <= 0 {
			break
		}
		next = tag
	}
	return next
}

// seedReleaseTag is `\d{4}\.\d{3,4}\.\d{1,6}`, the whole tag.
func seedReleaseTag(tag string) bool {
	parts := strings.Split(tag, ".")
	if len(parts) != 3 {
		return false
	}
	for i, bounds := range [][2]int{{4, 4}, {3, 4}, {1, 6}} {
		if len(parts[i]) < bounds[0] || len(parts[i]) > bounds[1] || !seedDigits(parts[i]) {
			return false
		}
	}
	return true
}

func seedDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, c := range text {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// seedCompareReleases compares two dotted releases part by part, numerically; a release that is a
// prefix of the other is the smaller (java.util.Arrays.compare).
func seedCompareReleases(a, b string) int {
	left, right := seedReleaseParts(a), seedReleaseParts(b)
	for i := 0; i < len(left) && i < len(right); i++ {
		if left[i] != right[i] {
			if left[i] < right[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(left) < len(right):
		return -1
	case len(left) > len(right):
		return 1
	}
	return 0
}

func seedReleaseParts(release string) []int {
	var parts []int
	for _, part := range strings.Split(release, ".") {
		n := 0
		for _, c := range part {
			if c >= '0' && c <= '9' {
				n = n*10 + int(c-'0')
			}
		}
		parts = append(parts, n)
	}
	return parts
}

// goSources is every module's release tree into model.GoVolumeDir of the seed volume.
func (s *seedPhases) goSources(ctx context.Context, pc engine.PhaseContext, modules []model.GoModule) error {
	type copyRef struct {
		module model.GoModule
		source SeedGoSource
	}
	var refs []copyRef
	var script strings.Builder
	script.WriteString("set -eu\nmkdir -p /repo/" + model.GoVolumeDir + "\n")
	trees := map[string]bool{}
	for _, module := range modules {
		source, err := s.goSource(ctx, module)
		if err != nil {
			return err
		}
		if trees[module.Tree()] {
			continue
		}
		trees[module.Tree()] = true
		refs = append(refs, copyRef{module: module, source: source})
		if source.Ref != module.Release() {
			pc.Log("  " + module.Path + " " + module.Version + ": the tag is gone, taken from " +
				model.Repo(source.Repository) + " at " + source.Ref)
		}
		script.WriteString(model.InstallScript(module, "/"+strings.ReplaceAll(module.Tree(), "/", "-")))
	}
	cid, err := s.create(ctx, pc, seedTemporary("alpine:3").User("root").Entrypoint("sh").
		Volume(SeedSeedRepoVolume+":/repo").Args("-c", script.String()))
	if err != nil {
		return err
	}
	for _, ref := range refs {
		if err := s.copyTag(ctx, pc, ref.source.Repository, ref.source.Ref, cid,
			"/"+strings.ReplaceAll(ref.module.Tree(), "/", "-")); err != nil {
			return err
		}
	}
	return s.startAndReap(ctx, pc, cid, "copying the Go module sources into "+SeedSeedRepoVolume+" failed")
}

// githostDeclaration is the Go git host's storage, as its checkout declares it — see
// platform.GithostDeclaration. Read where it is used, from the tree the boot stands at, so it is
// never another ref's answer.
func (s *seedPhases) githostDeclaration() (platform.GithostDeclaration, error) {
	file := filepath.Join(s.boot.State.RepoDir(model.Githost), platform.GithostDeclarationPath)
	content, err := os.ReadFile(file)
	if err != nil {
		return platform.GithostDeclaration{}, errors.New("cannot read " + file +
			": the seed git host is started with the storage it declares: " + err.Error())
	}
	return platform.ParseGithostDeclaration(string(content), model.Repo(model.Githost))
}

// --- images, layouts and release trees ----------------------------------------------------------

// seedImage is <image>:<version>, the local tag a seed build is loaded under.
func seedImage(repository, version string) string {
	return repository + ":" + version
}

// seedLayout is the layout a base is exported to in platform.DockerOCISeedVolume.
func seedLayout(repository, version string) string {
	return repository[strings.LastIndex(repository, "/")+1:] + "@" + version
}

// tag tags image under every one of tags.
func (s *seedPhases) tag(ctx context.Context, pc engine.PhaseContext, image string, tags []string) error {
	for _, tag := range tags {
		if err := Must(s.boot.Docker.Tag(ctx, image, tag, pc.Log),
			"tagging "+image+" as "+tag+" failed"); err != nil {
			return err
		}
	}
	return nil
}

// exportTree is ONE RELEASE OF A REPOSITORY AS A BUILD CONTEXT: a detached worktree under the
// sources directory — which the daemon resolves at its own path — removed by the caller's defer
// through removeTree. copyTag's export, kept on disk for a build to read.
func (s *seedPhases) exportTree(ctx context.Context, pc engine.PhaseContext, name, version string) (string, error) {
	b := s.boot
	repo := b.State.RepoDir(name)
	tree := filepath.Join(b.State.SrcDir, ".exports", model.Repo(name)+"@"+version)
	b.Git.WorktreeRemove(ctx, repo, tree, nil)
	b.Git.WorktreePrune(ctx, repo, nil)
	if err := Must(b.Git.WorktreeAdd(ctx, repo, version, tree, pc.Log),
		model.Repo(name)+" has no "+version+" to build from — fetch its tags (git fetch --tags) and rerun"); err != nil {
		return "", err
	}
	return tree, nil
}

func (s *seedPhases) removeTree(ctx context.Context, name, tree string) {
	s.boot.Git.WorktreeRemove(context.WithoutCancel(ctx), s.boot.State.RepoDir(name), tree, nil)
}

// localBase is a base this run exported, or the phase stops naming the phase that should have.
func (s *seedPhases) localBase(ctx context.Context, repository, version, producer string) (platform.DockerLocalBase, error) {
	layout := seedLayout(repository, version)
	digest := s.boot.Docker.LayoutDigest(ctx, layout)
	if digest == "" {
		return platform.DockerLocalBase{}, errors.New(seedImage(repository, version) + " is not in the " +
			platform.DockerOCISeedVolume + " volume, and a seed build takes a platform-built base from " +
			"there and from no registry. " + producer + " builds it — it did not run, or did not finish")
	}
	return platform.DockerLocalBase{Reference: seedImage(repository, version), Layout: layout, Digest: digest}, nil
}

// baseHeld is whether a base is on this host AND in the layout volume, so neither has to be built
// again.
func (s *seedPhases) baseHeld(ctx context.Context, repository, version string) bool {
	return s.boot.Docker.ImageExists(ctx, seedImage(repository, version)) &&
		s.boot.Docker.LayoutDigest(ctx, seedLayout(repository, version)) != ""
}

// publicName is the registry spelling — registry.qits.<domain>/<image> — which images-publish
// pushes and a consumer starts the image under, so a target pulls nothing.
func (s *seedPhases) publicName(repository, version string) (string, error) {
	domain, err := s.boot.Config.RequiredDomain()
	if err != nil {
		return "", err
	}
	return pipelinePublicRegistryHost(domain) + "/" + seedImage(repository, version), nil
}

// --- small helpers ------------------------------------------------------------------------------

// SeedTemporaryLabel is what every helper container this program creates carries, so a sweep can
// find it.
const SeedTemporaryLabel = "qits.bootstrap.temporary"

// seedTemporary is `docker create <image>`, labelled SeedTemporaryLabel FIRST — before any option
// a caller adds — so every created helper reads `create --label …=true …`.
func seedTemporary(image string) *docker.HostRunBuilder {
	return docker.HostRunCreatedSpec(image).Label(SeedTemporaryLabel, "true")
}

// seedOnHost is a one-shot in the host's own namespaces: nsenter into pid 1, then the script.
func seedOnHost(script string) ([]string, error) {
	return platform.DockerHostRunArgv(docker.HostRunRemovedSpec("alpine:3").
		Privileged().PidHost().Network("host").
		Args("nsenter", "-t", "1", "-m", "-n", "--", "sh", "-c", script).
		Build())
}

// create is `docker create` of spec, answering the container id.
func (s *seedPhases) create(ctx context.Context, pc engine.PhaseContext, spec *docker.HostRunBuilder) (string, error) {
	argv, err := platform.DockerHostRunArgv(spec.Build())
	if err != nil {
		return "", err
	}
	return s.createMasked(ctx, pc, argv, "")
}

// createMasked is the same, already rendered (from a spec opened with seedTemporary), with a
// secret on the command line — a publishing token inside the script the container runs. Cmd.Mask
// is what keeps it off the screen and out of the run log. Java: the create(ctx, command, secret)
// overload.
func (s *seedPhases) createMasked(ctx context.Context, pc engine.PhaseContext, command []string, secret string) (string, error) {
	result := s.boot.Docker.Run(ctx, proc.CmdOf(command).WithTimeout(30*time.Minute).Mask(secret).
		Mask(seedBearerOf(secret)), pc.Log)
	if err := Must(result, "docker create failed"); err != nil {
		return "", err
	}
	lines := result.Captured
	if len(lines) == 0 {
		return "", errors.New("docker create printed no container id")
	}
	return strings.TrimSpace(lines[len(lines)-1]), nil
}

// seedBearerOf is the bearer out of an Authorization header value, which is the form npm's
// _authToken takes: npm puts `Bearer ` in front of it itself, so the word must not be in the file
// twice.
func seedBearerOf(authorization string) string {
	if strings.TrimSpace(authorization) == "" {
		return ""
	}
	const prefix = "Bearer "
	if len(authorization) >= len(prefix) && strings.EqualFold(authorization[:len(prefix)], prefix) {
		return authorization[len(prefix):]
	}
	return authorization
}

// copyTag is ONE RELEASE TAG OF ONE REPOSITORY, INTO A CONTAINER, BESIDE THE CHECKOUT. The checkout
// stands at one commit and the seed publishes several versions, so the older ones are exported as
// their own trees — a detached worktree, made here and removed as soon as docker has the bytes, so
// a run leaves nothing behind in the source directory.
//
// The export is deliberately not a second clone: the tag is already in this checkout, and a clone
// would go to the network for bytes that are on the disk.
func (s *seedPhases) copyTag(ctx context.Context, pc engine.PhaseContext, name, version, cid, into string) error {
	b := s.boot
	repo := b.State.RepoDir(name)
	tree := filepath.Join(b.State.SrcDir, ".exports", model.Repo(name)+"@"+version)
	pc.Status("exporting " + model.Repo(name) + " " + version)
	b.Git.WorktreeRemove(ctx, repo, tree, nil)
	b.Git.WorktreePrune(ctx, repo, nil)
	if err := Must(b.Git.WorktreeAdd(ctx, repo, version, tree, pc.Log),
		model.Repo(name)+" has no "+version+" to export — the tag is in the pin closure but not in the checkout"); err != nil {
		return err
	}
	defer b.Git.WorktreeRemove(context.WithoutCancel(ctx), repo, tree, nil)
	pc.Log("  " + model.Repo(name) + " " + version + " -> " + into)
	return Must(b.Docker.CopyIn(ctx, tree+"/.", cid, into, 30*time.Minute, pc.Log),
		"copying "+model.Repo(name)+" "+version+" in failed")
}

// copyIn copies source into the container's /src.
func (s *seedPhases) copyIn(ctx context.Context, pc engine.PhaseContext, source, cid string) error {
	return Must(s.boot.Docker.CopyIn(ctx, source+"/.", cid, "/src", 30*time.Minute, pc.Log),
		"copying "+source+" into the container failed")
}

// startAndReap starts a created container attached, and removes it — failed or not.
func (s *seedPhases) startAndReap(ctx context.Context, pc engine.PhaseContext, cid, failure string) error {
	result := s.boot.Docker.StartAttached(ctx, cid, pc.Log)
	if !result.OK() {
		s.boot.Docker.RemoveContainer(context.WithoutCancel(ctx), cid, nil)
		return errors.New(failure + "\n" + result.TailText(20))
	}
	s.boot.Docker.RemoveStopped(ctx, cid, nil)
	return nil
}

// seedShortSha is the first twelve characters of a sha.
func seedShortSha(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// seedIsEmptyDirectory is what git leaves at a gitlink whose submodule is not checked out: the
// path, with nothing in it. Every submodule of a freshly cloned wrapper looks like this, which is
// what a cold start hands sources.
func seedIsEmptyDirectory(dir string) (bool, error) {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	return len(entries) == 0, nil
}

// seedSha256File is the hex sha-256 of a file's bytes.
func seedSha256File(file string) (string, error) {
	content, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	return seedSha256(content), nil
}

// seedSha256 is the hex sha-256 of bytes.
func seedSha256(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// seedRandomSecret is random rather than a fixed default, which is where this parts ways with the
// push token: that value has to be nameable in the docs that teach the escape hatch, and these are
// never typed by anyone.
func seedRandomSecret() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw)[:32], nil
}

// artifactsAnswering is used by the phase list to decide whether the seed is needed at all.
func (s *seedPhases) artifactsAnswering(ctx context.Context) bool {
	var response api.Response = s.boot.Artifacts.Health(ctx)
	return response.OK()
}

// seedContains is whether list holds value.
func seedContains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}
