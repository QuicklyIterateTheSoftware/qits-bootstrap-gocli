package platform

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// How many slots this host's own target may run at once, computed from the memory of the host it
// shares with the platform: the port of qits-bootstrap-cli's TargetSlots. The total
// (TargetSlotsFor) is the agent share (AgentSlotsFor), what is left for workspaces, desks and
// agents, never under the target's reservations. It is the QITS_SYSTEM_RUNNER_SLOTS the
// target-runner phase starts the qits-system-runner with. The class was CiConcurrency until the
// target replaced the workspaces runner (qits-1535), whose own formula (WorkspaceSlots) moved in
// here as the agent share. It also held a CI share, the target's min_ci, until the ci slot type
// was removed with the retired qits-ci (qits-4010).
//
// It is computed rather than written down because a literal killed a machine. On 2026-08-22 two
// concurrent GraalVM-native builds on a 16 GB host with no swap livelocked it and it needed a hard
// reset, and a re-bootstrap wrote a literal back over the 1 an operator had set by hand. A number
// that has to be right on this host cannot live in a template.
//
// The formula keeps memory for the platform itself and then shares out what is left per slot:
//
//	agentSlots = max(1, floor((totalMemoryGiB - 10) / 4))
//
// — 1 on a 16 GB host (wohlben.eu), 5 on 32 GB. The target's total is that, never under the
// target's reservations, so the smallest host still holds one workspace and one desk.

const (
	targetSlotsGiB = int64(1024 * 1024 * 1024)
	// targetSlotsReserved is kept for the platform's own containers.
	targetSlotsReserved = 10 * targetSlotsGiB
	// targetSlotsPerAgent is what one agent slot — a workspace, a desk or an agent — is given.
	targetSlotsPerAgent = 4 * targetSlotsGiB
	targetSlotsMiB      = int64(1024 * 1024)
	// targetSlotsPlatformMiB is kept free of release work, in MiB: the platform's own containers,
	// which held about 5 GiB on its 16 GB host on 2026-12-23.
	targetSlotsPlatformMiB = int64(5 * 1024)
)

// MinReleaseMemoryMB is the least release memory the train gets through on, in MB: its largest
// command, the daemon archetype's publish daemon at 10000 (qits-release's internal/archetypes),
// and the memory an idle release container keeps beside it. A command that is larger than the
// target's whole release memory waits for ever.
const MinReleaseMemoryMB = 10240

// AgentSlotsFor is the agent share: what is left for workspaces, desks and agents once the
// platform has its reserve. The formula, and nothing else — no host is read here, which is what
// makes it testable. totalBytes is the host's total physical memory, or 0 when it could not be
// read.
func AgentSlotsFor(totalBytes int64) int {
	forAgents := totalBytes - targetSlotsReserved
	if forAgents < targetSlotsPerAgent {
		return 1
	}
	return int(forAgents / targetSlotsPerAgent)
}

// TargetSlotsFor is the target's total: the agent share, never less than the reservations the
// target is declared with — a total under the sum of its reservations is one qits-system ignores
// the reservations of and fails the slots health check over. reservations is the target's
// workspace and desk reservations, summed.
func TargetSlotsFor(totalBytes int64, reservations int) int {
	return max(max(1, reservations), AgentSlotsFor(totalBytes))
}

// ReleaseMemoryFor is the memory this host's target offers to releases, in MB: half of the
// host's, for the platform, the desks and the workspaces share the rest, and never less than the
// train needs. That is MinReleaseMemoryMB up to 20 GiB, and what an unreadable host offers too.
// ReleaseRefusal has refused every host that is known to be too small.
func ReleaseMemoryFor(totalBytes int64) int {
	return int(max(int64(MinReleaseMemoryMB), totalBytes/targetSlotsMiB/2))
}

// ReleaseRefusal is why this host cannot hold the platform and the train's largest release step,
// or "" when it can.
func ReleaseRefusal(totalBytes int64) string {
	needed := (targetSlotsPlatformMiB + MinReleaseMemoryMB) * targetSlotsMiB
	if totalBytes <= 0 || totalBytes >= needed {
		return ""
	}
	return "this machine is too small for a bootstrap: " + DescribeHostMemory(totalBytes) +
		", and it needs " + strconv.FormatInt(needed/targetSlotsGiB, 10) + " GiB. Its first " +
		"releases run on this machine, and one step of them asks for up to " +
		strconv.Itoa(MinReleaseMemoryMB) + " MB beside the platform's own " +
		strconv.FormatInt(targetSlotsPlatformMiB, 10) + " MB, so that release would wait for " +
		"ever. Use a machine with 16 GB or more"
}

// HostMemoryBytes is the HOST's total memory, even when this runs in the payload container.
// /proc/meminfo is not namespaced, so a container reads the machine's own figure — which is the
// one that matters, because the target's slots run on this host. A container memory limit would
// show in cgroup files and deliberately is not consulted.
//
// MemTotal is in kB. The Java CLI fell back to the JVM's management bean for a host with no
// procfs; Go has no portable equivalent, so such a host answers 0, and AgentSlotsFor reads that
// as the smallest host.
func HostMemoryBytes() int64 {
	return targetSlotsMemTotal("/proc/meminfo")
}

func targetSlotsMemTotal(path string) int64 {
	content, err := os.ReadFile(path)
	if err != nil {
		// No procfs. 0 is the answer.
		return 0
	}
	for _, line := range strings.Split(string(content), "\n") {
		if strings.HasPrefix(line, "MemTotal:") {
			parts := strings.Fields(line)
			if len(parts) < 2 {
				return 0
			}
			kb, err := strconv.ParseInt(parts[1], 10, 64)
			if err != nil {
				// A shape it has never had.
				return 0
			}
			return kb * 1024
		}
	}
	return 0
}

// DescribeHostMemory is "host 15.2 GiB" — what the boot prints beside the number it computed
// (TargetSlots.describe).
func DescribeHostMemory(totalBytes int64) string {
	if totalBytes <= 0 {
		return "host memory unreadable"
	}
	return fmt.Sprintf("host %.1f GiB", float64(totalBytes)/float64(targetSlotsGiB))
}
