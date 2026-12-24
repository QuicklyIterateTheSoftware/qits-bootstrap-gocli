package phases

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// A clone the network lost is tried again; one the remote refused is not (qits-4838).
// Java: BootFetchTest.

const bootFetchURL = "https://git.example.test/org/qits-dns-service.git"

type bootFetchRun struct {
	tries int
	clock fakeClock
	pc    recorder
}

// fetch is failures of failure first, then a clone that works.
func (r *bootFetchRun) fetch(failure proc.ProcessResult, failures int) error {
	return bootFetchRetrying(context.Background(), &r.pc, "clone of qits-dns-service", bootFetchURL, "the hint",
		func(context.Context) (proc.ProcessResult, error) {
			r.tries++
			if r.tries <= failures {
				return failure, nil
			}
			return proc.ProcessResult{}, nil
		}, r.clock.now, r.clock.sleep)
}

func TestBootFetchAResetConnectionIsTriedAgainAfterAPause(t *testing.T) {
	var r bootFetchRun
	if err := r.fetch(failed("fatal: unable to access '"+bootFetchURL+"': Recv failure: Connection reset by peer"), 2); err != nil {
		t.Fatal(err)
	}
	if r.tries != 3 || r.clock.millis != 30_000 || len(r.pc.logs) != 2 {
		t.Fatalf("tries %d, clock %d, logs %q", r.tries, r.clock.millis, r.pc.logs)
	}
	for _, want := range []string{"clone of qits-dns-service", "try 1 of 4 failed", "Connection reset by peer"} {
		if !strings.Contains(r.pc.logs[0], want) {
			t.Errorf("%q lacks %q", r.pc.logs[0], want)
		}
	}
}

func TestBootFetchTheTriesEnd(t *testing.T) {
	var r bootFetchRun
	err := r.fetch(failed("fatal: early EOF"), 99)
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"clone of qits-dns-service from " + bootFetchURL + " failed 4 times", "early EOF"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q lacks %q", err, want)
		}
	}
	if r.tries != 4 {
		t.Errorf("tries %d", r.tries)
	}
}

func TestBootFetchARefusalIsNotTriedAgainAndNamesTheRepository(t *testing.T) {
	for _, words := range []string{
		"remote: Repository not found.",
		"fatal: could not read Username for 'https://git.example.test': terminal prompts disabled",
		"fatal: Authentication failed for '" + bootFetchURL + "'",
		"git@git.example.test: Permission denied (publickey).",
		"fatal: Remote branch main not found in upstream origin",
	} {
		t.Run(words, func(t *testing.T) {
			var r bootFetchRun
			err := r.fetch(failed(words), 99)
			if err == nil {
				t.Fatal("no error")
			}
			for _, want := range []string{bootFetchURL, "It may be private", words} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%q lacks %q", err, want)
				}
			}
			if r.tries != 1 {
				t.Errorf("tries %d", r.tries)
			}
		})
	}
}

// A pull that cannot fast-forward is no network error: once, with the caller's hint.
func TestBootFetchAMovedHistoryIsNotTriedAgain(t *testing.T) {
	var r bootFetchRun
	err := r.fetch(failed("fatal: Not possible to fast-forward, aborting."), 99)
	if err == nil || !strings.Contains(err.Error(), "the hint") {
		t.Fatalf("error %v", err)
	}
	if r.tries != 1 {
		t.Errorf("tries %d", r.tries)
	}
}

// A clone that worked and cannot be put in place stops the fetch at once, untried again: the
// Java's UncheckedIOException out of the supplier. Not in the Java tests.
func TestBootFetchACloneThatCannotBePutInPlaceIsNotTriedAgain(t *testing.T) {
	parent := t.TempDir()
	to := filepath.Join(parent, "qits-dns-service")
	clones := 0
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		clones++
		// git made the clone beside its place, and meanwhile something filled the place: the
		// rename is refused with "directory not empty", which no retry mends.
		if err := os.MkdirAll(argv[len(argv)-1], 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(to, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(to, "x"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		return proctest.OK()
	})
	b := testBoot(t, map[string]string{}, runner, nil)
	pc := &recorder{}

	err := newSeedPhases(b).fetchClone(context.Background(), pc, "clone of qits-dns-service", bootFetchURL,
		"the hint", to)
	if err == nil || !strings.HasPrefix(err.Error(), "cannot put the clone of "+bootFetchURL+" at "+to) {
		t.Fatalf("err %v", err)
	}
	if clones != 1 {
		t.Errorf("cloned %d times", clones)
	}
}
