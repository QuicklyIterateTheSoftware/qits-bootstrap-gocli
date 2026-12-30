package platform

import (
	"strings"
	"testing"
)

func targetSlotsGiBOf(amount float64) int64 {
	return int64(amount * 1024 * 1024 * 1024)
}

// A machine the train cannot get through on is named, with what it has and what it needs.
func TestTargetSlotsAMachineTooSmallForTheTrainIsRefused(t *testing.T) {
	if got := ReleaseRefusal(targetSlotsGiBOf(15.2)); got != "" {
		t.Errorf("15.2 GiB refused: %s", got)
	}
	if got := ReleaseRefusal(0); got != "" {
		t.Errorf("unreadable refused: %s", got)
	}
	refusal := ReleaseRefusal(targetSlotsGiBOf(7.6))
	for _, want := range []string{"host 7.6 GiB, and it needs 15 GiB", "one step of them asks for up to 10240 MB"} {
		if !strings.Contains(refusal, want) {
			t.Errorf("refusal %q lacks %q", refusal, want)
		}
	}
}

func TestTargetSlotsReadsThisHostsMemory(t *testing.T) {
	if got := HostMemoryBytes(); got <= targetSlotsGiBOf(0.5) {
		t.Fatalf("HostMemoryBytes = %d", got)
	}
}

func TestTargetSlotsDescribesTheHostForTheBootLog(t *testing.T) {
	if got := DescribeHostMemory(targetSlotsGiBOf(15.2)); got != "host 15.2 GiB" {
		t.Errorf("describe = %q", got)
	}
	if got := DescribeHostMemory(0); got != "host memory unreadable" {
		t.Errorf("describe = %q", got)
	}
}
