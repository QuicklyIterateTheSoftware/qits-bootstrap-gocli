//go:build port_seed

package phases

import (
	"reflect"
	"strings"
	"testing"
)

// theIpv6LoopbackRuleRejectsWithAReset: THE RULE IS ONE STRING IN ONE PLACE: what the phase
// installs and what its failure tells a person to type. The REJECT is what makes a client fall back
// to IPv4 at once; a DROP would leave it hanging exactly as the ingress mesh's own accept does.
func TestSeedPhasesTheIpv6LoopbackRuleRejectsWithAReset(t *testing.T) {
	want := []string{"ip6tables", "-I", "INPUT", "-i", "lo", "-p", "tcp",
		"--dport", "8080", "-j", "REJECT", "--reject-with", "tcp-reset"}
	if got := seedIp6tablesReject(8080); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

// theHelperChecksBeforeItInsertsAndInsertsWhateverTheProbeSaid: IDEMPOTENT BY -C, AND INSTALLED
// WHATEVER THE PROBE SAYS. The phase runs in the plan's first minutes, forty phases before the
// swarm ingress binds that port — so nothing is accepting v6 there yet, and a probe-and-repair
// would find nothing to do and leave the landmine armed for the run that needs it. The probes are
// for the note.
func TestSeedPhasesTheHelperChecksBeforeItInsertsAndInsertsWhateverTheProbeSaid(t *testing.T) {
	script := seedIpv6LoopbackScript(8080)
	for _, has := range []string{
		"ip6tables -C INPUT -i lo -p tcp --dport 8080 -j REJECT --reject-with tcp-reset",
		"ip6tables -I INPUT -i lo -p tcp --dport 8080 -j REJECT --reject-with tcp-reset || exit 1",
		// The insert is not inside any probe test: the probe only feeds the note.
		"before=$(probe)", "after=$(probe)", SeedIpv6Marker,
	} {
		if !strings.Contains(script, has) {
			t.Errorf("script lacks %q", has)
		}
	}
	// The check comes first, so a rerun stacks no duplicate rule.
	if strings.Index(script, "ip6tables -C") >= strings.Index(script, "ip6tables -I") {
		t.Error("the insert comes before the check")
	}
	// The port is the edge's, everywhere in the script.
	other := seedIpv6LoopbackScript(9090)
	if !strings.Contains(other, "--dport 9090") || !strings.Contains(other, "nc -w 2 ::1 9090") ||
		strings.Contains(other, "8080") {
		t.Errorf("9090: %q", other)
	}
}
