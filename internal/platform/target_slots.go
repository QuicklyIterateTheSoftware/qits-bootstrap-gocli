package platform

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Host memory check for the bootstrap (qits-4827): refuses a host that cannot hold the platform
// and the train's largest release step.

const (
	targetSlotsGiB = int64(1024 * 1024 * 1024)
	targetSlotsMiB = int64(1024 * 1024)
	// targetSlotsPlatformMiB is kept free of release work, in MiB: the platform's own containers,
	// which held about 5 GiB on its 16 GB host on 2026-12-23.
	targetSlotsPlatformMiB = int64(5 * 1024)
)

// MinReleaseMemoryMB is the least release memory the train gets through on, in MB: its largest
// command, the daemon archetype's publish daemon at 10000 (qits-release's internal/archetypes),
// and the memory an idle release container keeps beside it. A command that is larger than the
// node's whole release memory waits for ever.
const MinReleaseMemoryMB = 10240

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
