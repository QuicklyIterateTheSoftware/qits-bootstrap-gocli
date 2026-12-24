package phases

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/estate"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/graph"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// TestSeedSiblings is EVERY FILE OF ANOTHER REPOSITORY THAT A SEED READS, READ FOR REAL
// (qits-4728): the SeedPhases cases of qits-bootstrap-cli's phases/SeedSiblingsTest. The other
// tests read copies, so a file that moves in its own repository breaks the next bootstrap and no
// test. This one hands the real files to the methods the phases call.
//
//	QITS_SEED_SIBLINGS=<wrapper checkout> go test -tags port_seed ./internal/phases/ -run TestSeedSiblings -v
//
// The directory is a checkout of qits-qits: its .gitmodules, and each submodule checked out with
// its tags at the path declared there. Without the variable nothing is checked and the test is
// skipped, because a lone clone has no siblings. With it, a repository that is not there is a
// failure.
//
// One subtest per seed, so one run reports every break. A failure names the seed, the repository
// and the file. No docker: what a build does with a good Dockerfile stays a real bootstrap's to
// prove. The cases that need only the model, the estate and the platform package are in
// internal/platform's TestSeedSiblings.
func TestSeedSiblings(t *testing.T) {
	r := seedSibStand(t)
	if r == nil {
		return
	}
	names := seedSibKeys(seedNamedBuilds())
	for _, name := range names {
		name := name
		r.check(t, "sources", name, estate.GitModulesFile, func() error { return r.declared(name) })
	}
	for _, library := range SeedSeedLibraries {
		library := library
		r.check(t, "maven-seed", library, platform.MavenRootPom, func() error { return r.library(library) })
	}
	for _, image := range model.Core {
		image := image
		r.check(t, "seed-image-"+image, image, model.DockerfilePath(image), func() error {
			_, err := seedSeedImageDockerfile(image, r.b.State.RepoDir(image))
			return err
		})
		if model.GoSeedImage(image) {
			r.check(t, "seed-image-"+image, image, "go.mod", func() error {
				modules, err := seedGoSeedModules(r.b.State.RepoDir(image))
				if err != nil {
					return err
				}
				return r.goSources(modules)
			})
		}
		// The database has a deployments.yml and is no application of the stack, and the
		// deploy-only ones get every setting from the deployer.
		if image != "oci-postgresql" && !model.SeedDeployOnly[image] {
			r.check(t, "compose-file", image, graph.DeploymentsPath, func() error { return r.stackSettings(image) })
		}
	}
	for _, image := range SeedStepImages {
		image := image
		r.check(t, "step-image-"+image, "oci", image+"/Dockerfile", func() error {
			_, err := seedStepImageDockerfile(r.b.State.RepoDir("oci"), image)
			return err
		})
	}
	r.check(t, "step-image-release-tools", "oci", SeedReleaseToolsDockerfile, func() error {
		_, err := seedReleaseToolsDockerfile(r.b.State.RepoDir("oci"))
		return err
	})
	r.check(t, "seed-image-release-pinned", model.Release, "the older releases the train pins", r.pinnedReleases)
	r.check(t, "images-publish", "", "the platform images the train's Dockerfiles pin", r.trainImages)
	r.check(t, "seed-toolchain", SeedMirrorNodeDaemon, SeedToolchainDockerfile, func() error {
		wanted, err := r.s.toolchainWanted(r.ctx)
		if err != nil || !wanted {
			return err
		}
		tarballs, err := r.toolchain()
		if err != nil {
			return err
		}
		seedToolchainScript(tarballs)
		return nil
	})
	r.check(t, "system-runner-image", "system", SeedSystemPinsFile, func() error {
		version, err := seedSystemRunnerVersion(r.b)
		if err != nil {
			return err
		}
		return r.goDaemon(SeedSystemRunnerRepo, version)
	})
	r.check(t, "system-runner-image", SeedSystemRunnerRepo, "its newest release", func() error {
		return r.newestGoDaemon(SeedSystemRunnerRepo)
	})
	r.check(t, "seed-image-mirror-node", "system", SeedSystemPinsFile, func() error {
		return r.s.checkMirrorNodePins(r.ctx, &recorder{}, r.b.State.SourceRepos())
	})
	r.check(t, "seed-image-mirror-node", "", "the node mirror qits-system pins", r.mirrorNode)
	r.check(t, "seed-image-mirror-node", SeedGoMirrorNodeDaemon, "its newest release", func() error {
		if !r.b.State.WrapperDeclares(SeedGoMirrorNodeDaemon) {
			return nil // The check above fails when qits-system pins it.
		}
		return r.newestGoDaemon(SeedGoMirrorNodeDaemon)
	})
	r.check(t, "workspace image pin", model.Workspaces, SeedGoWorkspaceImageFile, func() error {
		file, err := r.read(model.Workspaces, SeedGoWorkspaceImageFile)
		if err != nil {
			return err
		}
		_, err = seedWorkspaceImagePin(model.Workspaces, file)
		return err
	})
	r.check(t, "workspace image pin", model.Projects, SeedGoWorkspaceImageFile, func() error {
		file, err := r.read(model.Projects, SeedGoWorkspaceImageFile)
		if err != nil {
			return err
		}
		_, err = seedProjectsWorkspaceImagePin(file)
		return err
	})
	r.check(t, "seed-qits-cli", "platform-access-monorepo", "docker/Dockerfile", r.qitsCli)
	r.check(t, "seed-qits-cli", "platform-access-monorepo", "go.mod", r.qitsCliModules)
	r.check(t, "seed-node-browser-base", "oci", SeedBrowserBaseDockerfile, r.browserBases)
	r.check(t, "seed-workspace-base", "oci-workspace", "Dockerfile", r.workspaceBases)
	r.check(t, "seed-workspace", model.WorkspaceDaemon, SeedWorkspaceDockerfile, r.workspaces)
	r.check(t, "seed-workspace", model.WorkspaceDaemon, "go.mod", r.workspaceModules)
	r.check(t, "store-seed", "", "the golden masters and pacts of every pom.xml", r.mavenContracts)
	r.check(t, "deployment-settings", "", "the prefix of the platform's Go modules", r.goModulePrefix)
	r.check(t, "deployment-settings", "", "the application of every row", r.settingsApplications)
	r.check(t, "store-seed", "", "the Go modules of every go.mod", r.goStore)
	r.check(t, "store-seed", "", "the public release tags of those modules", r.publicTags)
	r.check(t, "store-seed", "", "the @qits packages of every package-lock.json", r.npmStore)
	r.check(t, "store-seed", "", "the tarballs of those packages", r.npmTarballs)
}

