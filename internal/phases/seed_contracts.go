package phases

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// --- the contract jars: golden masters and pacts (qits-1547, qits-889) --------------------------

// contractPoms is EVERY MAVEN BUILD OF PHASE 1 WHOSE CONTRACT PINS THE SEED OWES, AS POM TEXTS. A
// pin is a qits.<key>.version property — platform.MavenContractPins reads them — and a -DskipTests
// build resolves test scope all the same, so every one of these is a jar some build below asks the
// file repository for:
//   - every pom of every seed SERVICE image's checkout — seedMavenSeedImages; those are also read
//     as reactors (seedReactors), so a pin spelled any other way is still found by its coordinate;
//   - every SeedSeedLibraries root pom at every version maven-seed builds: a contracts kit
//     COMPILES against its provider's golden masters, and a consumer resolving the kit resolves
//     those transitively;
//   - the root pom of qits-platform-access-monorepo at the releases workspaceImages names, and of
//     the Java node mirror at the releases mirrorNodePins names.
//
// A pom that is not there is "" (Java's null), which platform.MavenContractPins reads as absent.
func (s *seedPhases) contractPoms(ctx context.Context, pc engine.PhaseContext) ([]string, error) {
	b := s.boot
	var poms []string
	for _, image := range seedMavenSeedImages() {
		working, err := seedWorkingPoms(b.State.RepoDir(image))
		if err != nil {
			return nil, err
		}
		for _, pom := range working {
			poms = append(poms, pom.Text)
		}
	}
	pinned, err := b.PinnedVersions(ctx, pc)
	if err != nil {
		return nil, err
	}
	for _, library := range SeedSeedLibraries {
		content, err := os.ReadFile(filepath.Join(b.State.RepoDir(library), platform.MavenRootPom))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		poms = append(poms, string(content))
		for _, version := range pinned.ExtraVersions(library) {
			text, _ := b.Git.FileAt(ctx, b.State.RepoDir(library), version, platform.MavenRootPom)
			poms = append(poms, text)
		}
	}
	// THE WORKSPACE-SIDE NATIVE BUILD (qits-889): the qits binary at the tags workspaceImages
	// names. Its suite's pacts and golden masters are pinned in its root pom like everyone else's.
	// qits-workspace-godaemon (qits-4214) is a Go module and has no pom.xml.
	workspace, err := s.workspaceImages(ctx)
	if err != nil {
		return nil, err
	}
	for _, version := range workspace.Cli {
		text, _ := b.Git.FileAt(ctx, b.State.RepoDir("platform-access-monorepo"), version, platform.MavenRootPom)
		poms = append(poms, text)
	}
	// And the Java node mirror's, built from its tag as well (qits-4827). The Go one has no pom.
	mirrors, err := s.mirrorNodePins(ctx)
	if err != nil {
		return nil, err
	}
	for _, pin := range mirrors {
		if pin.Java {
			text, _ := b.Git.FileAt(ctx, b.State.RepoDir(pin.Repository), pin.Version, platform.MavenRootPom)
			poms = append(poms, text)
		}
	}
	return poms, nil
}

// seedReactors is each seed service image's checkout, read as a reactor.
func (s *seedPhases) seedReactors() ([]platform.MavenPins, error) {
	var reactors []platform.MavenPins
	for _, image := range seedMavenSeedImages() {
		working, err := seedWorkingPoms(s.boot.State.RepoDir(image))
		if err != nil {
			return nil, err
		}
		reactors = append(reactors, platform.ReadMavenPins(working))
	}
	return reactors, nil
}

// seedMavenSeedImages is the seed images whose build is a Maven build: every model.Core entry but
// an image repository, which is its Dockerfile and nothing else, and a Go service.
func seedMavenSeedImages() []string {
	var images []string
	for _, name := range model.Core {
		if model.DockerfilePath(name) == "Dockerfile" {
			continue
		}
		// A Go build has no pom (qits-3155).
		if model.GoSeedImage(name) {
			continue
		}
		images = append(images, name)
	}
	return images
}

