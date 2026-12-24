//go:build port_seed

package phases

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/ingress"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// seedPreOrdered is a phase context that keeps the statuses and warnings in one list beside the
// commands, and the notes apart.
type seedPreOrdered struct {
	order *[]string
	notes []string
}

func (c *seedPreOrdered) Log(string)                  { /* not what this test is about */ }
func (c *seedPreOrdered) Status(status string)        { *c.order = append(*c.order, "status "+status) }
func (c *seedPreOrdered) Note(note string)            { c.notes = append(c.notes, note) }
func (c *seedPreOrdered) Warn(message string)         { *c.order = append(*c.order, "warn "+message) }
func (c *seedPreOrdered) Then(phases ...engine.Phase) {}

func seedPreSkipped(t *testing.T, err error, contains string) {
	t.Helper()
	reason, ok := engine.IsSkip(err)
	if !ok {
		t.Fatalf("not a skip: %v", err)
	}
	if !strings.Contains(reason, contains) {
		t.Fatalf("skip %q lacks %q", reason, contains)
	}
}

// theTlsHandoffGivesThePublicTlsPortToTheSeedRegistry: REGISTRY-TLS-HANDOFF: A TLS INGRESS GIVES
// 443 TO THE SEED REGISTRY AND KEEPS THE PROGRESS PAGE ON 80 (qits-3273). Every image push goes to
// registry.qits.<domain>, which arrives on this host's 443, and only the seed registry can answer
// it there. The ingress container is replaced by a port-80-only one, and the mode it records is
// the plain-HTTP one, so a retry does not bind 443 again.
func TestSeedPhasesTheTlsHandoffGivesThePublicTlsPortToTheSeedRegistry(t *testing.T) {
	var removed, order []string
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		line := strings.Join(argv, " ")
		switch {
		case strings.HasPrefix(line, "docker rm -f"):
			removed = append(removed, argv[len(argv)-1])
			order = append(order, "rm "+argv[len(argv)-1])
			return proctest.OK()
		case line == "docker ps -a --format {{.Names}}":
			if len(removed) == 0 {
				return proctest.OK(ingress.Container)
			}
			return proctest.OK()
		case strings.HasPrefix(line, "docker inspect --type container -f {{.Config.Image}}"):
			return proctest.OK("qits-bootstrap:abc")
		}
		return proctest.OK()
	})
	b := testBoot(t, map[string]string{"QITS_DOMAIN": "wohlben.eu", "QITS_BOOTSTRAP_INGRESS_PUBLIC": "true"},
		runner, nil)
	b.deriveEstateFrom(seedPreFixture())
	envFile := filepath.Join(t.TempDir(), "ingress.env")
	if err := os.WriteFile(envFile, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	b.IngressState.EnvFile = envFile
	b.State.BootstrapIngressEnvFile = envFile
	// Undecided, a public ingress reads as PUBLIC_TLS — what a re-bootstrap with a retained
	// certificate pair runs in.
	if b.Ingress.Mode() != ingress.PublicTLS {
		t.Fatalf("mode %v", b.Ingress.Mode())
	}
	ctx := &seedPreOrdered{order: &order}
	pause := seedHandoffNotice
	seedHandoffNotice = 0
	err := newSeedPhases(b).registryTlsHandoff().Action(context.Background(), ctx)
	seedHandoffNotice = pause
	if err != nil {
		t.Fatal(err)
	}

	// THE OPERATOR IS TOLD, before the door moves: the status line is what an open progress
	// page receives live and what the console prints, and it comes before the old ingress
	// goes. The note — console header, the page's phase list, state.json — keeps the address.
	if len(order) != 2 {
		t.Fatalf("order %v", order)
	}
	if !strings.HasPrefix(order[0], "status THE PROGRESS PAGE MOVES to http://wohlben.eu") ||
		!strings.Contains(order[0], "https://wohlben.eu goes to the platform's registry") {
		t.Errorf("order[0] %q", order[0])
	}
	if order[1] != "rm "+ingress.Container {
		t.Errorf("order[1] %q", order[1])
	}
	if len(ctx.notes) != 1 || !strings.Contains(ctx.notes[0], "the progress page is now http://wohlben.eu") ||
		!strings.Contains(ctx.notes[0], "https://wohlben.eu is the registry's") {
		t.Errorf("notes %v", ctx.notes)
	}
	if b.State.ProgressMovedTo != "http://wohlben.eu" {
		t.Errorf("moved to %q", b.State.ProgressMovedTo)
	}
	if address, _ := b.Ingress.ProgressAddress(); address != "http://wohlben.eu" {
		t.Errorf("progress address %q", address)
	}
	if len(removed) != 1 || removed[0] != ingress.Container {
		t.Errorf("removed %v", removed)
	}
	if b.Ingress.Mode() != ingress.PublicHTTP {
		t.Errorf("mode %v", b.Ingress.Mode())
	}
	var started []string
	for _, argv := range runner.Argv {
		if len(argv) > 2 && argv[1] == "run" && seedContains(argv, ingress.Container) {
			started = argv
			break
		}
	}
	if started == nil {
		t.Fatalf("no ingress started in %v", runner.Lines())
	}
	// Asserted directly, never as a joined substring: the argv carries the test's temporary
	// path, whose random number occasionally contains "443" itself.
	var published []string
	for i := 0; i < len(started)-1; i++ {
		if started[i] == "-p" {
			published = append(published, started[i+1])
		}
	}
	if len(published) != 1 || published[0] != "80:8080" {
		t.Errorf("published %v", published)
	}
	written, err := os.ReadFile(b.IngressState.EnvFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(written), "QITS_BOOTSTRAP_INGRESS_MODE=PUBLIC_HTTP") ||
		strings.Contains(string(written), "TLS_PORT") {
		t.Errorf("env file %q", written)
	}
	// A second pass has nothing left to give.
	err = newSeedPhases(b).registryTlsHandoff().Action(context.Background(), &recorder{})
	seedPreSkipped(t, err, "holds no 443 (PUBLIC_HTTP)")
}

