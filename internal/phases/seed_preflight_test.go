//go:build port_seed

package phases

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/estate"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// The SeedPhasesTest cases of preflight, network, sources' refusals, the boot identity and the
// recorded state. The phases shell docker and git, so a real bootstrap is their test. What is pure
// is tested here: whether a COLD start gets past its third phase — a wrapper cloned without its
// submodules has an empty directory at every gitlink, and the sources phase has to read that as
// "no local checkout" rather than as "something is standing in its place".

// seedPreFixture is EstateFixture.checkouts().
func seedPreFixture() estate.Checkouts { return estate.Fixture("../estate/testdata/estate") }

// seedPreEstate is EstateFixture.estate().
func seedPreEstate(t *testing.T) *estate.Estate {
	t.Helper()
	e, err := estate.DeriveEstate(seedPreFixture())
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func seedPreEmpty(t *testing.T, dir string) bool {
	t.Helper()
	empty, err := seedIsEmptyDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	return empty
}

func TestSeedPhasesEmptyDirectory(t *testing.T) {
	temp := t.TempDir()
	// aGitlinkWithNoSubmoduleCheckedOutIsEmpty
	gitlink := filepath.Join(temp, "services/qits-ci")
	if err := os.MkdirAll(gitlink, 0o755); err != nil {
		t.Fatal(err)
	}
	if !seedPreEmpty(t, gitlink) {
		t.Error("a gitlink with no submodule checked out is empty")
	}
	// anythingAtAllInItIsNotEmptyAndStopsTheBoot
	occupied := filepath.Join(temp, "services/qits-events")
	_ = os.MkdirAll(occupied, 0o755)
	_ = os.WriteFile(filepath.Join(occupied, "README.md"), []byte("not a checkout\n"), 0o644)
	if seedPreEmpty(t, occupied) {
		t.Error("anything at all in it is not empty")
	}
	// aCheckoutIsNotEmptyEither
	checkout := filepath.Join(temp, "services/qits-gateway")
	_ = os.MkdirAll(filepath.Join(checkout, ".git"), 0o755)
	if seedPreEmpty(t, checkout) {
		t.Error("a checkout is not empty either")
	}
	// aPathThatIsNotThereIsNotAnEmptyDirectory: absent is its own answer — the sources phase
	// clones from the org for both, but the two must not be confused: only a directory can be read
	// for what is in it.
	if seedPreEmpty(t, filepath.Join(temp, "nothing")) {
		t.Error("an absent path is not an empty directory")
	}
	_ = os.WriteFile(filepath.Join(temp, "a-file"), []byte("x"), 0o644)
	if seedPreEmpty(t, filepath.Join(temp, "a-file")) {
		t.Error("a file is not an empty directory")
	}
}

// --- network: qits-net and qits-private (qits-2811) ---------------------------------------------

// seedPreNetworkBoot is a boot whose own container name is a fixed short id, not the machine's
// /etc/hostname: a workstation's host name need not be a valid container name.
func seedPreNetworkBoot(t *testing.T, runner *proctest.Scripted) *Boot {
	t.Helper()
	self := filepath.Join(t.TempDir(), "hostname")
	if err := os.WriteFile(self, []byte("0123456789ab\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b := testBoot(t, map[string]string{}, runner, nil)
	b.Docker = b.Docker.WithSelfFile(self)
	return b
}

func seedPreHas(lines []string, want ...string) []string {
	var missing []string
	for _, w := range want {
		if !seedContains(lines, w) {
			missing = append(missing, w)
		}
	}
	return missing
}

// theNetworkPhaseMakesBothNetworksAndJoinsBoth: A BOOTSTRAP FROM NOTHING: BOTH NETWORKS ARE MADE,
// AND THE RUN JOINS BOTH. qits-private is created the deployer's way — encrypted, attachable, on
// its fixed subnet — because the deployer puts every private service there and nowhere else, and
// from the first seed deploy those aliases answer only on it.
func TestSeedPhasesTheNetworkPhaseMakesBothNetworksAndJoinsBoth(t *testing.T) {
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		line := strings.Join(argv, " ")
		if strings.HasPrefix(line, "docker network inspect") {
			return proctest.Failed("Error: no such network")
		}
		if strings.Contains(line, ".NetworkSettings.Networks") {
			return proctest.OK("bridge ")
		}
		return proctest.OK()
	})
	b := seedPreNetworkBoot(t, runner)
	self := b.Docker.SelfName()
	rec := &recorder{}
	if err := newSeedPhases(b).joinNetwork().Action(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	if missing := seedPreHas(runner.Lines(),
		"docker network create -d overlay --attachable qits-net",
		"docker network create -d overlay --attachable --opt encrypted --subnet 10.231.0.0/20"+
			" --label qits.platform.deployments.network=private qits-private",
		"docker network connect qits-net "+self,
		"docker network connect qits-private "+self); missing != nil {
		t.Errorf("missing %v in %v", missing, runner.Lines())
	}
	if missing := seedPreHas(rec.logs, "  "+self+" joined qits-net", "  "+self+" joined qits-private"); missing != nil {
		t.Errorf("missing %v in %v", missing, rec.logs)
	}
	if got := []string{PrivateNetwork, model.PrivateNetwork}; got[0] != "qits-private" || got[1] != "qits-private" {
		t.Errorf("PrivateNetwork is %q", PrivateNetwork)
	}
}

// theNetworkPhaseAdoptsBothNetworksAndAnAttachmentIsSuccess: A RERUN: BOTH NETWORKS STAND AND THE
// RUN IS ON BOTH — adopted, never recreated, and already attached is success. A connect docker
// refuses because the endpoint is already there (the launcher, or a race) is success too.
func TestSeedPhasesTheNetworkPhaseAdoptsBothNetworksAndAnAttachmentIsSuccess(t *testing.T) {
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		line := strings.Join(argv, " ")
		switch {
		case strings.HasPrefix(line, "docker network inspect"):
			return proctest.OK("overlay")
		case strings.Contains(line, ".NetworkSettings.Networks"):
			return proctest.OK("qits-net ")
		case strings.HasPrefix(line, "docker network connect qits-private"):
			return proctest.Failed("Error response from daemon: endpoint with name x" +
				" already exists in network qits-private")
		}
		return proctest.OK()
	})
	b := seedPreNetworkBoot(t, runner)
	self := b.Docker.SelfName()
	rec := &recorder{}
	if err := newSeedPhases(b).joinNetwork().Action(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	for _, line := range runner.Lines() {
		if strings.Contains(line, "network create") || strings.Contains(line, "network rm") ||
			line == "docker network connect qits-net "+self {
			t.Errorf("unexpected %q", line)
		}
	}
	if missing := seedPreHas(rec.logs, "  "+self+" is already on qits-net", "  "+self+" joined qits-private"); missing != nil {
		t.Errorf("missing %v in %v", missing, rec.logs)
	}
}

// aJoinDockerRefusesForAnyOtherReasonStopsThePhase: any other refusal to join stops the phase:
// every alias of the run depends on it.
func TestSeedPhasesAJoinDockerRefusesForAnyOtherReasonStopsThePhase(t *testing.T) {
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		line := strings.Join(argv, " ")
		switch {
		case strings.HasPrefix(line, "docker network inspect"):
			return proctest.OK("overlay")
		case strings.Contains(line, ".NetworkSettings.Networks"):
			return proctest.OK("qits-net ")
		case strings.HasPrefix(line, "docker network connect"):
			return proctest.Failed("Error response from daemon: permission denied")
		}
		return proctest.OK()
	})
	b := seedPreNetworkBoot(t, runner)
	err := newSeedPhases(b).joinNetwork().Action(context.Background(), &recorder{})
	if err == nil || !strings.Contains(err.Error(), "joining qits-private failed") {
		t.Fatalf("got %v", err)
	}
}

