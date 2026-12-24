package phases

import (
	"slices"
	"strings"
	"testing"
)

// The commands run on the host and cannot be run here, so what is tested is what they SAY —
// PipelinePhasesTest runs the phase over them against a scripted docker. Java: HostJoinTest.

const hostJoinTestID = "7c1d2f0e-5a8b-4c3d-9e1f-0a2b3c4d5e6f"

func hostJoinMust(t *testing.T, argv []string, err error) []string {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return argv
}

// The helper takes the short host name the same way: to the first dot, lower case.
func TestHostJoinTheNameIsTheHostsShortName(t *testing.T) {
	for in, want := range map[string]string{"Platform-Host.example.org": "platform-host",
		" lab \n": "lab", "": ""} {
		if got := hostJoinShortName(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

// A target id reaches a host command line only in the shape qits-system writes one.
func TestHostJoinAnIdThatIsNoTargetIdIsRefused(t *testing.T) {
	for _, id := range []string{"", "a b", "x;rm -rf /", "$(id)", "a/b"} {
		if _, err := hostJoinJoinedCheck(id); err == nil {
			t.Errorf("%q is accepted", id)
		}
	}
	argv, err := hostJoinJoin(hostJoinTestID, "lab")
	hostSubsequence(t, hostJoinMust(t, argv, err), "--target", hostJoinTestID, "--name", "lab")
}

// The bearer is a NAME on every command line, expanded by the script or read by the helper.
func TestHostJoinNoCommandCarriesTheBearerValue(t *testing.T) {
	fetch, err := hostJoinFetchHelper()
	hostJoinMust(t, fetch, err)
	join, err := hostJoinJoin(hostJoinTestID, "lab")
	hostJoinMust(t, join, err)
	for _, command := range [][]string{fetch, join} {
		hostSubsequence(t, command, "-e", HostJoinTokenEnv)
		for _, argument := range command {
			if strings.HasPrefix(argument, HostJoinTokenEnv+"=") {
				t.Errorf("the value is on the line: %q", command)
			}
		}
	}
	var others [][]string
	for _, build := range []func() ([]string, error){
		func() ([]string, error) { return hostJoinJoinedCheck(hostJoinTestID) },
		func() ([]string, error) { return hostJoinRecordTarget(hostJoinTestID) },
		hostJoinReachCheck,
		func() ([]string, error) { return hostJoinRegistryProbe("registry.qits.example.org", "") },
		func() ([]string, error) { return hostJoinForwardCreate("dev") },
	} {
		argv, err := build()
		others = append(others, hostJoinMust(t, argv, err))
	}
	for _, command := range others {
		if slices.Contains(command, HostJoinTokenEnv) {
			t.Errorf("%q carries the token's name", command)
		}
	}
}

// NEITHER THE WAIT NOR THE PROOF DIALS THE PRIVATE EDGE (qits-3261, qits-3284): the wait connects
// to the tunnel's resolver on 53, which the gateway forwards to qits-dns, and the probe lets that
// resolver answer the registry's name instead of pinning it to 100.96.0.1:443.
func TestHostJoinTheWaitAndTheProofGoThroughTheTunnelsResolverOnly(t *testing.T) {
	argv, err := hostJoinReachCheck()
	reach := strings.Join(hostJoinMust(t, argv, err), " ")
	if !strings.Contains(reach, "nc -z -w 3 100.96.0.1 53") || strings.Contains(reach, " 443") {
		t.Fatal(reach)
	}
	probe, err := hostJoinRegistryProbe("registry.qits.example.org", "")
	hostJoinMust(t, probe, err)
	hostSubsequence(t, probe, "--dns", "100.96.0.1", "curlimages/curl")
	if !slices.Contains(probe, "https://registry.qits.example.org/v2/") ||
		slices.Contains(probe, "--resolve") || slices.Contains(probe, "--network") {
		t.Fatalf("%q", probe)
	}
}

// The forward is temporary, so the sweep finds it, and binds the host's loopback only.
func TestHostJoinTheForwardIsTemporaryAndLoopbackOnly(t *testing.T) {
	argv, err := hostJoinForwardCreate("dev")
	got := strings.Join(hostJoinMust(t, argv, err), " ")
	want := "docker create " +
		"--name qits-bootstrap-host-join --label qits.bootstrap.temporary=true " +
		"--network qits-private -p 127.0.0.1:18090:8080 alpine/socat " +
		"TCP-LISTEN:8080,fork,reuseaddr TCP:dev-qits-network-access-goservice:8080"
	if got != want {
		t.Fatalf("\n got %s\nwant %s", got, want)
	}
}

// Each script is run once, on a host, after the platform is up. sh -n is the cheapest thing that
// reads it the way that host will.
func TestHostJoinEveryScriptParsesAsPosixShell(t *testing.T) {
	for _, build := range []func() ([]string, error){
		hostJoinFetchHelper,
		func() ([]string, error) { return hostJoinJoinedCheck(hostJoinTestID) },
		func() ([]string, error) { return hostJoinRecordTarget(hostJoinTestID) },
		hostJoinReachCheck,
	} {
		argv, err := build()
		command := hostJoinMust(t, argv, err)
		hostShParses(t, command[slices.Index(command, "-c")+1])
	}
}

// ONCE docker-anchor HAS READ THE PLATFORM CA, THE TUNNEL PROBE TRUSTS IT TOO (qits-3273): the
// bundle goes in by environment, beside the public roots, and curl is told to use both. Without
// anchors the probe is the plain one. Java: PipelinePhasesTest
// .theTunnelProbeTrustsThePlatformCaBesideThePublicRoots.
func TestHostJoinTheTunnelProbeTrustsThePlatformCaBesideThePublicRoots(t *testing.T) {
	pem := "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----"

	probe, err := hostJoinRegistryProbe("registry.qits.qits-dev.eu", pem)
	if err != nil {
		t.Fatal(err)
	}

	dns := slices.Index(probe, "--dns")
	if dns < 0 || !slices.Contains(probe[dns+1:], "100.96.0.1") {
		t.Errorf("no --dns 100.96.0.1 in %q", probe)
	}
	if !slices.Contains(probe, "QITS_PLATFORM_ANCHORS="+pem) || !slices.Contains(probe, "sh") {
		t.Errorf("no anchors by environment, or no sh, in %q", probe)
	}
	last := probe[len(probe)-1]
	for _, want := range []string{"cat /etc/ssl/certs/ca-certificates.crt > /tmp/qits-ca.pem",
		"--cacert /tmp/qits-ca.pem", "'https://registry.qits.qits-dev.eu/v2/'"} {
		if !strings.Contains(last, want) {
			t.Errorf("the script lacks %q: %s", want, last)
		}
	}
	plain, err := hostJoinRegistryProbe("registry.qits.qits-dev.eu", "")
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(plain, func(a string) bool { return strings.Contains(a, "--cacert") }) {
		t.Errorf("the plain probe trusts a bundle: %q", plain)
	}
}