// theTlsHandoffIsANoOpWhenTheIngressHoldsNoTlsPort: an ingress that never held 443 — or none at
// all — has nothing to hand over.
func TestSeedPhasesTheTlsHandoffIsANoOpWhenTheIngressHoldsNoTlsPort(t *testing.T) {
	for _, env := range []map[string]string{
		{"QITS_DOMAIN": "wohlben.eu", "QITS_BOOTSTRAP_INGRESS_PUBLIC": "false"},
		{"QITS_DOMAIN": "wohlben.eu", "QITS_BOOTSTRAP_INGRESS": "false"},
	} {
		runner := proctest.NewScripted(func([]string) proc.ProcessResult { return proctest.OK() })
		b := testBoot(t, env, runner, nil)
		b.deriveEstateFrom(seedPreFixture())
		err := newSeedPhases(b).registryTlsHandoff().Action(context.Background(), &recorder{})
		if _, ok := engine.IsSkip(err); !ok {
			t.Fatalf("%v: not a skip: %v", env, err)
		}
		for _, argv := range runner.Argv {
			if seedContains(argv, "rm") || seedContains(argv, "run") {
				t.Errorf("%v: %v", env, argv)
			}
		}
	}
}

// onlyADeployerManagedEdgeCountsAsLive: the deployer's registry is a service under the bare alias
// (the swarm driver's shape) or a qits-pd- container (the docker driver's). The seed stack's own,
// qits_<alias>, is not the deployer's: that is the bootstrap's, and the ingress stands beside it
// for the whole local-build step (qits-3273: the last seed deploy, no edge).
func TestSeedPhasesOnlyADeployerManagedEdgeCountsAsLive(t *testing.T) {
	cases := []struct {
		running, services []string
		want              bool
	}{
		{nil, []string{"prod-qits-artifacts-goservice"}, true},
		{[]string{"qits-pd-prod-qits-artifacts-goservice-1a2b3c4d"}, nil, true},
		{[]string{"qits_prod-qits-artifacts-goservice.1.xyz"}, []string{"qits_prod-qits-artifacts-goservice"}, false},
		// Another application's deployment is not the registry's.
		{nil, []string{"prod-qits-ci"}, false},
	}
	for _, c := range cases {
		if got := seedDeployerManagedEdge(c.running, c.services, "prod"); got != c.want {
			t.Errorf("%v %v: got %v", c.running, c.services, got)
		}
	}
}

// aRerunOverADeployedEdgeStartsNoBootstrapIngress: A RERUN OVER A DEPLOYED EDGE STARTS NO INGRESS:
// neither phase does anything but look, because a second door would bind 80/443 against the
// platform's own. The edge's seed deploy is in the middle of the boot now, so this is the common
// rerun.
func TestSeedPhasesARerunOverADeployedEdgeStartsNoBootstrapIngress(t *testing.T) {
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		if strings.HasPrefix(strings.Join(argv, " "), "docker service ls") {
			return proctest.OK("prod-qits-artifacts-goservice", "qits_prod-qits-githost")
		}
		return proctest.OK()
	})
	b := testBoot(t, map[string]string{}, runner, nil)
	b.deriveEstateFrom(seedPreFixture())
	seed := newSeedPhases(b)
	for _, phase := range []engine.Phase{seed.bootstrapIngressPrepare(), seed.bootstrapIngressStart()} {
		err := phase.Action(context.Background(), &recorder{})
		t.Run(phase.ID, func(t *testing.T) { seedPreSkipped(t, err, "prod-qits-artifacts-goservice is live") })
	}
	for _, line := range runner.Lines() {
		if !strings.HasPrefix(line, "docker ps --format") && !strings.HasPrefix(line, "docker service ls") {
			t.Errorf("unexpected %q", line)
		}
	}
	if b.IngressState.EnvFile != "" || b.State.BootstrapIngressEnvFile != "" {
		t.Errorf("an env file: %q", b.IngressState.EnvFile)
	}
}