// seedWorkingPoms is EVERY POM OF A CHECKOUT'S WORKING TREE, BY ITS PATH FROM THE ROOT — the tree a
// seed image is built from. Build output, dependencies and git's own directory are passed by, and
// so is anything under a src/ directory: a pom there is a test fixture, not a module.
//
// The root pom comes first, then the others by path (the Java TreeMap's order). A checkout that is
// not there has none.
func seedWorkingPoms(repo string) ([]platform.MavenPom, error) {
	info, err := os.Stat(repo)
	if err != nil || !info.IsDir() {
		return nil, nil
	}
	var poms []platform.MavenPom
	err = filepath.WalkDir(repo, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != repo {
				switch d.Name() {
				case "target", "node_modules", ".git", "src":
					return filepath.SkipDir
				}
			}
			return nil
		}
		if d.Name() != "pom.xml" {
			return nil
		}
		if stat, err := os.Stat(path); err != nil || !stat.Mode().IsRegular() {
			return nil
		}
		relative, err := filepath.Rel(repo, path)
		if err != nil {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		poms = append(poms, platform.MavenPom{Path: filepath.ToSlash(relative), Text: string(content)})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(poms, func(i, j int) bool {
		a, b := poms[i].Path, poms[j].Path
		if a == platform.MavenRootPom || b == platform.MavenRootPom {
			return a == platform.MavenRootPom && b != platform.MavenRootPom
		}
		return a < b
	})
	return poms, nil
}

// seedGoldenMastersArtifact is qits-<app>-golden-masters: the coordinate a provider's release
// publishes.
func seedGoldenMastersArtifact(app string) string {
	return "qits-" + app + "-golden-masters"
}

// seedContractJar is ONE CONTRACT JAR THIS BOOT PACKS, AND WHERE ITS BYTES COME FROM. Java:
// SeedPhases.ContractJar.
type seedContractJar struct {
	// ArtifactID is qits-<app>-golden-masters or <consumer>-pacts-<provider>.
	ArtifactID string
	// Version is the pinned version — the release version of the repository that publishes it.
	Version string
	// Repository is the model name of that repository.
	Repository string
	// Ref is what that version is in the checkout: its tag, or its release commit —
	// platform.Git.ReleaseRef.
	Ref string
	// Provider is the provider repository a pact is with; "" for golden masters.
	Provider string
	// Description is what the platform's own packager writes into the pom.
	Description string
}

func (j seedContractJar) pacts() bool { return j.Provider != "" }

// directory is the one directory of the source the jar is packed from.
func (j seedContractJar) directory() string {
	if j.pacts() {
		return "pacts"
	}
	return "golden-masters"
}

// tree is where the archive is unpacked in the container.
func (j seedContractJar) tree() string { return "/contracts/" + j.ArtifactID + "@" + j.Version }

// archive is where the archive is copied into the container.
func (j seedContractJar) archive() string { return "/tmp/" + j.ArtifactID + "@" + j.Version + ".tar" }

func (j seedContractJar) repositoryPath() string {
	return seedProtocolStorePath(j.ArtifactID, j.Version)
}

// contractJars is EVERY CONTRACT JAR OF ONE KIND THE SEED'S BUILDS PIN, WITH ITS SOURCE FOUND. A pin
// whose source this boot cannot read — a repository it clones no checkout of, a version that is
// neither a tag nor a release commit there, a release without the directory — is said once and
// passed by: the pin closure over-approximates (a root-pom property a module never reads), and the
// seed image preflight is what stops a boot over a coordinate a build really resolves.
//
// THE VERSION IS THE PUBLISHING REPOSITORY'S RELEASE. A contract package is published from that
// repository's release step as `qits artifacts publish contract … --version "$QITS_VERSION"`
// (qits-ci-service CiReleaseComposer.publishContractsAndDocs), and $QITS_VERSION is the release tag
// the step fetches (`git fetch … refs/tags/$QITS_VERSION`, same class). Golden masters are the
// provider's, pacts the consumer's: the coordinate <consumer repo>-pacts-<provider repo> names the
// consumer first (CiContracts.coordinate). Every contract is if-changed, so the pin is the newest
// release whose package CHANGED — still a release of that repository.
func (s *seedPhases) contractJars(ctx context.Context, pc engine.PhaseContext, pacts bool) ([]seedContractJar, error) {
	b := s.boot
	poms, err := s.contractPoms(ctx, pc)
	if err != nil {
		return nil, err
	}
	reactors, err := s.seedReactors()
	if err != nil {
		return nil, err
	}
	e, err := b.Estate(ctx)
	if err != nil {
		return nil, err
	}
	sourceRepos := e.SourceRepos()
	var jars []seedContractJar
	for _, pin := range platform.MavenContractPins(poms, reactors) {
		artifactID, versions := pin.ArtifactID, pin.Versions
		consumer, provider, isPact := platform.MavenPactParties(artifactID)
		app, isGoldenMasters := platform.MavenGoldenMastersApp(artifactID)
		if pacts && !isPact || !pacts && !isGoldenMasters {
			continue
		}
		// A party or provider the boot does not clone has no tag to pack from: warned below.
		candidate, known := app, true
		if pacts {
			candidate, known = model.SourceNameOf(consumer)
		}
		if !pacts && known && !seedContains(sourceRepos, candidate) {
			candidate = model.ContractProvider(candidate)
		}
		if !known || !seedContains(sourceRepos, candidate) {
			party := model.Repo(app)
			if pacts {
				party = consumer
			}
			pc.Warn(artifactID + " [" + strings.Join(versions, ", ") + "] — " + party +
				" is no repository this boot clones, so it is not packed")
			continue
		}
		source := candidate
		for _, version := range versions {
			repo := b.State.RepoDir(source)
			ref, found := b.Git.ReleaseRef(ctx, repo, version)
			if !found {
				pc.Warn(artifactID + " " + version + " — " + model.Repo(source) +
					" has neither the tag nor a release(" + version + ") commit, so it is not packed")
				continue
			}
			directory := "golden-masters"
			if pacts {
				directory = "pacts"
			}
			files := b.Git.NamesAt(ctx, repo, ref, directory)
			missing := len(files) == 0
			if pacts {
				missing = true
				for _, file := range files {
					if seedPactFor(file, provider) {
						missing = false
						break
					}
				}
			}
			if missing {
				wanted := "golden-masters/"
				if pacts {
					wanted = "pacts/*_" + provider + ".json"
				}
				pc.Warn(artifactID + " " + version + " — " + model.Repo(source) + " at " + ref +
					" has no " + wanted + ", so it is not packed")
				continue
			}
			jar := seedContractJar{ArtifactID: artifactID, Version: version, Repository: source, Ref: ref}
			if pacts {
				releaseYml, _ := b.Git.FileAt(ctx, repo, ref, SeedReleaseYml)
				jar.Provider = provider
				jar.Description = seedContractApplication(releaseYml, consumer) + " pacts with " +
					provider + " (contracts)"
			} else {
				jar.Description = model.Application(app) + " golden masters (contracts)"
			}
			jars = append(jars, jar)
		}
	}
	return jars, nil
}

// SeedReleaseYml is the release declaration a contract's application is named in.
const SeedReleaseYml = ".config/qits/release.yml"

// seedPactFor is whether a pacts/ entry is one provider's — the platform packager's rule
// (ContractPackager.pacts): a top-level <consumer>_<provider>.json, with something before the
// underscore.
func seedPactFor(file, provider string) bool {
	name := file[strings.LastIndex(file, "/")+1:]
	suffix := "_" + provider + ".json"
	return strings.HasSuffix(name, suffix) && len(name) > len(suffix)
}

var seedContractQuotes = regexp.MustCompile(`^["']|["']$`)

// seedContractApplication is contracts.application of a release declaration — what the platform
// names a pact package's description after — or the repository when there is none to read. ""
// stands for no declaration (Java's null).
func seedContractApplication(releaseYml, repository string) string {
	if releaseYml == "" {
		return repository
	}
	inside := false
	for _, line := range strings.Split(releaseYml, "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		indented := line[0] == ' ' || line[0] == '\t' || line[0] == '\r' || line[0] == '\f' || line[0] == '\v'
		if !indented {
			inside = strings.TrimSpace(line) == "contracts:"
			continue
		}
		entry := strings.TrimSpace(line)
		if inside && strings.HasPrefix(entry, "application:") {
			value := seedContractQuotes.ReplaceAllString(strings.TrimSpace(entry[len("application:"):]), "")
			if value == "" {
				return repository
			}
			return value
		}
	}
	return repository
}

// seedGoldenMasters is THE GOLDEN MASTERS EVERY PHASE 1 BUILD RESOLVES, INTO THE FILE REPOSITORY —
// BEFORE maven-seed AND THE FIRST SEED IMAGE.
//
// A golden-masters jar is a provider's golden-masters/ directory at its release, packed as a plain
// jar under eu.wohlben.qits:qits-<app>-golden-masters — what that provider's release publishes
// (`contracts: golden-masters:` in its release.yml). Every consumer pins them TEST-scoped, and
// `mvn package -DskipTests` resolves test scope all the same (measured: -Dmaven.test.skip=true does
// too), so the edge and the mirror — the first two images — die on
// `qits-idp-golden-masters:jar (absent)` without them. And a contracts kit that maven-seed builds
// COMPILES against them.
//
// NOTHING HERE DIALS A SERVER OF THE PLATFORM'S: the bytes are git archives of the checkouts, the
// jar is the JDK's jar, and the deploy plugin — pinned, the toolchain seed's rule — is resolved
// from Maven Central into the shared cache. That is what lets it run before anything of the
// platform is up. The store's copy is store-seed's, after the idp.
func (s *seedPhases) seedGoldenMasters() engine.Phase {
	return s.contractPhase("seed-golden-masters",
		"pack the golden masters the seed builds resolve into the file repository", false)
}

// seedPacts is THE PACTS THE SEED IMAGES' PROVIDER SUITES READ, INTO THE FILE REPOSITORY, BESIDE
// THE GOLDEN MASTERS. A provider pins each consumer's pact with it TEST-scoped as
// eu.wohlben.qits:<consumer repo>-pacts-<provider repo> — qits-platform-edge fourteen frontends',
// qits-projects some twenty-five — and nothing on a cold platform publishes one: the consumers'
// releases do, and none has run. So this does what each consumer's release would have
// (ContractPackager.pacts in qits-platform-access-monorepo): the top-level pacts/*_<provider>.json
// of the consumer's release, under pacts/ in a jar, with a pom of the coordinate and the packager's
// description.
//
// The consumers include two repositories that are none of the platform's — model.ReadOnlyRepos —
// which the sources phase clones for this, and qits-platform-access-monorepo, which is the
// platform's own since it deploys (qits-3494).
func (s *seedPhases) seedPacts() engine.Phase {
	return s.contractPhase("seed-pacts",
		"pack the pacts the seed images' provider suites resolve into the file repository", true)
}

func (s *seedPhases) contractPhase(id, title string, pacts bool) engine.Phase {
	return engine.Phase{ID: id, Title: title, Action: func(ctx context.Context, pc engine.PhaseContext) error {
		b := s.boot
		all, err := s.contractJars(ctx, pc, pacts)
		if err != nil {
			return err
		}
		if len(all) == 0 {
			what := "a golden master"
			if pacts {
				what = "a pact"
			}
			return engine.Skip("no seed build pins " + what)
		}
		b.Docker.EnsureVolume(ctx, SeedSeedRepoVolume, pc.Log)
		b.Docker.EnsureVolume(ctx, SeedMavenCacheVolume, pc.Log)
		paths := make([]string, 0, len(all))
		for _, jar := range all {
			paths = append(paths, jar.repositoryPath())
		}
		held := s.fileRegistryHolds(ctx, paths)
		var wanted []seedContractJar
		for _, jar := range all {
			there := seedContains(held, jar.repositoryPath())
			state := "to seed"
			if there {
				state = "held"
			}
			pc.Log("  " + jar.ArtifactID + " " + jar.Version + " (" + model.Repo(jar.Repository) + " " +
				jar.Ref + ") — file registry: " + state)
			if !there {
				wanted = append(wanted, jar)
			}
		}
		if len(wanted) == 0 {
			return engine.Skip("the file registry holds all " + strconv.Itoa(len(all)))
		}
		cid, err := s.create(ctx, pc, seedTemporary("maven:3.9-eclipse-temurin-25").
			User("root").Entrypoint("sh").
			Volume(SeedSeedRepoVolume+":/repo").Volume(SeedMavenCacheMount).
			Args("-c", seedContractScript(wanted)))
		if err != nil {
			return err
		}
		exports := filepath.Join(b.State.SrcDir, ".exports")
		if err := os.MkdirAll(exports, 0o755); err != nil {
			return err
		}
		for _, jar := range wanted {
			if err := s.packContract(ctx, pc, jar, cid, exports); err != nil {
				return err
			}
		}
		failure := "packing the golden masters failed"
		if pacts {
			failure = "packing the pacts failed"
		}
		if err := s.startAndReap(ctx, pc, cid, failure); err != nil {
			return err
		}
		pc.Note(strconv.Itoa(len(wanted)) + " of " + strconv.Itoa(len(all)))
		return nil
	}}
}

// packContract archives one jar's directory and copies it into the container; the tar is deleted
// whatever happens (the Java finally).
func (s *seedPhases) packContract(ctx context.Context, pc engine.PhaseContext, jar seedContractJar,
	cid, exports string) error {
	b := s.boot
	tar := filepath.Join(exports, jar.ArtifactID+"@"+jar.Version+".tar")
	defer os.Remove(tar)
	if err := Must(b.Git.Archive(ctx, b.State.RepoDir(jar.Repository), jar.Ref, jar.directory(), tar, pc.Log),
		"archiving "+jar.directory()+"/ of "+model.Repo(jar.Repository)+" "+jar.Ref+" failed"); err != nil {
		return err
	}
	return Must(b.Docker.CopyIn(ctx, tar, cid, jar.archive(), 10*time.Minute, pc.Log),
		"copying "+jar.ArtifactID+" "+jar.Version+" in failed")
}

// seedContractScript is one jar per contract, packed from its unpacked archive, deployed into the
// file repository.
//
// THE LAYOUT IS THE PLATFORM PACKAGER'S (ContractPackager.jar): the kind's root directory as an
// entry, then a golden-masters tree whole or one provider's pact files, with a manifest. THE POM IS
// TOO (ContractPackager.pom): the coordinate, jar, and the description — which is what the deploy
// plugin generates from -DgeneratePom.description, beside the checksums and metadata a Maven client
// expects.
//
// NO SETTINGS AT ALL: the plugin comes from Maven Central direct, and the target is a file url,
// which takes no credential.
func seedContractScript(jars []seedContractJar) string {
	var script strings.Builder
	script.WriteString("set -eu\n")
	for _, jar := range jars {
		file := "/tmp/" + jar.ArtifactID + "-" + jar.Version + ".jar"
		script.WriteString("mkdir -p " + jar.tree() + " && tar -xf " + jar.archive() + " -C " + jar.tree() + "\n")
		if jar.pacts() {
			pack := "/tmp/pack/" + jar.ArtifactID + "@" + jar.Version
			script.WriteString("mkdir -p " + pack + "/pacts\n" +
				"find " + jar.tree() + "/pacts -maxdepth 1 -type f" +
				" -name '?*_" + jar.Provider + ".json'" +
				" -exec cp {} " + pack + "/pacts/ \\;\n" +
				"ls " + pack + "/pacts | grep -q . || { echo '" +
				jar.ArtifactID + " " + jar.Version +
				": no pacts/*_" + jar.Provider +
				".json to pack' >&2; exit 1; }\n" +
				"jar cf " + file + " -C " + pack + " pacts\n")
		} else {
			script.WriteString("test -d " + jar.tree() + "/golden-masters\n" +
				"jar cf " + file + " -C " + jar.tree() + " golden-masters\n")
		}
		script.WriteString("mvn -B -ntp" +
			" org.apache.maven.plugins:maven-deploy-plugin:3.1.2:deploy-file" +
			" -Dfile=" + file +
			" -DgroupId=eu.wohlben.qits -DartifactId=" + jar.ArtifactID +
			" -Dversion=" + jar.Version + " -Dpackaging=jar" +
			" '-DgeneratePom.description=" +
			strings.ReplaceAll(jar.Description, "'", "") + "'" +
			SeedMavenRepoLocal +
			" -DrepositoryId=seed -Durl=file:///repo" +
			"\n")
	}
	return script.String()
}