// seedSibRun is the boot the cases stand on, and the directory they may write in.
type seedSibRun struct {
	wrapper string
	temp    string
	b       *Boot
	s       *seedPhases
	ctx     context.Context
}

// seedSibStand is A BOOT STANDING ON THE SIBLINGS, or nil (and the test skipped) without them. Its
// sources directory holds one checkout per repository, under the repository's name, so here it is
// links into the wrapper: nothing is copied, and the phases' own methods find the files where they
// always do. The links are in the test's own directory, which the test removes.
func seedSibStand(t *testing.T) *seedSibRun {
	siblings := os.Getenv("QITS_SEED_SIBLINGS")
	if strings.TrimSpace(siblings) == "" {
		t.Skip("no siblings to read. Run it with QITS_SEED_SIBLINGS" +
			"=<a qits-qits checkout with its submodules and their tags>")
		return nil
	}
	wrapper, err := filepath.Abs(siblings)
	if err != nil {
		t.Fatal(err)
	}
	temp := t.TempDir()
	sources := filepath.Join(temp, "src")
	if err := os.MkdirAll(sources, 0o755); err != nil {
		t.Fatal(err)
	}
	b := NewBoot(testConfig(t, map[string]string{"QITS_DOMAIN": "example.org",
		"QITS_PUBLIC_IP": "203.0.113.7", "QITS_SRC": sources}), testRunLog(t))
	b.State.WrapperDir = filepath.Clean(wrapper)
	b.State.SrcDir = sources
	for _, name := range b.State.SourceRepos() {
		if err := os.Symlink(b.State.WrapperCheckout(name), b.State.RepoDir(name)); err != nil {
			t.Fatal(err)
		}
	}
	return &seedSibRun{wrapper: b.State.WrapperDir, temp: temp, b: b, s: newSeedPhases(b),
		ctx: context.Background()}
}

// check is one subtest. A failure says which seed, which repository and which file, then what is
// wrong.
func (r *seedSibRun) check(t *testing.T, seed, name, file string, check func() error) {
	what := seedSibWhat(seed, name, file)
	t.Run(what, func(t *testing.T) {
		if err := check(); err != nil {
			var missing *fs.PathError
			if errors.As(err, &missing) && errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("%s: there is no %s", what, missing.Path)
			}
			t.Fatalf("%s: %v", what, err)
		}
		t.Log("ok      " + what)
	})
}

func seedSibWhat(seed, name, file string) string {
	what := seed + ": "
	if name != "" {
		what += model.Repo(name) + " "
	}
	return what + file
}

func seedSibKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func (r *seedSibRun) declared(name string) error {
	repository := model.Repo(name)
	if !r.b.State.WrapperDeclares(name) {
		// The node mirror qits-system does not pin may be gone, or not there yet (qits-5049).
		pins, err := r.s.mirrorNodePins(r.ctx)
		if err != nil {
			return err
		}
		for _, mirror := range seedMirrorNodes {
			if name == mirror.Repository && !slices.ContainsFunc(pins, func(pin seedMirrorNodePin) bool {
				return pin.Repository == name
			}) {
				return nil
			}
		}
		return errors.New("the wrapper declares no submodule " + repository +
			", and a bootstrap builds from it: " + seedNamedBuilds()[name])
	}
	if !r.b.Git.IsCheckout(r.b.State.WrapperCheckout(name)) {
		return errors.New(repository + " is declared and " + r.b.State.WrapperCheckout(name) +
			" holds no checkout")
	}
	return nil
}