// --- which source one repository is built from --------------------------------------------------

func TestSeedPhasesLocalSourceRefusal(t *testing.T) {
	temp := t.TempDir()
	const at = "components/qits-ci/qits-ci"
	cases := []struct {
		name                                      string
		repo, local, path                         string
		declared, initialised, checkout, occupied bool
		wantEmpty                                 bool
		contains                                  []string
	}{
		// A checkout in the wrapper is the source, and there is nothing to refuse.
		{name: "aCheckoutInTheWrapperIsAccepted", repo: "qits-ci", local: filepath.Join(temp, at), path: at,
			declared: true, initialised: true, checkout: true, occupied: true, wantEmpty: true},
		// THE COLD START, AND IT MUST STAY SILENT. The run clones the wrapper WITHOUT its
		// submodules on purpose — this phase clones every repository from the org anyway — so an
		// empty directory at every gitlink is the expected state and hides no local work.
		{name: "aWrapperWithNoSubmoduleCheckedOutFallsBackToTheOrgWithoutASound", repo: "qits-ci",
			local: filepath.Join(temp, at), path: at, declared: true, wantEmpty: true},
		// THE SILENCE THE LAYOUT FLIP WOULD HAVE TURNED INTO 48 WRONG SHAS. The wrapper declares
		// this repository, its directory holds no checkout, and its siblings do — a
		// half-initialised checkout. The org fallback would build last week's push and say so in
		// one line among thousands, so it stops the boot and names the fix.
		{name: "aDeclaredModuleMissingFromAnInitialisedWrapperStopsTheBoot", repo: "qits-ci",
			local: filepath.Join(temp, at), path: at, declared: true, initialised: true,
			contains: []string{"qits-ci", at, "git submodule update --init " + at}},
		// A repository the wrapper does not declare has no local source to miss.
		{name: "anUndeclaredRepositoryStillComesFromTheOrg", repo: "qits-stt",
			local: filepath.Join(temp, "services/qits-stt"), path: "services/qits-stt", initialised: true,
			wantEmpty: true},
		// Something that is not a checkout is standing in the directory — the older rule, unchanged.
		{name: "somethingElseInTheDirectoryStopsTheBootWhoeverPutItThere", repo: "qits-ci",
			local: filepath.Join(temp, at), path: at, occupied: true,
			contains: []string{"is not a git checkout and is not empty"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := seedLocalSourceRefusal(c.repo, c.local, c.path, c.declared, c.initialised, c.checkout, c.occupied)
			if c.wantEmpty {
				if got != "" {
					t.Fatalf("got %q", got)
				}
				return
			}
			for _, has := range c.contains {
				if !strings.Contains(got, has) {
					t.Errorf("%q does not contain %q", got, has)
				}
			}
		})
	}
}

