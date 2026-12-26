package phases

import (
	"context"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// What preflight does about the daemon's swarm, state by state. One state is repaired and every
// other one stops the run, because initialising over a swarm that is somebody else's tears a
// machine out of a cluster it belongs to. Java: SwarmPreflightTest.

// seedPreAnswering is the answers in order, so a call that should not happen runs out of script
// and shows up.
func seedPreAnswering(answers ...proc.ProcessResult) *proctest.Scripted {
	queue := append([]proc.ProcessResult(nil), answers...)
	return proctest.NewScripted(func(argv []string) proc.ProcessResult {
		if len(queue) == 0 {
			return proctest.Failed("unexpected: " + strings.Join(argv, " "))
		}
		next := queue[0]
		queue = queue[1:]
		return next
	})
}

func seedPreInitCalled(runner *proctest.Scripted) bool {
	for _, line := range runner.Lines() {
		if strings.Contains(line, "swarm init") {
			return true
		}
	}
	return false
}

func TestSwarmPreflight(t *testing.T) {
	cases := []struct {
		name     string
		answers  []proc.ProcessResult
		want     string
		errHas   []string
		initRuns bool
	}{
		{name: "aDaemonInNobodysSwarmIsMadeOne", answers: []proc.ProcessResult{
			proctest.OK("inactive false"), proctest.OK("Swarm initialized: current node is now a manager."),
			proctest.OK("active true")}, want: "active (initialised by this run)", initRuns: true},
		{name: "anActiveManagerIsLeftAlone", answers: []proc.ProcessResult{proctest.OK("active true")},
			want: "active"},
		// Active, but taking its orders from a manager elsewhere: it creates no overlay of its own.
		{name: "aWorkerStopsTheRunUntouched", answers: []proc.ProcessResult{proctest.OK("active false")},
			errHas: []string{"active but not a manager", "WORKER"}},
		{name: "aJoinInFlightStopsTheRunUntouched", answers: []proc.ProcessResult{proctest.OK("pending true")},
			errHas: []string{"pending", "docker swarm leave --force"}},
		{name: "aLockedSwarmStopsTheRunUntouched", answers: []proc.ProcessResult{proctest.OK("locked true")},
			errHas: []string{"locked", "docker swarm unlock"}},
		// A daemon that did not answer at all is a state like any other: named, and not repaired.
		{name: "anUnreadableStateStopsTheRunUntouched",
			answers: []proc.ProcessResult{proctest.Failed("Cannot connect to the daemon")},
			errHas:  []string{"unknown"}},
		// The multi-interface host: docker will not choose the address, and neither can this run —
		// it is a container, so the routes it reads are docker's. What it owes the operator is the
		// command.
		{name: "anInitThatCannotChooseAnAddressSaysWhatToRunByHand", answers: []proc.ProcessResult{
			proctest.OK("inactive false"),
			proctest.Failed("Error response from daemon: could not choose an IP address to advertise " +
				"since this system has multiple addresses on different interfaces (172.17.0.1 on " +
				"docker0 and 192.168.1.10 on eth0) - specify one with --advertise-addr")},
			errHas: []string{"`docker swarm init --advertise-addr <ip> --task-history-limit 2`"}, initRuns: true},
		{name: "anInitThatFailedForAnyOtherReasonSaysDockersOwnWords", answers: []proc.ProcessResult{
			proctest.OK("inactive false"), proctest.Failed("Error response from daemon: address already in use")},
			errHas: []string{"address already in use"}, initRuns: true},
		// Read back rather than trusted: what the phases after this one need is a daemon that says so.
		{name: "anInitThatChangedNothingIsStillAFailure", answers: []proc.ProcessResult{
			proctest.OK("inactive false"), proctest.OK("Swarm initialized"), proctest.OK("inactive false")},
			errHas: []string{"still says inactive"}, initRuns: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			runner := seedPreAnswering(c.answers...)
			got, err := seedEnsureSwarm(context.Background(), platform.NewDocker(runner), nil)
			if c.errHas == nil {
				if err != nil || got != c.want {
					t.Fatalf("got %q, %v; want %q", got, err, c.want)
				}
			} else {
				if err == nil {
					t.Fatalf("got %q, want an error", got)
				}
				for _, has := range c.errHas {
					if !strings.Contains(err.Error(), has) {
						t.Errorf("error %q does not contain %q", err, has)
					}
				}
			}
			if c.initRuns {
				if !seedPreInitCalled(runner) {
					t.Errorf("no docker swarm init in %v", runner.Lines())
				}
			} else if seedPreInitCalled(runner) {
				t.Errorf("swarm init ran: %v", runner.Lines())
			}
			if c.name == "aDaemonInNobodysSwarmIsMadeOne" && !seedContains(runner.Lines(), "docker swarm init --task-history-limit 2") {
				t.Errorf("lines %v lack exactly `docker swarm init --task-history-limit 2`", runner.Lines())
			}
		})
	}
}
