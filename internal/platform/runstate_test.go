package platform_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/estate"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// WHERE THE RUN LOOKS FOR ONE REPOSITORY'S SOURCES, AND WHO DECIDES. The wrapper's own .gitmodules
// does; the layout a name implies is what answers when there is no wrapper to ask. Getting this
// wrong is the boot that builds the org's last push in silence, which is why it is pinned rather
// than reasoned about.

func runStateTestDeclaring(t *testing.T, gitmodules string) (*platform.RunState, string) {
	t.Helper()
	temp := t.TempDir()
	if err := os.WriteFile(filepath.Join(temp, estate.GitModulesFile), []byte(gitmodules), 0o644); err != nil {
		t.Fatal(err)
	}
	state := platform.NewRunState()
	state.WrapperDir = temp
	return state, temp
}

func runStateTestEqual(t *testing.T, what string, got, want any) {
	t.Helper()
	switch g := got.(type) {
	case []string:
		if !slices.Equal(g, want.([]string)) {
			t.Errorf("%s = %q, want %q", what, g, want)
		}
	default:
		if got != want {
			t.Errorf("%s = %v, want %v", what, got, want)
		}
	}
}

func TestRunStateTheWrapperSaysWhereARepositorySits(t *testing.T) {
	state, temp := runStateTestDeclaring(t, "[submodule \"qits-toggles-goservice\"]\n"+
		"\tpath = components/qits-toggles/qits-toggles-goservice\n"+
		"[submodule \"qits-idp-frontend\"]\n"+
		"\tpath = components/qits-idp/qits-idp-frontend\n")

	runStateTestEqual(t, "WrapperPath(toggles-goservice)", state.WrapperPath("toggles-goservice"),
		"components/qits-toggles/qits-toggles-goservice")
	runStateTestEqual(t, "WrapperCheckout(spa-idp)", state.WrapperCheckout("spa-idp"),
		filepath.Join(temp, "components/qits-idp/qits-idp-frontend"))
	runStateTestEqual(t, "WrapperDeclares(toggles-goservice)", state.WrapperDeclares("toggles-goservice"), true)
	runStateTestEqual(t, "WrapperDeclares(stt)", state.WrapperDeclares("stt"), false)
}