// --- the boot's identity -------------------------------------------------------------------------

func TestSeedPhasesBootIdentity(t *testing.T) {
	e := seedPreEstate(t)
	tags := []string{"2026.812.153438", "2026.811.090000"}
	cases := []struct {
		name, repo string
		tags       []string
		want       string
	}{
		// THE BOOT'S IDENTITY for a DEPLOYABLE, and the reason it exists: a seed built from main
		// applies main's migrations, and the released successor the train deploys minutes later
		// refuses to start against a schema ahead of it. qits-ci, seeded and deployed until
		// qits-4058, is the one this cost. Same answer as the version the deploy phase asks for,
		// by construction — both go through model.NewestRelease over the version-sorted merged tags.
		{"aDeployableStandsAtItsNewestRelease", "system", tags, "2026.812.153438"},
		// A release publisher's output is a coordinate consumers pin, so it follows its tag too.
		{"aReleasePublisherStandsAtItsNewestRelease", "integrations-quarkus", tags, "2026.812.153438"},
		// SEEDED AND NOTHING ELSE: main, however many tags it has. Pushed and neither deployed nor
		// pinned at a release: the editor image and the database. The SPA seed sources are the
		// same shape: a placeholder bundle, then the real client from the pipeline.
		{"aSeededSourceWithNoVersionIdentityStaysOnMain/editor", "oci-workspace-editor", tags, ""},
		{"aSeededSourceWithNoVersionIdentityStaysOnMain/postgresql", "oci-postgresql", tags, ""},
		{"aSeededSourceWithNoVersionIdentityStaysOnMain/spa", "spa-projects", tags, ""},
		// In scope but never released: main, which is what an empty answer means to the caller.
		{"aRepositoryWithNoReleaseStaysOnMain/none", "system", nil, ""},
		// A stray tag is not a release.
		{"aRepositoryWithNoReleaseStaysOnMain/stray", "system", []string{"latest"}, ""},
		// --ship-mains CANNOT REACH THIS ANY MORE, AND THAT IS THE ASSERTION. The identity takes
		// the name and the tags, and nothing else may be added to it.
		{"nothingButTheNameAndTheTagsDecidesWhatACheckoutStandsAt/system", "system", tags, "2026.812.153438"},
		{"nothingButTheNameAndTheTagsDecidesWhatACheckoutStandsAt/quarkus", "integrations-quarkus", tags, "2026.812.153438"},
		{"nothingButTheNameAndTheTagsDecidesWhatACheckoutStandsAt/spa", "spa-projects", tags, ""},
		// QITS-OCI CARRIES VERSION IDENTITY SINCE qits-3: it is a replay, and the rule is deploys
		// and replays. Its newest release therefore has to carry what its step images need.
		{"theStepImagesStandAtTheirReleaseNowThatTheyAreReplayed", "oci", tags, "2026.812.153438"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := seedBootIdentity(c.repo, e, c.tags); got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
	if !seedContains(e.Order.Replays, "oci") {
		t.Errorf("oci is no replay: %v", e.Order.Replays)
	}
}

// thePreflightSaysAMirrorEntryGivesNoCache (PipelinePhasesTest): THE PREFLIGHT ADVISES NO MIRROR
// ANY MORE (qits-2830): a daemon whose registry-mirrors names mirror.qits.<domain>, in any spelling
// docker answers, is told once that the entry gives no cache and can go; any other daemon is told
// nothing.
func TestSeedPhasesThePreflightSaysAMirrorEntryGivesNoCache(t *testing.T) {
	for _, entry := range []string{"https://mirror.qits.qits-dev.eu/", "https://mirror.qits.qits-dev.eu",
		"mirror.qits.qits-dev.eu:443"} {
		note, ok := seedRegistryMirrorNote([]string{"https://mirror.gcr.io/", entry}, "qits-dev.eu")
		if !ok {
			t.Fatalf("%s: no note", entry)
		}
		for _, has := range []string{"registry-mirrors names " + entry, "gives no cache",
			"dockerd sends no credential to a mirror", "can be removed"} {
			if !strings.Contains(note, has) {
				t.Errorf("%q lacks %q", note, has)
			}
		}
		if strings.Contains(note, "Add ") {
			t.Errorf("%q advises", note)
		}
	}
	for _, mirrors := range [][]string{{}, {"http://mirror.dev.localhost:8080/"}, {"https://mirror.gcr.io/"},
		{"https://mirror.qits.qits-dev.eu.example.org/"}} {
		if note, ok := seedRegistryMirrorNote(mirrors, "qits-dev.eu"); ok {
			t.Errorf("%v: %q", mirrors, note)
		}
	}
}

// --- the recorded state ---------------------------------------------------------------------------

const seedPreSystemPins = "ARG QITS_DOMAIN=example.org\n" +
	"ARG SYSTEM_RUNNER=registry.qits.${QITS_DOMAIN}/qits/qits-system-runner-go:2026.930.132340\n" +
	"FROM ${SYSTEM_RUNNER} AS system-runner\n"

// seedPreSystemBoot is a boot whose sources directory is this test's, holding a system checkout
// that pins the runner. Java: SeedPhasesTest.systemBoot.
func seedPreSystemBoot(t *testing.T, runner proc.Runner) *Boot {
	t.Helper()
	temp := t.TempDir()
	b := testBoot(t, map[string]string{"QITS_MACHINE_AUTH": "0", "QITS_DOMAIN": "qits-dev.eu",
		"QITS_SRC": filepath.Join(temp, "src")}, runner, nil)
	b.deriveEstateFrom(seedPreFixture())
	b.State.SrcDir = filepath.Join(temp, "src")
	b.State.WrapperDir = temp
	pins := filepath.Join(b.State.RepoDir("system"), SeedSystemPinsFile)
	if err := os.MkdirAll(filepath.Dir(pins), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pins, []byte(seedPreSystemPins), 0o644); err != nil {
		t.Fatal(err)
	}
	return b
}

// aFirstBootOfATooSmallMachineIsRefusedBeforeAnyBuild: a first boot of a machine too small for its
// first releases is refused before anything is built (qits-4827). A machine an earlier run got
// further on is not asked again here.
func TestSeedPhasesAFirstBootOfATooSmallMachineIsRefusedBeforeAnyBuild(t *testing.T) {
	b := seedPreSystemBoot(t, nil)
	b.hostMemory = func() int64 { return 8 << 30 }
	err := newSeedPhases(b).recordedState().Action(context.Background(), &recorder{})
	if err == nil || !strings.Contains(err.Error(), "this machine is too small for a bootstrap") {
		t.Fatalf("got %v", err)
	}
	recorded := filepath.Join(b.State.WrapperDir, platform.BootstrapStateFileName)
	if err := os.WriteFile(recorded, []byte("LOCALHOST_TARGET_ID=7\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := newSeedPhases(b).recordedState().Action(context.Background(), &recorder{}); err != nil {
		t.Fatal(err)
	}
}
