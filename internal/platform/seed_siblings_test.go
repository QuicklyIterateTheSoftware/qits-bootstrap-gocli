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
// THE CASES ARE SPLIT BY PACKAGE. The ones that hand the files to methods of SeedPhases (the
// sources of every build it names, maven-seed, every seed image, the stack file, the step and train
// images, the toolchain, the runner, the workspace side and the store seed) are in internal/phases,
// TestSeedSiblings in seed_siblings_test.go, the one that needs PipelinePhases too included. The cases that need only the model, the
// estate and this package run here. The Java file keeps no known-gap list; neither does this one.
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

	s.check(t, "sources", "", "nothing of the retired repositories", s.retired)
	s.check(t, "sources", "", "the declarations of every repository", func() error { return deriveErr })
	s.check(t, "applications", "", "the deployments.yml of every deployable", s.applications)
	s.check(t, "seed-githost-storage", model.Githost, GithostDeclarationPath, s.githostStorage)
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

// retired: a repository that is being archived is in the wrapper today and gone tomorrow, and
// this run is the same (qits-4858): the sources directory does not hold it, and the phases read
// every repository out of that directory. The two libraries went the same way (qits-4978), and so
// did the Java bootstrap's three repositories (qits-4295). Named
// here, not asked of the model, which decides it.
func (s *seedSiblings) retired() error {
	if s.estate == nil {
		return errors.New("the estate is not derived")
	}
	retired := map[string]bool{"qits-system-runner-daemon": true, "qits-runner-javalib": true,
		"qits-eventstream-javalib": true, "qits-userflows-javalib": true,
		// The Java bootstrap and its two libraries, retired by this Go port (qits-4295).
		"qits-bootstrap-cli": true, "qits-bootstrap-javalib": true, "qits-containers-javalib": true,
		// qits-system, its Go runner and library, retired (qits-5922, qits-5346).
		"qits-system-goservice": true, "qits-system-runner-godaemon": true, "qits-system-golib": true}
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