func TestRunStatePlatformRepos(t *testing.T) {
	cases := []struct {
		name       string
		gitmodules string
		platform   []string
		sources    []string // nil: not asserted
	}{
		// WHICH REPOSITORIES THE PLATFORM HAS IS THE WRAPPER'S TO SAY (qits-3): its submodules, by
		// the url's repository, in model names sorted by repository, less the read-only ones —
		// before a single checkout exists, which is when sources needs to know.
		{name: "the wrapper says which repositories the platform has",
			gitmodules: "[submodule \"qits-toggles-goservice\"]\n" +
				"\tpath = components/qits-toggles/qits-toggles-goservice\n" +
				"\turl = ../qits-toggles-goservice.git\n" +
				"[submodule \"qits-bootstrap-gocli\"]\n" +
				"\tpath = components/qits-bootstrap/qits-bootstrap-gocli\n" +
				"\turl = ../qits-bootstrap-gocli.git\n" +
				"[submodule \"renamed-entry\"]\n" +
				"\tpath = components/qits-idp/qits-idp-frontend\n" +
				"\turl = ../qits-idp-frontend.git\n" +
				"[submodule \"qits-coding-agents\"]\n" +
				"\tpath = components/qits-agents/qits-coding-agents\n" +
				"\turl = ../qits-coding-agents.git\n",
			platform: []string{"coding-agents", "spa-idp", "toggles-goservice", "nodes-control"},
			sources:  []string{"coding-agents", "spa-idp", "toggles-goservice", "nodes-control", "bootstrap-gocli", "landing-app", "public-ingress-golib"}},
		// A retired repository the wrapper still declares is skipped (qits-4264, qits-4662,
		// qits-4628, qits-4858, qits-5483).
		{name: "retired repositories are excluded from the build list",
			gitmodules: "[submodule \"qits-system-runner-daemon\"]\n" +
				"\tpath = components/qits-system/qits-system-runner-daemon\n" +
				"\turl = ../qits-system-runner-daemon.git\n" +
				"[submodule \"qits-runner-javalib\"]\n" +
				"\tpath = components/qits-runner/qits-runner-javalib\n" +
				"\turl = ../qits-runner-javalib.git\n" +
				"[submodule \"qits-docs-service\"]\n" +
				"\tpath = components/qits-docs/qits-docs-service\n" +
				"\turl = ../qits-docs-service.git\n" +
				"[submodule \"qits-onboarding-goservice\"]\n" +
				"\tpath = components/qits-onboarding/qits-onboarding-goservice\n" +
				"\turl = ../qits-onboarding-goservice.git\n" +
				"[submodule \"qits-toggles-service\"]\n" +
				"\tpath = components/qits-toggles/qits-toggles-service\n" +
				"\turl = ../qits-toggles-service.git\n" +
				"[submodule \"qits-toggles-goservice\"]\n" +
				"\tpath = components/qits-toggles/qits-toggles-goservice\n" +
				"\turl = ../qits-toggles-goservice.git\n",
			platform: []string{"toggles-goservice", "nodes-control"}},
		// The Java bootstrap and its two libraries are retired by the Go port (qits-4295): skipped
		// while the wrapper declares them, under the archived_ prefix, and when it no longer does.
		{name: "the Java bootstrap's repositories are skipped declared or archived",
			gitmodules: "[submodule \"qits-bootstrap-cli\"]\n" +
				"\tpath = components/qits-bootstrap/qits-bootstrap-cli\n" +
				"\turl = ../qits-bootstrap-cli.git\n" +
				"[submodule \"qits-bootstrap-javalib\"]\n" +
				"\tpath = components/qits-bootstrap/qits-bootstrap-javalib\n" +
				"\turl = ../qits-bootstrap-javalib.git\n" +
				"[submodule \"archived_qits-containers-javalib\"]\n" +
				"\tpath = components/qits-containers/archived_qits-containers-javalib\n" +
				"\turl = ../archived_qits-containers-javalib.git\n" +
				"[submodule \"qits-bootstrap-gocli\"]\n" +
				"\tpath = components/qits-bootstrap/qits-bootstrap-gocli\n" +
				"\turl = ../qits-bootstrap-gocli.git\n" +
				"[submodule \"qits-toggles-goservice\"]\n" +
				"\tpath = components/qits-toggles/qits-toggles-goservice\n" +
				"\turl = ../qits-toggles-goservice.git\n",
			platform: []string{"toggles-goservice", "nodes-control"},
			sources:  []string{"toggles-goservice", "nodes-control", "bootstrap-gocli", "landing-app", "public-ingress-golib"}},
		// Retired qits-system repositories (qits-5922, qits-5346): skipped while the wrapper still
		// declares them, excluded from both PlatformRepos and SourceRepos.
		{name: "retired qits-system repositories are excluded from build and sources",
			gitmodules: "[submodule \"qits-system-goservice\"]\n" +
				"\tpath = components/qits-system/qits-system-goservice\n" +
				"\turl = ../qits-system-goservice.git\n" +
				"[submodule \"qits-system-golib\"]\n" +
				"\tpath = components/qits-system/qits-system-golib\n" +
				"\turl = ../qits-system-golib.git\n" +
				"[submodule \"qits-system-runner-godaemon\"]\n" +
				"\tpath = components/qits-system/qits-system-runner-godaemon\n" +
				"\turl = ../qits-system-runner-godaemon.git\n",
			sources: []string{"bootstrap-gocli", "landing-app", "public-ingress-golib"}},
		// Defense-in-depth (qits-3743): an archived_ entry still present in .gitmodules is
		// excluded from PlatformRepos and SourceRepos while normal repositories stay included.
		{name: "archived repositories in gitmodules are excluded from the build list",
			gitmodules: "[submodule \"qits-toggles-goservice\"]\n" +
				"\tpath = components/qits-toggles/qits-toggles-goservice\n" +
				"\turl = ../qits-toggles-goservice.git\n" +
				"[submodule \"archived_qits-old-service\"]\n" +
				"\tpath = components/qits-old/archived_qits-old-service\n" +
				"\turl = ../archived_qits-old-service.git\n" +
				"[submodule \"qits-observability-service\"]\n" +
				"\tpath = components/qits-observability/qits-observability-service\n" +
				"\turl = ../archived_qits-observability-service.git\n" +
				"[submodule \"archived_qits-stt-service\"]\n" +
				"\tpath = components/qits-stt/qits-stt-service\n" +
				"\turl = ../qits-stt-service.git\n" +
				"[submodule \"qits-coding-agents\"]\n" +
				"\tpath = components/qits-agents/qits-coding-agents\n" +
				"\turl = ../qits-coding-agents.git\n",
			platform: []string{"coding-agents", "toggles-goservice", "nodes-control"},
			sources:  []string{"coding-agents", "toggles-goservice", "nodes-control", "bootstrap-gocli", "landing-app", "public-ingress-golib"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			state, _ := runStateTestDeclaring(t, c.gitmodules)
			runStateTestEqual(t, "PlatformRepos", state.PlatformRepos(), c.platform)
			if c.sources != nil {
				runStateTestEqual(t, "SourceRepos", state.SourceRepos(), c.sources)
			}
		})
	}

	none := platform.NewRunState()
	none.WrapperDir = filepath.Join(t.TempDir(), "no-wrapper-yet")
	// A cold start before the wrapper phase.
	runStateTestEqual(t, "PlatformRepos with no wrapper", none.PlatformRepos(), []string{})
}