// read is a file of the checkout as it stands, which is what the phases read.
func (r *seedSibRun) read(name, path string) (string, error) {
	content, err := os.ReadFile(filepath.Join(r.b.State.RepoDir(name), path))
	return string(content), err
}

// fileAt is a file at a release tag, where the phase stops without one.
func (r *seedSibRun) fileAt(name, version, path string) (string, error) {
	text, ok := r.b.Git.FileAt(r.ctx, r.b.State.RepoDir(name), version, path)
	if !ok {
		return "", errors.New(model.Repo(name) + " has no " + path + " at the tag " + version)
	}
	return text, nil
}

// toolchain is the tarballs seed-toolchain puts into the volume.
func (r *seedSibRun) toolchain() ([]platform.MuslTarball, error) {
	dockerfile, err := r.read(SeedMirrorNodeDaemon, SeedToolchainDockerfile)
	if err != nil {
		return nil, err
	}
	return platform.ReadMuslToolchain(dockerfile, SeedToolchainOrigin)
}

// library: the library is a Maven build at every version the phase deploys.
func (r *seedSibRun) library(name string) error {
	if _, err := r.read(name, platform.MavenRootPom); err != nil {
		return err
	}
	pinned, err := r.b.PinnedVersions(r.ctx, &recorder{})
	if err != nil {
		return err
	}
	for _, version := range pinned.ExtraVersions(name) {
		if _, err := r.fileAt(name, version, platform.MavenRootPom); err != nil {
			return err
		}
	}
	return nil
}

// goSources: the release each platform Go module is copied from is in its repository. Every
// module that is not is named, not only the first.
func (r *seedSibRun) goSources(modules []model.GoModule) error {
	var missing []string
	for _, module := range modules {
		if _, err := r.s.goSource(r.ctx, module); err != nil {
			missing = append(missing, err.Error())
		}
	}
	if len(missing) > 0 {
		return errors.New(strings.Join(missing, "; "))
	}
	return nil
}

// stackSettings: A SEED SERVICE IS HANDED WHAT ITS OWN FILES SAY IT NEEDS (qits-4784, qits-4785):
// what its deployments.yml declares and the deployer would inject — the databases by name, the idp
// client, the binds and the volumes — and the domain, the tier and the sources' Go module prefix
// when its sources read them. A Go service reads no QUARKUS_* name, so one in its block belongs to
// a retired Java service. Every fault is named, not only the first.
func (r *seedSibRun) stackSettings(name string) error {
	service, err := r.stackService(model.WireAlias(name, r.b.Config.EnvName))
	if err != nil {
		return err
	}
	environment, _ := service["environment"].(map[string]any)
	if environment == nil {
		environment = map[string]any{}
	}
	var mounts []string
	if list, ok := service["volumes"].([]any); ok {
		for _, mount := range list {
			mounts = append(mounts, fmt.Sprint(mount))
		}
	}
	text, err := r.read(name, graph.DeploymentsPath)
	if err != nil {
		return err
	}
	declared := map[string]any{}
	if err := yaml.Unmarshal([]byte(text), &declared); err != nil {
		return err
	}
	e, err := r.b.Estate(r.ctx)
	if err != nil {
		return err
	}
	var wrong []string
	for _, resource := range seedSibEntries(declared["resources"]) {
		parts := strings.Split(resource, ":")
		if resource == "idp:client" {
			// The idp's own: it mints its tokens itself, and no client exists before it runs.
			if e.Application(name) != estate.ResourceProviders["idp"] {
				seedSibRequire(environment, &wrong, "QITS_RESOURCE_IDP_URL",
					"QITS_RESOURCE_IDP_CLIENT_ID", "QITS_RESOURCE_IDP_CLIENT_SECRET")
			}
			continue
		}
		// postgresql:<name>[:<database>], with the deployer's derivation as the default.
		prefix := "QITS_RESOURCE_" + strings.ToUpper(parts[1])
		database := strings.ReplaceAll(e.Application(name), "-", "_")
		if len(parts) > 2 {
			database = parts[2]
		}
		seedSibRequire(environment, &wrong, prefix+"_URL", prefix+"_USERNAME", prefix+"_PASSWORD")
		if !strings.HasSuffix(fmt.Sprint(environment[prefix+"_URL"]), "/"+database) {
			wrong = append(wrong, prefix+"_URL does not name the declared database "+database)
		}
		if !seedContains(SeedSeedDatabases, database) {
			wrong = append(wrong, "seed-postgres creates no database "+database)
		}
	}
	for _, bind := range seedSibEntries(declared["binds"]) {
		if !seedContains(mounts, bind) {
			wrong = append(wrong, "the bind "+bind+" is not mounted")
		}
	}
	for _, volume := range seedSibEntries(declared["volumes"]) {
		path := volume[strings.LastIndex(volume, ":")+1:]
		found := false
		for _, mount := range mounts {
			if strings.HasSuffix(mount, ":"+path) {
				found = true
			}
		}
		if !found {
			wrong = append(wrong, "no volume is mounted at "+path+" ("+volume+")")
		}
	}
	sources, err := r.goSourcesOf(name)
	if err != nil {
		return err
	}
	for _, platformName := range []string{"QITS_DOMAIN", "QITS_ENVIRONMENT", platform.GoModulePrefixKey} {
		if strings.Contains(sources, "\""+platformName+"\"") {
			seedSibRequire(environment, &wrong, platformName)
		}
	}
	for _, setting := range seedSibKeys(environment) {
		if strings.HasPrefix(setting, "QUARKUS_") {
			wrong = append(wrong, setting+" is read by no Go service")
		}
	}
	if len(wrong) > 0 {
		return errors.New("its block in the seed stack is wrong: " + strings.Join(wrong, "; "))
	}
	return nil
}

