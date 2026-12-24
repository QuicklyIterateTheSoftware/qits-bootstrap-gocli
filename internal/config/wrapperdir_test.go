package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The CLI lives inside the wrapper, so it can find the wrapper. These are the walk's claims; the
// old default was ".", which was right from exactly one directory.

func mkdirs(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// wrapper is a wrapper checkout, as the marker sees it: submodules named in .gitmodules.
func wrapper(t *testing.T, temp, name string) string {
	root := mkdirs(t, filepath.Join(temp, name))
	write(t, filepath.Join(root, ".gitmodules"), "[submodule \"qits-platform-artifacts\"]\n"+
		"\tpath = services/qits-platform-artifacts\n"+
		"\turl = https://example.invalid/qits-platform-artifacts.git\n")
	return root
}

func detected(t *testing.T, from, want string) {
	t.Helper()
	got, ok := DetectWrapper(from)
	if want == "" {
		if ok {
			t.Errorf("detected %s from %s, want none", got, from)
		}
		return
	}
	if !ok || got != want {
		t.Errorf("detected %q (%v) from %s, want %s", got, ok, from, want)
	}
}

func TestTheCliFindsTheWrapperItLivesIn(t *testing.T) {
	root := wrapper(t, t.TempDir(), "qits-qits")
	detected(t, mkdirs(t, filepath.Join(root, "cli/qits-cli-bootstrap")), root)
}

// A checkout whose .gitmodules is missing or unreadable is still a wrapper if the submodule is on
// disk — which is what a `git submodule update --init` leaves behind.
func TestAServicesDirectoryIsMarkerEnoughOnItsOwn(t *testing.T) {
	root := mkdirs(t, filepath.Join(t.TempDir(), "no-gitmodules"))
	mkdirs(t, filepath.Join(root, "services/qits-artifacts"))
	detected(t, filepath.Join(root, "services/qits-artifacts"), root)
}

// BOTH SPELLINGS OF THE STORE'S DIRECTORY ARE A WRAPPER.
func TestThePreSplitSpellingIsStillAWrapper(t *testing.T) {
	root := mkdirs(t, filepath.Join(t.TempDir(), "pre-split"))
	mkdirs(t, filepath.Join(root, "services/qits-platform-artifacts"))
	if !IsWrapper(root) {
		t.Error("not a wrapper")
	}
}

// THE COMPONENT LAYOUT IS A WRAPPER TOO, AND THIS IS THE TEST THE FLIP WOULD HAVE BROKEN.
func TestAComponentLayoutWrapperIsFoundJustTheSame(t *testing.T) {
	root := mkdirs(t, filepath.Join(t.TempDir(), "components-layout"))
	write(t, filepath.Join(root, ".gitmodules"), "[submodule \"qits-artifacts\"]\n"+
		"\tpath = components/qits-artifacts/qits-artifacts\n\turl = ../qits-artifacts.git\n"+
		"\tignore = all\n\tbranch = main\n\tupdate = merge\n")
	here := mkdirs(t, filepath.Join(root, "components/qits-bootstrap/qits-cli-bootstrap"))
	if !IsWrapper(root) {
		t.Error("not a wrapper")
	}
	detected(t, here, root)
}

// THE RENAMED STORE IS A WRAPPER, AND SO IS EVERY CHECKOUT THAT PREDATES THE RENAME.
func TestTheRenamedStoreIsTheMarkerAndTheOldNamesStillAre(t *testing.T) {
	temp := t.TempDir()
	root := mkdirs(t, filepath.Join(temp, "renamed"))
	write(t, filepath.Join(root, ".gitmodules"), "[submodule \"qits-artifacts-service\"]\n"+
		"\tpath = components/qits-artifacts/qits-artifacts-service\n\turl = ../qits-artifacts-service.git\n")
	if !IsWrapper(root) {
		t.Error("not a wrapper")
	}
	detected(t, mkdirs(t, filepath.Join(root, "components/qits-bootstrap/qits-bootstrap-cli")), root)

	// And the same checkout with no readable .gitmodules: the directory arm knows it too.
	onDisk := mkdirs(t, filepath.Join(temp, "renamed-no-gitmodules"))
	mkdirs(t, filepath.Join(onDisk, "components/qits-artifacts/qits-artifacts-service"))
	if !IsWrapper(onDisk) {
		t.Error("the directory arm missed it")
	}
}

// THE GO REGISTRY IS THE MARKER ONCE THE JAVA SERVICE LEFT THE WRAPPER (qits-3560).
func TestTheGoRegistryIsTheMarkerWithoutTheJavaService(t *testing.T) {
	temp := t.TempDir()
	root := mkdirs(t, filepath.Join(temp, "go-registry"))
	write(t, filepath.Join(root, ".gitmodules"), "[submodule \"qits-artifacts-goservice\"]\n"+
		"\tpath = components/qits-artifacts/qits-artifacts-goservice\n\turl = ../qits-artifacts-goservice.git\n")
	if !IsWrapper(root) {
		t.Error("not a wrapper")
	}
	onDisk := mkdirs(t, filepath.Join(temp, "go-registry-no-gitmodules"))
	mkdirs(t, filepath.Join(onDisk, "components/qits-artifacts/qits-artifacts-goservice"))
	if !IsWrapper(onDisk) {
		t.Error("the directory arm missed it")
	}
}

// The same wrapper with no readable .gitmodules: the directory on disk is the second arm.
func TestAComponentDirectoryIsMarkerEnoughOnItsOwn(t *testing.T) {
	root := mkdirs(t, filepath.Join(t.TempDir(), "no-gitmodules-components"))
	store := mkdirs(t, filepath.Join(root, "components/qits-artifacts/qits-artifacts"))
	detected(t, store, root)
}

func TestAGitmodulesNamingSomethingElseIsNotAWrapper(t *testing.T) {
	other := mkdirs(t, filepath.Join(t.TempDir(), "someone-elses-repo"))
	write(t, filepath.Join(other, ".gitmodules"), "[submodule \"vendor/thing\"]\n"+
		"\tpath = vendor/thing\n\turl = https://example.invalid/thing.git\n")
	if IsWrapper(other) {
		t.Error("someone else's repository is a wrapper")
	}
	detected(t, other, "")
}

// A PLATFORM REPOSITORY THAT EMBEDS ANOTHER ONE IS NOT A WRAPPER.
func TestAServiceEmbeddingItsFrontendIsNotAWrapper(t *testing.T) {
	service := mkdirs(t, filepath.Join(t.TempDir(), "qits-ci"))
	write(t, filepath.Join(service, ".gitmodules"), "[submodule \"qits-spa-ci\"]\n"+
		"\tpath = service/src/main/webui\n\turl = ../qits-spa-ci.git\n"+
		"[submodule \"qits-eventstream\"]\n\tpath = lib/qits-eventstream\n\turl = ../qits-eventstream.git\n")
	if IsWrapper(service) {
		t.Error("a service is a wrapper")
	}
}

func TestTheFirstHitWinsWhenAWrapperSitsInsideAnother(t *testing.T) {
	outer := wrapper(t, t.TempDir(), "outer")
	inner := mkdirs(t, filepath.Join(outer, "nested/inner"))
	write(t, filepath.Join(inner, ".gitmodules"), "[submodule \"a\"]\n\tpath = services/qits-platform-artifacts\n")
	detected(t, filepath.Join(inner, "cli"), inner)
}

func TestAnExplicitValueWinsAndIsNotSecondGuessed(t *testing.T) {
	temp := t.TempDir()
	root := wrapper(t, temp, "qits-qits")
	elsewhere := mkdirs(t, filepath.Join(temp, "elsewhere"))
	resolved, err := ResolveWrapper(elsewhere, root)
	if err != nil || resolved.Path != elsewhere || resolved.How != "configured" {
		t.Error(resolved, err)
	}
}

func TestABlankValueIsNoValue(t *testing.T) {
	root := wrapper(t, t.TempDir(), "qits-qits")
	resolved, err := ResolveWrapper("   ", filepath.Join(root, "cli/qits-cli-bootstrap"))
	if err != nil || resolved.Path != root || !strings.HasPrefix(resolved.How, "detected from ") {
		t.Error(resolved, err)
	}
}

func TestHowItWasFoundIsPartOfTheAnswer(t *testing.T) {
	root := wrapper(t, t.TempDir(), "qits-qits")
	here := mkdirs(t, filepath.Join(root, "cli/qits-cli-bootstrap"))
	resolved, err := ResolveWrapper("", here)
	if err != nil || resolved.Path != root || resolved.How != "detected from "+here {
		t.Error(resolved, err)
	}
}

func TestNothingFoundNamesBothWaysOut(t *testing.T) {
	nowhere := mkdirs(t, filepath.Join(t.TempDir(), "nowhere/deep"))
	_, err := ResolveWrapper("", nowhere)
	containsAll(t, "nowhere", err, "run this from inside the qits-qits checkout", "QITS_WRAPPER_DIR")
}

// The cold start. Nothing to walk to and nothing configured, so the answer is the working
// directory's own qits-qits — a path that does not exist yet, which the boot's wrapper phase
// clones into.
func TestABareMachineIsAnsweredWithWhereTheWrapperWillBeCloned(t *testing.T) {
	bare := mkdirs(t, filepath.Join(t.TempDir(), "bare"))
	resolved := ResolveWrapperOrClone("", bare)
	if resolved.Path != filepath.Join(bare, "qits-qits") || resolved.How != "not on this machine yet" {
		t.Error(resolved)
	}
	if _, err := os.Stat(resolved.Path); !os.IsNotExist(err) {
		t.Error("the cold answer exists")
	}
}

func TestACheckoutThatIsThereBeatsTheColdAnswer(t *testing.T) {
	temp := t.TempDir()
	root := wrapper(t, temp, "qits-qits")
	here := mkdirs(t, filepath.Join(root, "cli/qits-cli-bootstrap"))
	if got := ResolveWrapperOrClone("", here).Path; got != root {
		t.Error(got)
	}
	if got := ResolveWrapperOrClone(root, temp).Path; got != root {
		t.Error(got)
	}
}
