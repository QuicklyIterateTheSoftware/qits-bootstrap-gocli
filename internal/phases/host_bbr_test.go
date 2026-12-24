//go:build port_rest

package phases

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The script runs on the host and cannot be run here, so what is tested is what it SAYS it writes
// and how its verdict is read — the two halves a typo would otherwise take to a real machine.
// Java: HostBbrTest.

func TestHostBbrScriptIsTheJavaOne(t *testing.T) {
	hostGolden(t, "host-bbr-script.golden", hostBbrScript())
}

func TestHostBbrItWritesTheModuleAndTheSysctlFile(t *testing.T) {
	hostContainsAll(t, hostBbrScript(),
		"write /etc/modules-load.d/qits-bbr.conf",
		"\ntcp_bbr\n",
		"write /etc/sysctl.d/90-qits-bbr.conf",
		"\nnet.ipv4.tcp_congestion_control=bbr\n")
}

func TestHostBbrTheModuleIsLoadedBeforeAnythingIsWrittenOrApplied(t *testing.T) {
	script := hostBbrScript()
	modprobe := strings.Index(script, "modprobe tcp_bbr")
	if modprobe < 0 {
		t.Fatal("no modprobe")
	}
	if modprobe >= strings.Index(script, "write /etc/modules-load.d/") ||
		modprobe >= strings.Index(script, "sysctl -w net.ipv4.tcp_congestion_control=bbr") {
		t.Fatal("the module is not loaded first")
	}
	// A kernel with no bbr says so in the verdict and writes nothing.
	if strings.Index(script, "state available=no") >= strings.Index(script, "write() {") {
		t.Fatal("a kernel with no bbr reaches the writes")
	}
}

func TestHostBbrItScansEverySysctlSourceAndSkipsItsOwnFile(t *testing.T) {
	for _, source := range []string{"/etc/sysctl.conf", "/etc/sysctl.d/*.conf",
		"/run/sysctl.d/*.conf", "/usr/local/lib/sysctl.d/*.conf",
		"/usr/lib/sysctl.d/*.conf", "/lib/sysctl.d/*.conf"} {
		if !slices.Contains(HostBbrSysctlSources, source) {
			t.Errorf("%s is not scanned", source)
		}
	}
	hostContainsAll(t, hostBbrScript(), strings.Join(HostBbrSysctlSources, " "),
		"[ \"$real\" = /etc/sysctl.d/90-qits-bbr.conf ] && continue",
		// Both spellings sysctl accepts.
		"net[./]ipv4[./]tcp_congestion_control",
		// Only a file applied after ours can put cubic back; one sorting before is overridden.
		"\"$name\" 90-qits-bbr.conf | LC_ALL=C sort | tail -n 1")
}

// The script is built by string substitution and run once, on a host, an hour of boot away from
// anybody watching. sh -n is the cheapest thing that reads it the way that host will.
func TestHostBbrTheScriptParsesAsPosixShell(t *testing.T) {
	hostShParses(t, hostBbrScript())
}

func TestHostBbrVerdicts(t *testing.T) {
	cases := []struct {
		name      string
		output    []string
		available bool
		live      string
		conflicts []string
		complete  bool
		describe  string
	}{
		{"theVerdictIsReadOffTheHostsOwnAnswer", []string{
			"qits-bbr: wrote /etc/sysctl.d/90-qits-bbr.conf",
			"qits-bbr: state available=yes live=bbr conflict="},
			true, "bbr", []string{}, true, "congestion control bbr"},
		{"aKernelWithNoBbrIsNotComplete", []string{
			"qits-bbr: state available=no live=cubic conflict="},
			false, "cubic", []string{}, false, "this kernel offers no bbr (live cubic)"},
		{"cubicStillLiveIsNotComplete", []string{
			"qits-bbr: state available=yes live=cubic conflict="},
			true, "cubic", []string{}, false, "congestion control cubic"},
		{"aConflictingFileIsNamedAndNotComplete", []string{
			"qits-bbr: state available=yes live=bbr conflict=/etc/sysctl.conf,/usr/lib/sysctl.d/50-cc.conf"},
			true, "bbr", []string{"/etc/sysctl.conf", "/usr/lib/sysctl.d/50-cc.conf"}, false,
			"congestion control bbr, also set in /etc/sysctl.conf, /usr/lib/sysctl.d/50-cc.conf"},
		{"theLastVerdictWins", []string{
			"qits-bbr: state available=yes live=cubic conflict=/etc/sysctl.conf",
			"qits-bbr: state available=yes live=bbr conflict="},
			true, "bbr", []string{}, true, "congestion control bbr"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			state := hostBbrRead(c.output)
			if state.Available != c.available || state.Live != c.live ||
				!reflect.DeepEqual(state.Conflicts, c.conflicts) || state.Complete() != c.complete {
				t.Fatalf("%+v", state)
			}
			if got := state.Describe(); got != c.describe {
				t.Fatal(got)
			}
		})
	}
}