func seedSibRequire(environment map[string]any, wrong *[]string, names ...string) {
	for _, name := range names {
		// Its presence: a password or a secret has no value before its phase ran.
		if _, ok := environment[name]; !ok {
			*wrong = append(*wrong, name+" is missing")
		}
	}
}

// stackService is one service of the stack file this boot would write.
func (r *seedSibRun) stackService(alias string) (map[string]any, error) {
	tokens, err := r.s.tokens(r.ctx)
	if err != nil {
		return nil, err
	}
	stack := map[string]any{}
	if err := yaml.Unmarshal([]byte(platform.ComposeTemplate(tokens)), &stack); err != nil {
		return nil, err
	}
	services, _ := stack["services"].(map[string]any)
	service, ok := services[alias].(map[string]any)
	if !ok {
		return nil, errors.New("the seed stack has no service " + alias)
	}
	return service, nil
}

// seedSibEntries is a comma-separated value of a deployments.yml.
func seedSibEntries(value any) []string {
	if value == nil {
		return nil
	}
	var entries []string
	for _, entry := range strings.Split(fmt.Sprint(value), ",") {
		if entry = strings.TrimSpace(entry); entry != "" {
			entries = append(entries, entry)
		}
	}
	return entries
}

// goSourcesOf is the Go sources of a repository's own, less its tests.
func (r *seedSibRun) goSourcesOf(name string) (string, error) {
	root, err := filepath.EvalSymlinks(r.b.State.RepoDir(name))
	if err != nil {
		return "", err
	}
	var sources strings.Builder
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sources.Write(content)
		return nil
	})
	return sources.String(), err
}

// pinnedReleases is qits-release's Dockerfile and Go modules at each release
// seed-image-release-pinned builds.
func (r *seedSibRun) pinnedReleases() error {
	versions, err := r.s.pinnedReleases(r.ctx)
	if err != nil {
		return err
	}
	for _, version := range versions {
		tree := filepath.Join(r.temp, "release@"+version)
		for _, path := range []string{"go.mod", model.DockerfilePath(model.Release)} {
			text, err := r.fileAt(model.Release, version, path)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(filepath.Join(tree, path)), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(tree, path), []byte(text), 0o644); err != nil {
				return err
			}
		}
		if _, err := seedSeedImageDockerfile(model.Release, tree); err != nil {
			return err
		}
		modules, err := seedGoSeedModules(tree)
		if err != nil {
			return err
		}
		if err := r.goSources(modules); err != nil {
			return err
		}
	}
	return nil
}

// mavenContracts: EVERY GOLDEN MASTER AND PACT A MAVEN BUILD OF THE TRAIN PINS IS ONE THE BOOT
// PACKS (qits-4841): the build finds it in the new store alone, and nothing else puts the version
// it pins there. Every other one is named, not only the first.
func (r *seedSibRun) mavenContracts() error {
	poms, err := r.s.contractPoms(r.ctx, &recorder{})
	if err != nil {
		return err
	}
	reactors, err := r.s.seedReactors()
	if err != nil {
		return err
	}
	packed := map[string]map[string]bool{}
	for _, pin := range platform.MavenContractPins(poms, reactors) {
		packed[pin.ArtifactID] = map[string]bool{}
		for _, version := range pin.Versions {
			packed[pin.ArtifactID][version] = true
		}
	}
	e, err := r.b.Estate(r.ctx)
	if err != nil {
		return err
	}
	var missing []string
	for _, name := range append(append([]string{}, e.Order.Replays...), e.Deploys()...) {
		pom, ok := r.b.Git.FileAt(r.ctx, r.b.State.RepoDir(name), "main", platform.MavenRootPom)
		if !ok {
			continue
		}
		for _, pin := range platform.MavenContractPins([]string{pom}, nil) {
			for _, version := range pin.Versions {
				if !packed[pin.ArtifactID][version] {
					missing = append(missing, pin.ArtifactID+" "+version+" (pinned by "+model.Repo(name)+")")
				}
			}
		}
	}
	if len(missing) > 0 {
		return errors.New("no phase puts these into the new store: " + strings.Join(missing, "; "))
	}
	return nil
}

