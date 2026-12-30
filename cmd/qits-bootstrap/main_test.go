package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/ui"
)

// The command tree: the names, the refusals that need no daemon, and the bodies not ported yet.

func runArgs(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestTheCommandTree(t *testing.T) {
	for _, tc := range []struct {
		name   string
		args   []string
		code   int
		stdout string
		stderr string
	}{
		{"root help lists the visible commands", []string{"--help"}, 0,
			"Bring the qits platform up on this workstation, and take it down again.", ""},
		{"a command's help names its options", []string{"bootstrap", "-h"}, 0, "--android-signing-key-out=<dir>", ""},
		{"restore help names its options", []string{"restore", "-h"}, 0, "--restic-repository=<repo>", ""},
		{"restore refuses an unknown stage", []string{"restore", "--stage", "nope"}, 2, "", "unknown restore stage"},
		{"restore requires restic repository", []string{"restore", "--stage", "githost"}, 2, "", "restic repository is required"},
		{"the supervisor needs its state", []string{"progress-supervisor"}, 2, "", "Missing required option: '--state=<state>'"},
		{"the two sweeps are refused together", []string{"unwrap", "--with-volumes", "--with-data-volumes"}, 2, "",
			"two different sweeps"},
		{"order needs a wrapper", []string{"order"}, 2, "", "Missing required option: '--wrapper=<wrapper>'"},
		{"bootstrap-edge needs its environment file", []string{"bootstrap-edge"}, 1, "",
			"bootstrap-edge: QITS_BOOTSTRAP_INGRESS_INTERNAL_PORT is required"},
		{"an unknown option is named as typed", []string{"--domain", "x"}, 2, "", "Unknown option: '--domain'"},
		{"an unknown command is refused", []string{"nope"}, 2, "", "Unmatched argument at index 0: 'nope'"},
		{"a bad domain is refused before anything runs", []string{"bootstrap", "--domain", "bad_domain"}, 2, "",
			"is not a domain this platform can serve"},
		{"version prints nothing", []string{"-V"}, 0, "", ""},
	} {
		code, stdout, stderr := runArgs(tc.args...)
		if code != tc.code || !strings.Contains(stdout, tc.stdout) || !strings.Contains(stderr, tc.stderr) {
			t.Errorf("%s: exit %d\nstdout %q\nstderr %q", tc.name, code, stdout, stderr)
		}
	}
	if _, stdout, _ := runArgs("--help"); strings.Contains(stdout, "progress-supervisor") {
		t.Error("the hidden command is listed")
	}
}

// The hidden supervisor serves the journal it is pointed at until it is stopped.
func TestTheSupervisorReplacesTheSnapshotUntilStopped(t *testing.T) {
	file := filepath.Join(t.TempDir(), "progress.json")
	if err := os.WriteFile(file, []byte(`{"seq":7,"phases":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	var stdout, stderr bytes.Buffer
	if code := run(ctx, []string{"progress-supervisor", "--state", file}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	if got := ui.PublishedState().SnapshotJSON(); !strings.Contains(got, `"phases":[]`) {
		t.Errorf("the published snapshot is %q", got)
	}
}

func TestTheRepeatableSanAndTheOptionalBooleans(t *testing.T) {
	var sans repeated
	_ = sans.Set("status.acme")
	_ = sans.Set("x.example.eu")
	if sans.String() != "status.acme,x.example.eu" {
		t.Error(sans.String())
	}
	var b optionalBool
	if b.value != nil {
		t.Error("given")
	}
	_ = b.Set("true")
	if b.value == nil || !*b.value {
		t.Error("not given")
	}
}
