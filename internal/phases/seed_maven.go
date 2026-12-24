//go:build port_seed

package phases

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-integrations-golib/docker"
)

// --- the first-boot dependency cycle ------------------------------------------------------------

// mavenSeed is the phase maven-seed.
//
// qits-artifacts consumes qits libraries while also being the Maven registry that owns them in
// steady state. The cycle is broken with a bootstrap-owned file repository, the
// SeedSeedRepoVolume volume: a directory in Maven's own layout, written by
// `mvn deploy … file:///repo` and read by every seed image build as a named context. No server
// stands in front of it.
//
// THE BYTE-PLANE SPLIT MADE THIS PHASE CARRY SEVERAL LIBRARIES INSTEAD OF ONE, and that is not a
// widening for its own sake: qits-artifacts, qits-platform-mirror and qits-githost are built out of
// qits-blobstore and qits-registries, and all three of their seed images are built before anything
// of this platform can publish a jar. A seed build resolving a library the file repository does not
// hold fails minutes in, naming a version nobody ever deployed.
//
// THE FILE REPOSITORY HOLDS EVERY QITS JAR A SEED IMAGE COULD ASK FOR, WHATEVER THE PLAN'S ORDER
// IS. Every seed image resolves from it and from nothing else of this platform — the store is
// filled from it, by store-seed, for the release replays of phase 4, not for the seed builds.
//
// ONE CONTAINER, ONE DEPLOY PER ENTRY, IN THE ORDER SeedSeedLibraries SPELLS. `mvn deploy`
// installs into the local repository on its way out, so qits-registries resolves the qits-db-core
// the line above it just built — which is the whole reason these are not one container each. The
// other side of that: a library built before the qits jar it depends on resolves nothing local and
// fails naming the jar. Read the poms before moving a line.
//
// That local repository is now SeedMavenCacheVolume, kept across runs so Central is not re-read
// every bootstrap — and the script starts by deleting this platform's own group out of it, so what
// one line hands the next is always this run's bytes. SeedMavenPurgeQits says why that is not
// optional.
//
// EVERY ENTRY IS PUBLISHED AT EVERY VERSION THE ESTATE STILL PINS, NOT ONLY AT THE CHECKOUT'S.
// Consumer poms name library versions in root-pom properties and those properties lag by hours or
// weeks; on the live platform that is harmless, because the store holds every version ever
// released. Here it is the boot: one lagging pin used to end this phase minutes in, naming a
// version nothing had published. platform.PinnedVersions closes the set and seedSeedTree says
// where each version's source is put.
func (s *seedPhases) mavenSeed() engine.Phase {
	return engine.Phase{ID: "maven-seed", Title: "seed the qits libraries for the first byte-plane image builds",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := s.boot
			// Deployed again on every worker start: a deploy over an existing coordinate in a file
			// repository simply rewrites it, and this run's bytes are the ones the seed images have
			// to build against.
			b.Docker.EnsureVolume(ctx, SeedSeedRepoVolume, pc.Log)
			b.Docker.EnsureVolume(ctx, SeedMavenCacheVolume, pc.Log)
			// THE PINS, READ BEFORE THE FIRST TREE IS COPIED. What the estate still asks for
			// decides how many trees this container holds, so the closure is the script's own
			// input rather than something checked afterwards.
			pinned, err := b.PinnedVersions(ctx, pc)
			if err != nil {
				return err
			}
			extra := map[string][]string{}
			for _, library := range SeedSeedLibraries {
				extra[library] = pinned.ExtraVersions(library)
			}
			cid, err := s.create(ctx, pc, seedTemporary("maven:3.9-eclipse-temurin-25").
				User("root").Entrypoint("sh").
				Volume(SeedSeedRepoVolume+":/repo").Volume(SeedMavenCacheMount).
				Args("-c", seedSeedScript(extra)))
			if err != nil {
				return err
			}
			for _, library := range SeedSeedLibraries {
				repo := model.Repo(library)
				for _, version := range extra[library] {
					if err := s.copyTag(ctx, pc, library, version, cid, seedSeedTree(library, version)); err != nil {
						return err
					}
				}
				pc.Log("  " + repo + " -> " + seedSeedTree(library, ""))
				if err := Must(b.Docker.CopyIn(ctx, b.State.RepoDir(library)+"/.", cid,
					seedSeedTree(library, ""), 30*time.Minute, pc.Log),
					"copying "+repo+" in failed"); err != nil {
					return err
				}
			}
			if err := s.startAndReap(ctx, pc, cid, "the qits library seed failed"); err != nil {
				return err
			}
			pc.Note("file repository " + SeedSeedRepoVolume + " filled")
			return nil
		}}
}