func TestRunStateSupersededReposAreReadWhileDeclared(t *testing.T) {
	saved := model.SupersededRepos
	t.Cleanup(func() { model.SupersededRepos = saved })
	model.SupersededRepos = []string{"example-superseded-goservice"}

	state, _ := runStateTestDeclaring(t, "[submodule \"qits-example-superseded-goservice\"]\n"+
		"\tpath = components/qits-example/qits-example-superseded-goservice\n"+
		"\turl = ../qits-example-superseded-goservice.git\n")
	runStateTestEqual(t, "PlatformRepos", state.PlatformRepos(), []string(nil))
	runStateTestEqual(t, "SourceRepos", state.SourceRepos(),
		[]string{"bootstrap-gocli", "landing-app", "public-ingress-golib", "example-superseded-goservice"})
}

// The old layout is read the same way, because it is read rather than derived.
func TestRunStateAnArchetypeWrapperIsFollowedJustAsLiterally(t *testing.T) {
	state, temp := runStateTestDeclaring(t, "[submodule \"qits-toggles-goservice\"]\n"+
		"\tpath = services/qits-toggles-goservice\n")

	runStateTestEqual(t, "WrapperCheckout", state.WrapperCheckout("toggles-goservice"),
		filepath.Join(temp, "services/qits-toggles-goservice"))
}

// A repository the wrapper does not declare falls back to the layout its name implies — the cold
// start's answer, where there is no wrapper on the machine at all yet.
func TestRunStateAnUndeclaredRepositoryFallsBackToTheNamesLayout(t *testing.T) {
	state, temp := runStateTestDeclaring(t, "[submodule \"qits-toggles-goservice\"]\n"+
		"\tpath = components/qits-toggles/qits-toggles-goservice\n")

	runStateTestEqual(t, "WrapperPath(spa-idp)", state.WrapperPath("spa-idp"), "frontends/qits-idp-frontend")

	bare := platform.NewRunState()
	bare.WrapperDir = filepath.Join(temp, "not-cloned-yet")
	runStateTestEqual(t, "WrapperPath with no wrapper", bare.WrapperPath("toggles-goservice"),
		"services/qits-toggles-goservice")
}

// THE FILE IS RE-READ WHILE THERE IS STILL NOTHING TO READ. A cold start asks before the wrapper
// phase has cloned anything, and caching that answer would send the whole boot to the fallback
// layout for a wrapper that had since arrived.
func TestRunStateAWrapperThatArrivesMidRunIsPickedUp(t *testing.T) {
	temp := t.TempDir()
	state := platform.NewRunState()
	state.WrapperDir = temp
	runStateTestEqual(t, "before", state.WrapperPath("toggles-goservice"), "services/qits-toggles-goservice")

	os.WriteFile(filepath.Join(temp, estate.GitModulesFile), []byte("[submodule \"qits-toggles-goservice\"]\n"+
		"\tpath = components/qits-toggles/qits-toggles-goservice\n"), 0o644)

	runStateTestEqual(t, "after", state.WrapperPath("toggles-goservice"),
		"components/qits-toggles/qits-toggles-goservice")
}

// "HAS THIS WRAPPER ANY SUBMODULE CHECKED OUT" IS THE LINE BETWEEN A COLD START AND A
// HALF-INITIALISED CHECKOUT, and it is what SeedPhases.sources refuses on.
func TestRunStateAWrapperWithNoSubmoduleCheckedOutSaysSo(t *testing.T) {
	state, temp := runStateTestDeclaring(t, "[submodule \"qits-toggles-goservice\"]\n"+
		"\tpath = components/qits-toggles/qits-toggles-goservice\n")

	runStateTestEqual(t, "none checked out", state.WrapperInitialised(func(string) bool { return false }), false)
	runStateTestEqual(t, "one checked out", state.WrapperInitialised(func(dir string) bool {
		return dir == filepath.Join(temp, "components/qits-toggles/qits-toggles-goservice")
	}), true)
}
