//go:build port_seed && port_pipeline && port_rest

package phases

import (
	"context"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// aFirstBootOnAHostWithNoUsableNameIsRefusedBeforeAnyBuild: a first boot on a host whose name no
// target can have is refused at once too (qits-4999). It reads the name through
// PipelinePhases.wantedTargetName and requireNewTargetName and HostJoin.shortName, so it is built
// only when those ports are in the build too.
func TestSeedPhasesAFirstBootOnAHostWithNoUsableNameIsRefusedBeforeAnyBuild(t *testing.T) {
	host := "my_host.example.org"
	b := seedPreSystemBoot(t, proctest.NewScripted(func([]string) proc.ProcessResult { return proctest.OK(host) }))
	b.hostMemory = func() int64 { return 16 << 30 }
	err := newSeedPhases(b).recordedState().Action(context.Background(), &recorder{})
	if err == nil || !strings.Contains(err.Error(), "'my_host' cannot be the name of this host's target") ||
		!strings.Contains(err.Error(), "QITS_TARGET_NAME") {
		t.Fatalf("got %v", err)
	}

	host = "Ubuntu-16GB-fsn1-1.example.org"
	rec := &recorder{}
	if err := newSeedPhases(b).recordedState().Action(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	named := false
	for _, line := range rec.logs {
		named = named || strings.HasSuffix(line, "named ubuntu-16gb-fsn1-1")
	}
	if !named {
		t.Errorf("logs %v", rec.logs)
	}
}