// --- the coordinates a seed image's poms pin -----------------------------------------------------

// mavenPreflight is that EVERY QITS COORDINATE A SEED IMAGE'S POMS PIN IS IN THE FILE REPOSITORY,
// OR THE PHASE STOPS WITH THE WHOLE LIST. platform.MavenPins reads the checkout's working tree —
// the tree the build copies — every scope, versions resolved; ONE throwaway container asks the
// volume for all of them. A version the reader cannot resolve is warned about rather than refused:
// it is the build's to resolve, and a guess here would be a false stop.
func (s *seedPhases) mavenPreflight(ctx context.Context, pc engine.PhaseContext, name, repo string) error {
	poms, err := seedWorkingPoms(repo)
	if err != nil {
		return err
	}
	pins := platform.ReadMavenPins(poms)
	for _, unresolved := range pins.Unresolved {
		pc.Warn("qits-" + name + " pins " + unresolved + " at a version this boot cannot " +
			"resolve — the build will ask the file repository for it as Maven reads it")
	}
	if len(pins.Dependencies) == 0 {
		pc.Log("  no qits coordinate pinned")
		return nil
	}
	var paths []string
	for _, coordinate := range pins.Dependencies {
		if !seedContains(paths, coordinate.RepositoryPath()) {
			paths = append(paths, coordinate.RepositoryPath())
		}
	}
	held, err := s.fileRegistryProbe(ctx, paths)
	if err != nil {
		return err
	}
	if refusal, refused := seedPreflightRefusal(name, pins.Dependencies, held); refused {
		return errors.New(refusal)
	}
	pc.Log("  all " + strconv.Itoa(len(paths)) + " qits coordinates qits-" + name + " pins are in " +
		SeedSeedRepoVolume)
	return nil
}

// seedPreflightRefusal is why a seed image cannot be built out of the file repository — every
// pinned coordinate it lacks, with the pom and scope that pin it — or false when it holds them all.
func seedPreflightRefusal(name string, pinned []platform.MavenCoordinate, held []string) (string, bool) {
	var missing []string
	for _, coordinate := range pinned {
		if seedContains(held, coordinate.RepositoryPath()) {
			continue
		}
		line := "  " + coordinate.GAV()
		if coordinate.Type != "jar" {
			line += ":" + coordinate.Type
		}
		if coordinate.Classifier != "" {
			line += ":" + coordinate.Classifier
		}
		missing = append(missing, line+" ("+coordinate.Scope+", "+coordinate.Pom+")")
	}
	if len(missing) == 0 {
		return "", false
	}
	return "qits/" + name + " cannot be built: " + strconv.Itoa(len(missing)) + " of the qits " +
		"coordinates its poms pin are not in the " + SeedSeedRepoVolume + " file " +
		"repository, and a seed build resolves them from nothing else. No phase before " +
		"this one produced them — a pom pins a coordinate the seed does not know how to " +
		"make yet:\n" + strings.Join(missing, "\n"), true
}

// fileRegistryProbe is which of these paths the file repository holds — fileRegistryHolds, except
// that a probe that could not run stops the phase instead of answering "none": a preflight that
// read a docker failure as every jar missing would name the wrong problem.
func (s *seedPhases) fileRegistryProbe(ctx context.Context, storePaths []string) ([]string, error) {
	command, err := seedFileRegistryProbeCommand(storePaths)
	if err != nil {
		return nil, err
	}
	result := s.boot.Docker.Run(ctx, proc.CmdOf(command).WithCaptureLimit(len(storePaths)+100), nil)
	if !result.OK() {
		return nil, errors.New("asking the " + SeedSeedRepoVolume + " volume for " +
			strconv.Itoa(len(storePaths)) + " coordinates failed\n" + result.TailText(20))
	}
	return seedNonBlankLines(result), nil
}