// goDaemon is what the image of the runner or of the Go node mirror is built from, at one release.
func (r *seedSibRun) goDaemon(name, version string) error {
	goMod, err := r.fileAt(name, version, "go.mod")
	if err != nil {
		return err
	}
	modules, err := model.GoModules(goMod)
	if err != nil {
		return err
	}
	dockerfile, err := r.fileAt(name, version, model.DockerfilePath(name))
	if err != nil {
		return err
	}
	if _, err := seedGoDaemonDockerfile(name, dockerfile, version, modules); err != nil {
		return err
	}
	return r.goSources(modules)
}

// newestGoDaemon is the newest release of one, whatever qits-system pins (qits-4812): a change
// there that this boot cannot build is found before the pin moves to it.
func (r *seedSibRun) newestGoDaemon(name string) error {
	return r.goDaemon(name, model.NewestRelease(r.b.Git.TagsNewestFirst(r.ctx,
		r.b.State.RepoDir(name), "main")))
}

var seedSibPactConsumer = regexp.MustCompile(`<qits[.]pact-consumer[.]version>([^<]+)<`)

// mirrorNode is the node mirror at the release qits-system pins (qits-4827): a Dockerfile the seed
// build can rewrite, and for the Java one the toolchain the volume gets and the platform jars its
// pom pins.
func (r *seedSibRun) mirrorNode() error {
	pins, err := r.s.mirrorNodePins(r.ctx)
	if err != nil {
		return err
	}
	if len(pins) == 0 {
		return errors.New("qits-system pins no node mirror, so none was read")
	}
	for _, pin := range pins {
		fmt.Println("        " + seedImage(pin.Image, pin.Version) + " <- " + model.Repo(pin.Repository))
		version := pin.Version
		if !pin.Java {
			if err := r.goDaemon(pin.Repository, version); err != nil {
				return err
			}
			continue
		}
		origin := model.Repo(SeedMirrorNodeDaemon) + "@" + version
		committed, err := r.fileAt(SeedMirrorNodeDaemon, version, "docker/Dockerfile")
		if err != nil {
			return err
		}
		if _, err := seedQitsCliDockerfile(committed, origin, nil); err != nil {
			return err
		}
		tarballs, err := r.toolchain()
		if err != nil {
			return err
		}
		var seeded []string
		for _, tarball := range tarballs {
			seeded = append(seeded, tarball.StorePath())
		}
		references, err := platform.MuslToolchainReferences(committed, origin)
		if err != nil {
			return err
		}
		for _, tarball := range references {
			if !seedContains(seeded, tarball.StorePath()) {
				return errors.New(origin + " reads " + tarball.StorePath() + ", which seed-toolchain does not seed")
			}
		}
		pom, err := r.fileAt(SeedMirrorNodeDaemon, version, platform.MavenRootPom)
		if err != nil {
			return err
		}
		poms, err := r.s.contractPoms(r.ctx, &recorder{})
		if err != nil {
			return err
		}
		if !seedContains(poms, pom) {
			return errors.New("seed-golden-masters does not read " + origin + "'s pins")
		}
		// maven-seed builds what the mains pin: a release may pin a library none of them does.
		if library := seedSibPactConsumer.FindStringSubmatch(pom); library != nil {
			newest := model.NewestRelease(r.b.Git.TagsNewestFirst(r.ctx,
				r.b.State.RepoDir("integrations-quarkus"), "main"))
			pinned, err := r.b.PinnedVersions(r.ctx, &recorder{})
			if err != nil {
				return err
			}
			if library[1] != newest && !seedContains(pinned.ExtraVersions("integrations-quarkus"), library[1]) {
				return errors.New(origin + " pins qits-pact-consumer " + library[1] +
					", which maven-seed does not build")
			}
		}
	}
	return nil
}

