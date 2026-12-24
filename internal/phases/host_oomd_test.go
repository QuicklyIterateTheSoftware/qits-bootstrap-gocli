//go:build port_rest

package phases

import (
	"slices"
	"strings"
	"testing"
)

// The script runs on the host and cannot be run here, so what is tested is what it SAYS it writes
// and how its verdict is read — the two halves a typo would otherwise take to a real machine.
// Java: HostOomdTest.

func TestHostOomdScriptIsTheJavaOne(t *testing.T) {
	hostGolden(t, "host-oomd-script.golden", hostOomdScript())
}

func TestHostOomdItWritesBothSliceRulesAndTheOmitListTheTicketNamed(t *testing.T) {
	script := hostOomdScript()
	hostContainsAll(t, script,
		"/etc/systemd/system/system.slice.d/50-qits-oomd.conf",
		"ManagedOOMMemoryPressure=kill",
		"ManagedOOMMemoryPressureLimit=50%",
		"/etc/systemd/system/-.slice.d/50-qits-oomd.conf",
		"ManagedOOMSwap=kill",
		"ManagedOOMPreference=omit")
	// containerd is the load-bearing one: every container's shim lives in its cgroup.
	for _, unit := range []string{"containerd.service", "docker.service"} {
		if !slices.Contains(HostOomdOmitUnits, unit) {
			t.Errorf("%s is not omitted", unit)
		}
	}
	hostContainsAll(t, script, strings.Join(HostOomdOmitUnits, " "))
}

func TestHostOomdItLeavesAnyExistingSwapAndAnyExistingSwapfileAlone(t *testing.T) {
	hostContainsAll(t, hostOomdScript(),
		"swap already on",
		"/swapfile exists and is not on — left alone",
		// Never taken without room to spare for it.
		"(8 + 8) * 1024 * 1024")
}

func TestHostOomdItAppendsSwappinessRatherThanOwningTheHostsFile(t *testing.T) {
	// 99-qits.conf is the host's file and may hold settings this program knows nothing about.
	hostContainsAll(t, hostOomdScript(),
		"echo 'vm.swappiness=20' >> /etc/sysctl.d/99-qits.conf",
		"grep -qs '^vm.swappiness' /etc/sysctl.d/99-qits.conf")
}

// The script is built by string substitution and run once, on a host, an hour of boot away from
// anybody watching. sh -n is the cheapest thing that reads it the way that host will.
func TestHostOomdTheScriptParsesAsPosixShell(t *testing.T) {
	hostShParses(t, hostOomdScript())
}

func TestHostOomdAHostWithNoSystemdIsSaidOnceAndLeftAlone(t *testing.T) {
	state := hostOomdRead([]string{"qits-oom: systemd=absent"})
	if !state.Systemdless || state.Complete() {
		t.Fatalf("%+v", state)
	}
	if got := state.Describe(); got != "no systemd — nothing to configure" {
		t.Fatal(got)
	}
}

func TestHostOomdTheVerdictIsReadOffTheHostsOwnAnswer(t *testing.T) {
	state := hostOomdRead([]string{
		"qits-oom: wrote /etc/systemd/system/system.slice.d/50-qits-oomd.conf",
		"qits-oom: state oomd=active pressure=kill limit=50.00% swap-kill=kill swap=/swapfile"})
	if !state.Complete() || state.Swap != "/swapfile" {
		t.Fatalf("%+v", state)
	}
	if got := state.Describe(); got != "oomd active, system.slice kill at 50.00%, swap /swapfile" {
		t.Fatal(got)
	}
}

func TestHostOomdOomdRunningWithNoSwapIsNotCovered(t *testing.T) {
	state := hostOomdRead([]string{
		"qits-oom: state oomd=active pressure=kill limit=50.00% swap-kill=kill swap="})
	if state.Complete() {
		t.Fatalf("%+v", state)
	}
	if got := state.Describe(); !strings.HasSuffix(got, "swap none") {
		t.Fatal(got)
	}
}

func TestHostOomdTheLastVerdictWins(t *testing.T) {
	state := hostOomdRead([]string{
		"qits-oom: state oomd=inactive pressure= limit= swap-kill= swap=",
		"qits-oom: state oomd=active pressure=kill limit=50.00% swap-kill=kill swap=/swapfile"})
	if state.Oomd != "active" {
		t.Fatal(state.Oomd)
	}
}
