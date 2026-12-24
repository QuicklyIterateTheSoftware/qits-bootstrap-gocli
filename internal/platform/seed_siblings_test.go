package platform

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/estate"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// TestSeedSiblings is every file of another repository that a seed reads, read for real
// (qits-4728): qits-bootstrap-cli's phases/SeedSiblingsTest. The other tests read copies, so a file
// that moves in its own repository breaks the next bootstrap and no test. This one hands the real
// files to the methods the phases call.
//
//	QITS_SEED_SIBLINGS=<wrapper checkout> go test ./internal/platform/ -run TestSeedSiblings -v
//
// The directory is a checkout of qits-qits: its .gitmodules, and each submodule checked out with
// its tags at the path declared there. Without the variable nothing is checked and the test is
// skipped, because a lone clone has no siblings. With it, a repository that is not there is a
// failure. The Java CLI's .config/qits/release-steps.yml runs its twin in the release gate on
// every sibling's main.
//
// One subtest per seed, so one run reports every break. A failure names the seed, the repository
// and the file. No docker: what a build does with a good Dockerfile stays a real bootstrap's to
// prove.
//
// THE PORT IS PARTIAL, and says so case by case. Most cases hand the files to methods of
// SeedPhases, PipelinePhases and Boot (phases/), which are not ported yet; each such case is here
// under its Java name and skips, naming the phase method it waits for, so the agent that ports the
// phases fills it in rather than inventing the list again. The cases that need only the model,
// the estate and this package run. The Java file keeps no known-gap list; neither does this one.
func TestSeedSiblings(t *testing.T) {
	siblings := os.Getenv(seedSiblingsVariable)
	if strings.TrimSpace(siblings) == "" {
		t.Skip("no siblings to read. Run it with " + seedSiblingsVariable +
			"=<a qits-qits checkout with its submodules and their tags>")
	}
	wrapper, err := filepath.Abs(siblings)
	if err != nil {
		t.Fatal(err)
	}
	s := &seedSiblings{wrapper: filepath.Clean(wrapper), modules: estate.GitModulesOf(wrapper)}
	if s.modules.IsEmpty() {
		t.Fatalf("%s declares no submodules", wrapper)
	}
	derived, deriveErr := estate.DeriveEstate(estate.WorkingTree(s.wrapper))
	s.estate = derived

	// SeedPhases.namedBuilds is not ported: every source repository of the estate stands in for
	// the builds it names, which are a subset of them.
	if s.estate != nil {
		for _, name := range s.estate.SourceRepos() {
			name := name
			s.check(t, "sources", name, estate.GitModulesFile, func() error { return s.declared(name) })
		}
	}
	s.check(t, "sources", "", "nothing of the retired repositories", s.retired)
	s.check(t, "sources", "", "the declarations of every repository", func() error { return deriveErr })
	s.check(t, "applications", "", "the deployments.yml of every deployable", s.applications)
	s.pending(t, "maven-seed", "", "pom.xml", "SeedPhases.SEED_LIBRARIES and Boot.pinnedVersions")
	for _, image := range model.Core {
		s.pending(t, "seed-image-"+image, image, model.DockerfilePath(image), "SeedPhases.seedImageDockerfile")
		if model.GoSeedImage(image) {
			s.pending(t, "seed-image-"+image, image, "go.mod", "SeedPhases.goSeedModules and goSource")
		}
		// The database has a deployments.yml and is no application of the stack, and the
		// deploy-only ones get every setting from the deployer.
		if image != "oci-postgresql" && !model.SeedDeployOnly[image] {
			s.pending(t, "compose-file", image, ".config/qits/deployments.yml", "SeedPhases.tokens")
		}
	}
	s.check(t, "seed-githost-storage", model.Githost, GithostDeclarationPath, s.githostStorage)
	s.pending(t, "step-image-*", "oci", "<image>/Dockerfile", "SeedPhases.STEP_IMAGES and stepImageDockerfile")
	s.pending(t, "step-image-release-tools", "oci", "the release tools' Dockerfile", "SeedPhases.releaseToolsDockerfile")
	s.pending(t, "seed-image-release-pinned", model.Release, "the older releases the train pins", "SeedPhases.pinnedReleases")
	s.pending(t, "images-publish", "", "the platform images the train's Dockerfiles pin", "SeedPhases.trainImagePins and PipelinePhases.storeImages")
	s.pending(t, "seed-toolchain", "mirror-node-daemon", "docker/Dockerfile", "SeedPhases.toolchainScript")
	s.pending(t, "system-runner-image", "system", "the runner pin", "SeedPhases.systemRunnerVersion and systemRunnerDockerfile")
	s.pending(t, "system-runner-image", "system-runner-godaemon", "its newest release", "SeedPhases.systemRunnerDockerfile")
	s.pending(t, "seed-image-mirror-node", "mirror-node-daemon", "docker/Dockerfile", "SeedPhases.mirrorNodeVersions and qitsCliDockerfile")
	s.pending(t, "workspace image pin", model.Workspaces, "the workspace image file", "SeedPhases.workspaceImagePin")
	s.pending(t, "workspace image pin", model.Projects, "the workspace image file", "SeedPhases.projectsWorkspaceImagePin")
	s.pending(t, "seed-qits-cli", "platform-access-monorepo", "docker/Dockerfile", "SeedPhases.workspaceImages and qitsGoCliDockerfile")
	s.pending(t, "seed-qits-cli", "platform-access-monorepo", "go.mod", "SeedPhases.workspaceImages and goSource")
	s.pending(t, "seed-node-browser-base", "oci", "the browser base's Dockerfile", "SeedPhases.browserBaseDockerfile")
	s.pending(t, "seed-workspace-base", "oci-workspace", "Dockerfile", "SeedPhases.workspaceBaseDockerfile and cliPin")
	s.pending(t, "seed-workspace", model.WorkspaceDaemon, "the workspace Dockerfile", "SeedPhases.workspaceDockerfile")
	s.pending(t, "seed-workspace", model.WorkspaceDaemon, "go.mod", "SeedPhases.workspaceImages and goSource")
	s.pending(t, "store-seed", "", "the golden masters and pacts of every pom.xml", "SeedPhases.contractPoms and seedReactors")
	s.pending(t, "deployment-settings", "", "the prefix of the platform's Go modules", "SeedPhases.readSourceNames (goMods)")
	s.pending(t, "deployment-settings", "", "the application of every row", "SeedPhases.readSourceNames (goMods)")
	s.pending(t, "store-seed", "", "the Go modules of every go.mod", "SeedPhases.goPins and goModule")
	s.pending(t, "store-seed", "", "the public release tags of those modules", "SeedPhases.goSource and PublicTags")
	s.pending(t, "store-seed", "", "the @qits packages of every package-lock.json", "SeedPhases.npmPins and npmSources")
	s.pending(t, "store-seed", "", "the tarballs of those packages", "SeedPhases.npmSources and npmDocument")
}