func (r *seedSibRun) qitsCli() error {
	closure, err := r.s.workspaceImages(r.ctx)
	if err != nil {
		return err
	}
	for _, version := range closure.Cli {
		origin := model.Repo("platform-access-monorepo") + "@" + version + "/docker/Dockerfile"
		committed, err := r.fileAt("platform-access-monorepo", version, "docker/Dockerfile")
		if err != nil {
			return err
		}
		modules, err := r.cliModules(version)
		if err != nil {
			return err
		}
		if seedContains(closure.CliImages, version) {
			_, err = seedQitsGoCliDockerfile(committed, origin, modules)
		} else {
			_, err = seedQitsCliDockerfile(committed, origin, modules)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *seedSibRun) qitsCliModules() error {
	closure, err := r.s.workspaceImages(r.ctx)
	if err != nil {
		return err
	}
	for _, version := range closure.Cli {
		modules, err := r.cliModules(version)
		if err != nil {
			return err
		}
		if err := r.goSources(modules); err != nil {
			return err
		}
	}
	return nil
}

// cliModules is the CLI's platform Go modules at a release. A Java CLI may have no go.mod.
func (r *seedSibRun) cliModules(version string) ([]model.GoModule, error) {
	goMod, ok := r.b.Git.FileAt(r.ctx, r.b.State.RepoDir("platform-access-monorepo"), version, "go.mod")
	if !ok {
		return nil, nil
	}
	return model.GoModules(goMod)
}

func (r *seedSibRun) browserBases() error {
	closure, err := r.s.workspaceImages(r.ctx)
	if err != nil {
		return err
	}
	for _, version := range closure.BrowserBases {
		committed, err := r.fileAt("oci", version, SeedBrowserBaseDockerfile)
		if err != nil {
			return err
		}
		if _, err := seedBrowserBaseDockerfile(committed, model.Repo("oci")+"@"+version); err != nil {
			return err
		}
	}
	return nil
}

func (r *seedSibRun) workspaceBases() error {
	closure, err := r.s.workspaceImages(r.ctx)
	if err != nil {
		return err
	}
	for _, version := range seedSibKeys(closure.Bases) {
		origin := model.Repo("oci-workspace") + "@" + version + "/Dockerfile"
		committed, err := r.fileAt("oci-workspace", version, "Dockerfile")
		if err != nil {
			return err
		}
		pom, _ := r.b.Git.FileAt(r.ctx, r.b.State.RepoDir("oci-workspace"), version, platform.MavenRootPom)
		cli, err := seedCliPinOf(committed, pom, origin)
		if err != nil {
			return err
		}
		if _, err := seedWorkspaceBaseDockerfile(committed, origin,
			seedImage(SeedBrowserBaseImage, closure.Bases[version]), cli); err != nil {
			return err
		}
	}
	return nil
}

func (r *seedSibRun) workspaces() error {
	closure, err := r.s.workspaceImages(r.ctx)
	if err != nil {
		return err
	}
	for _, version := range seedSibKeys(closure.Workspaces) {
		goMod, err := r.fileAt(model.WorkspaceDaemon, version, "go.mod")
		if err != nil {
			return err
		}
		modules, err := model.GoModules(goMod)
		if err != nil {
			return err
		}
		committed, err := r.fileAt(model.WorkspaceDaemon, version, SeedWorkspaceDockerfile)
		if err != nil {
			return err
		}
		if _, err := seedWorkspaceDockerfile(committed, model.Repo(model.WorkspaceDaemon)+"@"+version,
			modules, seedImage(SeedWorkspaceBaseImage, closure.Workspaces[version])); err != nil {
			return err
		}
	}
	return nil
}

func (r *seedSibRun) workspaceModules() error {
	closure, err := r.s.workspaceImages(r.ctx)
	if err != nil {
		return err
	}
	for _, version := range seedSibKeys(closure.Workspaces) {
		goMod, err := r.fileAt(model.WorkspaceDaemon, version, "go.mod")
		if err != nil {
			return err
		}
		modules, err := model.GoModules(goMod)
		if err != nil {
			return err
		}
		if err := r.goSources(modules); err != nil {
			return err
		}
	}
	return nil
}

// settingsApplications: EVERY ROW OF deployment-settings NAMES AN APPLICATION A SIBLING'S
// deployments.yml DECLARES (qits-4836): the deployer takes a row for any name, and one nobody
// deploys as is read by nobody.
func (r *seedSibRun) settingsApplications() error {
	e, err := r.b.Estate(r.ctx)
	if err != nil {
		return err
	}
	var declared []string
	for _, name := range e.Deploys() {
		declared = append(declared, e.Application(name))
	}
	names, err := r.b.SourceNames(r.ctx)
	if err != nil {
		return err
	}
	domain, err := r.b.Config.RequiredDomain()
	if err != nil {
		return err
	}
	settings, err := platform.DeploymentSettingsOf(platform.DeploymentInputs{
		EnvName: r.b.Config.EnvName, Domain: domain, Port: 9090, AcmeEnabled: true,
		AcmeMode: "production", AcmeEmail: "a@b", HetznerToken: "token", NodeAddress: "203.0.113.7",
		ExtraSans: []string{"x.example.org"}, PostgresPassword: "pg", PushToken: "push",
		ReleaseSealingKey: "key", SourceNames: names})
	if err != nil {
		return err
	}
	var unknown []string
	for _, setting := range settings {
		if !seedContains(declared, setting.Application) {
			unknown = append(unknown, setting.Application+" "+setting.Key)
		}
	}
	if len(unknown) > 0 {
		return errors.New("no deployments.yml declares the application of " + strings.Join(unknown, ", "))
	}
	return nil
}

// goModulePrefix: THE SOURCES AGREE ON THE PREFIX OF THEIR GO MODULES, AND EVERY DEPLOYABLE WHOSE
// SOURCES READ A SETTING FOR IT IS TOLD IT (qits-4823): this boot stands on another domain, where a
// service that is not told looks for modules nobody has.
func (r *seedSibRun) goModulePrefix() error {
	names, err := r.b.SourceNames(r.ctx)
	if err != nil {
		return err
	}
	domain, err := r.b.Config.RequiredDomain()
	if err != nil {
		return err
	}
	told := map[string]bool{}
	var toldList []string
	for _, setting := range names.Settings(domain) {
		told[setting.Application+" "+setting.Key] = true
		toldList = append(toldList, setting.Application+" "+setting.Key)
	}
	e, err := r.b.Estate(r.ctx)
	if err != nil {
		return err
	}
	read := map[string]bool{}
	var readList []string
	for _, name := range e.Deploys() {
		if name == "platform-access-monorepo" {
			continue // Its qits CLI reads the prefix (qits-4830), the service it deploys does not.
		}
		sources, err := r.goSourcesOf(name)
		if err != nil {
			return err
		}
		for _, key := range []string{platform.GoModulePrefixKey, platform.MaintenanceGoPrefixesKey} {
			if strings.Contains(sources, "\""+key+"\"") {
				read[model.Application(name)+" "+key] = true
				readList = append(readList, model.Application(name)+" "+key)
			}
		}
	}
	fmt.Println("        " + names.GoModulePrefix + " -> " + strings.Join(readList, ", "))
	same := len(read) == len(told)
	for key := range read {
		same = same && told[key]
	}
	if !same {
		return fmt.Errorf("the sources read [%s] and the boot sets [%s]", strings.Join(readList, ", "),
			strings.Join(toldList, ", "))
	}
	return nil
}

// goStore: EVERY PLATFORM GO MODULE VERSION A HOSTED REPOSITORY PINS CAN BE PACKED FROM A RELEASE,
// AND IS WHAT ITS go.sum HOLDS (qits-4819): the train's releases download them from a store that
// only this fills. Every one that nobody provides is named, not only the first.
func (r *seedSibRun) goStore() error {
	pins, err := r.s.goPins(r.ctx)
	if err != nil {
		return err
	}
	var missing []string
	for _, pin := range pins {
		if _, err := r.s.goModule(r.ctx, pin.Module, pin.Consumers); err != nil {
			missing = append(missing, err.Error())
		}
	}
	fmt.Printf("        %d of %d platform Go module versions are what go.sum holds\n",
		len(pins)-len(missing), len(pins))
	if len(pins) == 0 {
		return errors.New("no go.mod pins a platform module, so none was read")
	}
	if len(missing) > 0 {
		return errors.New(strings.Join(missing, "; "))
	}
	return nil
}

// publicTags: EVERY RELEASE A PLATFORM GO MODULE IS PACKED FROM HAS ITS TAG IN THE PUBLIC COPY of
// its repository (qits-4831), because a bare machine clones from there.
func (r *seedSibRun) publicTags() error {
	pins, err := r.s.goPins(r.ctx)
	if err != nil {
		return err
	}
	var wanted []publicTagsWanted
	for _, pin := range pins {
		source, err := r.s.goSource(r.ctx, pin.Module)
		if err != nil {
			return err
		}
		wanted = append(wanted, publicTagsWanted{model.Repo(source.Repository),
			strings.TrimPrefix(source.Ref, "refs/tags/"), pin.Module.Path + " " + pin.Module.Version +
				", pinned by " + strings.Join(publicTagsSorted(pin.Consumers), ", ")})
	}
	missing, err := publicTagsMissing(wanted, func(repository string) (map[string]bool, bool) {
		return publicTagsLsRemote(config.ORGURL + "/" + repository)
	})
	if err != nil {
		return err
	}
	fmt.Printf("        %d module versions, %d without a public tag\n", len(wanted), len(missing))
	if len(missing) > 0 {
		return errors.New(strings.Join(missing, "; "))
	}
	return nil
}

// npmStore: EVERY @qits NPM VERSION A LOCK OF THE TRAIN PINS CAN BE BUILT FROM A RELEASE
// (qits-4824): the train's releases install them from a store that only this fills. Every one that
// nobody provides is named, and so is a lock that cannot be read.
func (r *seedSibRun) npmStore() error {
	var lost []string
	pins, err := r.s.npmPins(r.ctx, &lost)
	if err != nil {
		return err
	}
	r.s.npmSources(r.ctx, pins, &lost)
	for _, pkg := range seedNpmPinOrder(pins) {
		fmt.Println("        " + pkg.ID() + " <- " + strings.Join(seedSibKeys(pins[pkg]), ", "))
	}
	if len(lost) > 0 {
		return errors.New(strings.Join(lost, "; "))
	}
	if len(pins) == 0 {
		return errors.New("no package-lock.json pins a @qits package, so none was read")
	}
	return nil
}

// npmTarballs: AND BUILT THE SEED'S WAY THEY ARE THE BYTES THE LOCKS NAME: the script of the
// package container, run here with its directories moved. It needs node, npm and pnpm, and an npm
// registry: npm_config_registry where that is set, else npmjs.
func (r *seedSibRun) npmTarballs() error {
	var lost []string
	pins, err := r.s.npmPins(r.ctx, &lost)
	if err != nil {
		return err
	}
	sources := r.s.npmSources(r.ctx, pins, &lost)
	needs := map[platform.NpmPkg][]platform.NpmPkg{}
	for pkg, source := range sources {
		needs[pkg] = source.Needs
	}
	home := filepath.Join(r.temp, "npm")
	tmp := filepath.Join(home, "t")
	volume := filepath.Join(home, "v")
	for _, dir := range []string{tmp, volume} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	for _, pkg := range seedSortedPkgs(sources) {
		source := sources[pkg]
		if err := Must(r.b.Git.Archive(r.ctx, r.b.State.RepoDir(source.Producer), source.Ref,
			source.Directory(), filepath.Join(tmp, filepath.Base(platform.NpmArchive(source.Pkg))), nil),
			"archiving "+source.Pkg.ID()); err != nil {
			return err
		}
	}
	order, err := platform.NpmBuildOrder(needs)
	if err != nil {
		return err
	}
	var builds []platform.NpmBuild
	for _, pkg := range order {
		builds = append(builds, sources[pkg].Build())
	}
	script, err := platform.NpmPackagesScript(builds)
	if err != nil {
		return err
	}
	registry := platform.NpmUpstreamRegistry
	if configured, ok := os.LookupEnv("npm_config_registry"); ok {
		registry = configured
	}
	script = strings.ReplaceAll(script, "/tmp/", tmp+"/")
	script = strings.ReplaceAll(script, "/build", home+"/b")
	script = strings.ReplaceAll(script, platform.NpmMount+"/", volume+"/")
	script = strings.ReplaceAll(script, platform.NpmUpstreamRegistry, registry)
	logFile := filepath.Join(home, "log")
	// Three attempts, as for the clones: a registry can drop a connection too often once.
	for attempt := 1; ; attempt++ {
		ctx, cancel := context.WithTimeout(r.ctx, 4*time.Minute)
		cmd := exec.CommandContext(ctx, "sh", "-c", script)
		log, err := os.Create(logFile)
		if err != nil {
			cancel()
			return err
		}
		cmd.Stdout, cmd.Stderr = log, log
		// A pnpm the script installs stays in here, and pnpm clones no file: ZFS answers a clone
		// of a file just written with EAGAIN (qits-618).
		cmd.Env = append(os.Environ(), "npm_config_prefix="+home,
			"npm_config_package_import_method=hardlink",
			"PATH="+home+"/bin:"+os.Getenv("PATH"))
		runErr := cmd.Run()
		cancel()
		_ = log.Close()
		if runErr == nil {
			break
		}
		content, _ := os.ReadFile(logFile)
		lines := strings.Split(strings.TrimRight(string(content), "\n"), "\n")
		if len(lines) > 30 {
			lines = lines[len(lines)-30:]
		}
		why := fmt.Sprintf("the build failed or took four minutes (attempt %d of 3):\n%s", attempt,
			strings.Join(lines, "\n"))
		if attempt == 3 {
			return errors.New(why)
		}
		fmt.Println(why)
	}
	for _, pkg := range seedSortedPkgs(sources) {
		if _, pinned := pins[pkg]; !pinned {
			continue
		}
		tarball, err := os.ReadFile(filepath.Join(volume, pkg.File()))
		if err != nil {
			lost = append(lost, err.Error())
			continue
		}
		if _, err := seedNpmDocument(pkg, tarball, pins[pkg]); err != nil {
			lost = append(lost, err.Error())
			continue
		}
		fmt.Println("        " + pkg.ID() + " is what its locks name")
	}
	if len(lost) > 0 {
		return errors.New(strings.Join(lost, "; "))
	}
	return nil
}

// trainImages: EVERY PLATFORM IMAGE VERSION A REPOSITORY OF THE TRAIN PINS IS ONE THIS BOOT PUTS
// INTO THE NEW STORE (qits-4828): its release builds from it there. Every other one is named with
// the files that pin it.
func (r *seedSibRun) trainImages() error {
	pins, err := r.s.trainImagePins(r.ctx)
	if err != nil {
		return err
	}
	for _, pin := range pins {
		fmt.Println("        " + pin.Image.Repository + ":" + pin.Image.Tag + " <- " + strings.Join(pin.Files, ", "))
	}
	if len(pins) == 0 {
		return errors.New("no Dockerfile pins a platform image, so none was read")
	}
	missing, err := r.s.unprovidedImages(r.ctx)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return errors.New("no phase puts these into the new store: " + strings.Join(missing, "; "))
	}
	// And the two publishing phases really push what the check above counts on.
	runner, err := seedSystemRunnerVersion(r.b)
	if err != nil {
		return err
	}
	workspace, err := r.s.workspaceStoreImages(r.ctx)
	if err != nil {
		return err
	}
	pushed := pipelineStoreImagesWith(runner, workspace)
	for _, name := range model.SeedDeployed {
		pushed = append(pushed, pipelineSeedStoreImage(name, model.NewestRelease(
			r.b.Git.TagsNewestFirst(r.ctx, r.b.State.RepoDir(name), "main"))))
	}
	for _, pin := range pins {
		found := false
		for _, image := range pushed {
			found = found || image == pin.Image
		}
		if !found {
			missing = append(missing, pin.Image.Repository+":"+pin.Image.Tag+" (pinned by "+
				strings.Join(pin.Files, ", ")+")")
		}
	}
	if len(missing) > 0 {
		return errors.New("no phase pushes these into the new store: " + strings.Join(missing, "; "))
	}
	return nil
}
