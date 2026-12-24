package phases

import (
	"context"
	"os"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// Not in the Java tests: how store-seed parts a module it passes by from one that stops it.

// A platform module whose version is no calver is passed by with a warning, as the Java's
// Module.release() throws "… is no platform release" into goStoreSeed's catch — and nothing is
// packed from whatever release tag happens to be the oldest.
func TestStoreSeedAModuleWhoseVersionIsNoReleaseIsNamedAndNotSent(t *testing.T) {
	r := seedStoreBoot(t)
	r.repository("idp", "2026.1220.103", map[string]string{"go.mod": strings.Replace(seedStoreRequires,
		"require (\n", "require (\n\tqits.qits-dev.eu/qits-events-golden-masters v1.2.3\n", 1),
		"go.sum": seedStoreSums})

	r.seed()

	for _, file := range r.sentKeys() {
		if strings.Contains(file, "v1.2.3") {
			t.Errorf("sent %s", file)
		}
	}
	warned := r.warned()
	if len(warned) != 1 || !seedStoreAny(warned, "v1.2.3 is no platform release", "(pinned by qits-idp-goservice/go.mod)") {
		t.Errorf("warned %q", warned)
	}
}

// seedStoreArchives is the boot's runner with every git archive written over by bytes that are no
// zip: the archive is there, and unreadable.
type seedStoreArchives struct{ proc.Runner }

func (s seedStoreArchives) Run(ctx context.Context, cmd *proc.Cmd, sink func(string)) proc.ProcessResult {
	argv := cmd.Argv()
	for i, arg := range argv {
		if arg == "archive" {
			for j := i; j < len(argv)-1; j++ {
				if argv[j] == "-o" {
					_ = os.WriteFile(argv[j+1], []byte("no zip"), 0o644)
					return proc.ProcessResult{}
				}
			}
		}
	}
	return s.Runner.Run(ctx, cmd, sink)
}

// An archive that cannot be read stops store-seed, as the Java's IOException out of
// GoModuleZip.pack does: no catch of goStoreSeed takes it. An archive without the module stays a
// warning.
func TestStoreSeedAnUnreadableArchiveStopsThePhase(t *testing.T) {
	r := seedStoreBoot(t)
	r.repository("idp", "2026.1220.103", map[string]string{"go.mod": seedStoreRequires, "go.sum": seedStoreSums})
	r.boot.Git = platform.NewGit(seedStoreArchives{r.boot.Runner})

	err := newSeedPhases(r.boot).storeSeed().Action(context.Background(), r.rec)
	if err == nil {
		t.Fatalf("store-seed went on; warned %q", r.warned())
	}
	if len(r.warned()) != 0 {
		t.Errorf("warned %q", r.warned())
	}
}