// seedSiblingsVariable has no QITS_ prefix in the Java property's spirit (seed.siblings): it names
// a test input, not a setting of the program.
const seedSiblingsVariable = "QITS_SEED_SIBLINGS"

type seedSiblings struct {
	wrapper string
	modules estate.GitModules
	estate  *estate.Estate
}

// check is one subtest. A failure says which seed, which repository and which file, then what is
// wrong.
func (s *seedSiblings) check(t *testing.T, seed, name, file string, check func() error) {
	what := seedSiblingsWhat(seed, name, file)
	t.Run(what, func(t *testing.T) {
		if err := check(); err != nil {
			var missing *os.PathError
			if errors.As(err, &missing) && errors.Is(err, os.ErrNotExist) {
				t.Fatalf("%s: there is no %s", what, missing.Path)
			}
			t.Fatalf("%s: %v", what, err)
		}
		t.Log("ok      " + what)
	})
}

// pending is a case of the Java test whose code is a phase not ported yet.
func (s *seedSiblings) pending(t *testing.T, seed, name, file, waitsFor string) {
	t.Run(seedSiblingsWhat(seed, name, file), func(t *testing.T) {
		t.Skip("not ported yet: it reads the files through " + waitsFor + ", which is phases code")
	})
}

func seedSiblingsWhat(seed, name, file string) string {
	what := seed + ": "
	if name != "" {
		what += model.Repo(name) + " "
	}
	return what + file
}

// checkout is where the wrapper holds a repository: the path its .gitmodules declares.
func (s *seedSiblings) checkout(name string) (string, bool) {
	path, ok := s.modules.Path(model.Repo(name))
	if !ok {
		return "", false
	}
	return filepath.Join(s.wrapper, path), true
}

func (s *seedSiblings) declared(name string) error {
	repository := model.Repo(name)
	dir, ok := s.checkout(name)
	if !ok {
		return fmt.Errorf("the wrapper declares no submodule %s, and a bootstrap builds from it", repository)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return fmt.Errorf("%s is declared and %s holds no checkout", repository, dir)
	}
	return nil
}

// retired: a repository that is being archived is in the wrapper today and gone tomorrow, and
// this run is the same (qits-4858): the sources directory does not hold it, and the phases read
// every repository out of that directory. The two libraries went the same way (qits-4978). Named
// here, not asked of the model, which decides it.
func (s *seedSiblings) retired() error {
	if s.estate == nil {
		return errors.New("the estate is not derived")
	}
	retired := map[string]bool{"qits-system-runner-daemon": true, "qits-runner-javalib": true,
		"qits-eventstream-javalib": true, "qits-userflows-javalib": true}
	var read []string
	for _, name := range s.estate.SourceRepos() {
		if retired[model.Repo(name)] {
			read = append(read, model.Repo(name))
		}
	}
	if len(read) > 0 {
		return errors.New("a bootstrap still clones " + strings.Join(read, ", "))
	}
	return nil
}

// applications: every deployable is seeded and waited for under the application it declares
// (qits-4789). Every one that differs is named, not only the first.
func (s *seedSiblings) applications() error {
	if s.estate == nil {
		return errors.New("the estate is not derived")
	}
	var differing []string
	for _, name := range s.estate.Deploys() {
		if declared := s.estate.Application(name); declared != model.Application(name) {
			differing = append(differing, model.Repo(name)+" declares "+declared+
				" and the model says "+model.Application(name))
		}
	}
	if len(differing) > 0 {
		return errors.New(strings.Join(differing, "; "))
	}
	return nil
}

// githostStorage is SeedPhases.githostDeclaration().requireSeedApplication(): the seed git host is
// started with the storage it declares.
func (s *seedSiblings) githostStorage() error {
	dir, ok := s.checkout(model.Githost)
	if !ok {
		return fmt.Errorf("the wrapper declares no submodule %s", model.Repo(model.Githost))
	}
	file := filepath.Join(dir, GithostDeclarationPath)
	content, err := os.ReadFile(file)
	if err != nil {
		return fmt.Errorf("cannot read %s: the seed git host is started with the storage it declares: %w", file, err)
	}
	declaration, err := ParseGithostDeclaration(string(content), model.Repo(model.Githost))
	if err != nil {
		return err
	}
	_, err = declaration.RequireSeedApplication()
	return err
}