// seedNonBlankLines is what a probe echoed: each captured line stripped, blank ones dropped.
func seedNonBlankLines(result proc.ProcessResult) []string {
	var lines []string
	for _, line := range result.Captured {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// seedFileRegistryProbeCommand is ONE container for every path: a `test -f` each, the held ones
// echoed.
func seedFileRegistryProbeCommand(storePaths []string) ([]string, error) {
	var script strings.Builder
	for _, path := range storePaths {
		script.WriteString("[ -f '/repo/" + path + "' ] && echo '" + path + "'\n")
	}
	script.WriteString("exit 0\n")
	return platform.DockerHostRunArgv(docker.HostRunRemovedSpec("maven:3.9-eclipse-temurin-25").
		Volume(SeedSeedRepoVolume + ":/repo:ro").
		Entrypoint("sh").
		Args("-c", script.String()).
		Build())
}

// --- what the seed builds resolve ---------------------------------------------------------------

// seedMavenModuleArgs is the maven arguments that build ONE module of a repository, or none when
// the whole repository is deployed.
func seedMavenModuleArgs(repoName string) string {
	module := model.MavenModule(repoName)
	if module == "" {
		return ""
	}
	return " -pl " + module + " -am"
}

// seedSeedTree is WHERE ONE VERSION OF ONE LIBRARY'S SOURCE SITS INSIDE A MAVEN CONTAINER. The
// checkout itself is /src-<library> (version ""); a version somebody still pins is exported beside
// it under its own name, so one container holds every tree it has to build and the script can name
// them without knowing how they got there.
func seedSeedTree(library, version string) string {
	if version == "" {
		return "/src-" + library
	}
	return "/src-" + library + "@" + version
}

// seedSeedTrees is every tree of one library, in build order: the pinned versions oldest first,
// the checkout last. Oldest first because `mvn deploy` installs locally on its way out — a pinned
// version that another pinned version of the same library depends on has to be in the local
// repository already — and the checkout last because it is what everything else prefers.
func seedSeedTrees(library string, pinned []string) []string {
	var trees []string
	for _, version := range pinned {
		trees = append(trees, seedSeedTree(library, version))
	}
	return append(trees, seedSeedTree(library, ""))
}

// seedSeedScript is one container, every seed library at every version anything still pins, into
// the file repository at /repo.
//
// pinned is the extra versions per library — platform.PinnedVersions.ExtraVersions.
func seedSeedScript(pinned map[string][]string) string {
	var script strings.Builder
	script.WriteString("set -eu\n" + SeedMavenPurgeQits)
	for _, library := range SeedSeedLibraries {
		for _, tree := range seedSeedTrees(library, pinned[library]) {
			script.WriteString("cd " + tree +
				" && mvn -B -ntp deploy -DskipTests" +
				seedMavenModuleArgs(library) +
				SeedMavenRepoLocal +
				SeedSeedRepositoryURL +
				" -DaltDeploymentRepository=seed::default::file:///repo\n")
		}
	}
	return script.String()
}

// SeedSeedRepositoryURL is WHERE A maven-seed BUILD RESOLVES THE PLATFORM'S JARS THAT ARE NOT IN
// ITS LOCAL REPOSITORY YET: THE FILE REPOSITORY IT DEPLOYS INTO, NEVER THE LIVE REGISTRY. Every
// library's root pom declares the qits-maven repository as ${qits.maven.repository.url},
// defaulting to https://registry.qits.wohlben.eu/…; a user property wins over it. What the
// libraries resolve that they did not build themselves is the golden masters their contracts kits
// compile against, which seed-golden-masters put there first.
const SeedSeedRepositoryURL = " -Dqits.maven.repository.url=file:///repo"

// --- the pins of a pom, and where a jar sits in a repository -------------------------------------

// SeedQitsGroupPath is the Maven group every qits library is published under, as a path.
const SeedQitsGroupPath = "eu/wohlben/qits"

// seedProtocolPin is THE VERSION OF ONE JAR A ROOT POM PINS — the value of a property such as
// SeedCliPin. Refusals name owner.
//
// It stops the boot rather than answering "", and says which of the three things is wrong: the
// property is gone, it names a snapshot, or it is a reference to something else. A cold boot can
// only publish what a release tag holds, so anything that is not a plain released version is a
// seed image that fails ten minutes later on a coordinate nobody can name.
func seedProtocolPin(pom, property, owner string) (string, error) {
	quoted := regexp.QuoteMeta(property)
	pin := regexp.MustCompile(`<` + quoted + `>\s*([^<]*?)\s*</` + quoted + `>`).FindStringSubmatch(pom)
	if pin == nil || strings.TrimSpace(pin[1]) == "" {
		return "", errors.New(owner + "'s root pom carries no <" + property +
			"> — this boot does not know which protocol jar its image builds against")
	}
	version := pin[1]
	if strings.HasSuffix(version, "-SNAPSHOT") || strings.Contains(version, "$") {
		return "", errors.New(owner + " pins <" + property + "> to " + version +
			", which is not a released version. A bootstrap publishes the jar from its " +
			"release tag and nothing else — release the protocol, bump the pin and rerun")
	}
	return version, nil
}

// seedProtocolStorePath is where one released jar sits in a Maven repository, relative to its
// root.
func seedProtocolStorePath(artifactID, version string) string {
	return SeedQitsGroupPath + "/" + artifactID + "/" + version + "/" + artifactID + "-" + version + ".jar"
}
