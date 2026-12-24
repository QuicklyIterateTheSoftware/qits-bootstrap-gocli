package platform

import (
	"strings"
	"testing"
)

// The formula, at the sizes that made it: a 16 GB VPS holds one workspace and one desk — the
// smallest answer is never zero and never under the reservations.

func targetSlotsGiBOf(amount float64) int64 {
	return int64(amount * 1024 * 1024 * 1024)
}

func TestTargetSlotsAgentSlotsFor(t *testing.T) {
	cases := []struct {
		name  string
		bytes int64
		want  int
	}{
		// 16 - 10 leaves 6, one slot of 4 GiB.
		{"a sixteen GiB host has one agent slot", targetSlotsGiBOf(16), 1},
		// What `free` reports on a 16 GB VPS — the firmware and the kernel take the rest.
		{"the figure a sixteen gigabyte VPS actually reports has one agent slot", targetSlotsGiBOf(15.2), 1},
		// 32 - 10 = 22, five slots of 4 GiB.
		{"a thirty-two GiB host has five agent slots", targetSlotsGiBOf(32), 5},
		// Under the reserve, and still ONE: a drained target is no target.
		{"a host smaller than the reserve still has one agent slot", targetSlotsGiBOf(8), 1},
		// An unreadable host memory is the smallest host, never zero slots.
		{"an unreadable host has one agent slot", 0, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := AgentSlotsFor(c.bytes); got != c.want {
				t.Fatalf("AgentSlotsFor = %d, want %d", got, c.want)
			}
		})
	}
}

// What the target offers to releases (qits-4827): enough for the train's largest command on the
// smallest machine, half of a larger one, and what is left holds the platform either way.
func TestTargetSlotsTheReleaseMemoryHoldsTheTrainsLargestStepAndLeavesThePlatformItsOwn(t *testing.T) {
	for _, c := range []struct {
		bytes int64
		want  int
	}{{targetSlotsGiBOf(15.2), 10240}, {targetSlotsGiBOf(32), 16384}, {0, 10240}} {
		if got := ReleaseMemoryFor(c.bytes); got != c.want {
			t.Errorf("ReleaseMemoryFor(%d) = %d, want %d", c.bytes, got, c.want)
		}
	}
	for _, size := range []float64{15, 16, 20, 24, 64} {
		left := targetSlotsGiBOf(size) - int64(ReleaseMemoryFor(targetSlotsGiBOf(size)))*1024*1024
		if left < targetSlotsGiBOf(5) {
			t.Errorf("%v GiB leaves %d", size, left)
		}
	}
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

// This machine has memory, and whatever it is the answer is a sane slot count.
func TestTargetSlotsReadsThisHostsMemory(t *testing.T) {
	if got := HostMemoryBytes(); got <= targetSlotsGiBOf(0.5) {
		t.Fatalf("HostMemoryBytes = %d", got)
	}
	if AgentSlotsFor(HostMemoryBytes()) < 1 {
		t.Fatal("no slot")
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

// The total is the agent share, never under the reservations: one workspace and one desk on the
// smallest host.
func TestTargetSlotsTheTargetTotalIsTheAgentShareAndNeverUnderItsReservations(t *testing.T) {
	for _, c := range []struct {
		bytes        int64
		reservations int
		want         int
	}{{targetSlotsGiBOf(16), 2, 2}, {0, 2, 2}, {targetSlotsGiBOf(32), 2, 5}, {targetSlotsGiBOf(16), 0, 1}} {
		if got := TargetSlotsFor(c.bytes, c.reservations); got != c.want {
			t.Errorf("TargetSlotsFor(%d, %d) = %d, want %d", c.bytes, c.reservations, got, c.want)
		}
	}
}
