//go:build (port_pipeline || pipeline_s5) && !port_rest

// STAND-IN FOR HostJoin (host_join.go, tag port_rest): a verbatim copy of the rest agent's file
// as it stood when PipelinePhases slice 5 was ported, so the target phases compile and test on
// their own tag. The orchestrator deletes this file when it joins the tags.

package phases

import (
	"errors"
	"regexp"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-integrations-golib/docker"
)

// The platform host joining its own private network, as the docker runs that do it (qits-2830).
// Java: phases.HostJoin. It is qits-network-access-service's README "Joining by hand", automated:
//
//  1. a throwaway alpine/socat on qits-private publishes 127.0.0.1:<port> on the host and forwards
//     it to <env>-qits-network-access:8080 — the host namespace cannot resolve that alias, and
//     network-access is private, so there is no public name to dial instead;
//  2. the helper is fetched through it with the bootstrap's own bearer and installed at
//     /usr/local/bin/qits-node-tunnel;
//  3. `qits-node-tunnel join` runs in the host's namespaces, as root, where systemd and
//     /dev/net/tun are the host's own;
//  4. the forward is removed again — `qits-node-tunnel up` dials only the edge endpoint the join
//     answered, never the join URL, so a temporary URL is enough.
//
// The bearer is an environment NAME on every command line here (-e NAME, the value in the docker
// client's own environment), the way the target runner's registration token is passed: never in
// argv, never in a log.
//
// Pure, so every command is provable without a daemon; PipelinePhases.hostJoin runs them. Every
// command builder answers an error where the Java threw: a target id that is not one, or a word
// the docker builders refuse.

// HostJoinTokenEnv is the environment name the helper reads its bearer from (join.go's tokenEnv).
const HostJoinTokenEnv = "QITS_SYSTEM_RUNNER_REGISTRATION_TOKEN"

// HostJoinForwardContainer is the forward's name, so a run that died with it standing removes it
// before starting again.
const HostJoinForwardContainer = "qits-bootstrap-host-join"

// HostJoinForwardImage is the README's image for the forward.
const HostJoinForwardImage = "alpine/socat"

// HostJoinForwardPort is the host loopback port the forward publishes. Not the README's 18080, so
// a by-hand na-join left standing does not take it from the boot.
const HostJoinForwardPort = 18090

// HostJoinServicePort is where qits-network-access listens on its alias: Quarkus' default.
const HostJoinServicePort = 8080

// HostJoinHelperPath is the helper's own install path (join.go's binPath); its unit runs it from
// there.
const HostJoinHelperPath = "/usr/local/bin/qits-node-tunnel"

// HostJoinUnit is the systemd unit the join installs and enables.
const HostJoinUnit = "qits-node-tunnel"

// HostJoinStateDir is the helper's state directory: its key, its tunnel.json.
const HostJoinStateDir = "/etc/qits/node-tunnel"

// HostJoinTargetFile is WHICH TARGET THIS HOST JOINED AS, written by this program after a join
// succeeded. tunnel.json names the peer and the edge but not the target, so without this a rerun
// could not tell this target's tunnel from somebody else's. A host joined by hand has none and is
// joined once more: the helper keeps its key, so the door answers the same peer.
const HostJoinTargetFile = HostJoinStateDir + "/bootstrap-target"

// HostJoinTunnelResolver is THE TUNNEL'S OWN ADDRESS, AND ITS RESOLVER (qits-3259, qits-3284).
// qits-gateway holds it: port 53 goes to qits-dns's tunnel view, which answers every platform
// name. Ports 80 and 443 there go to the private edge only while it exists (qits-3261 retires it),
// so nothing here dials them.
const HostJoinTunnelResolver = "100.96.0.1"

// HostJoinHelperImage is the one-shot helper image: busybox's wget and nc, and nsenter.
const HostJoinHelperImage = "alpine:3"

// HostJoinProbeImage is the registry probe's image: curl.
const HostJoinProbeImage = "curlimages/curl"

// HostJoinProbeBundle is where the probe's CA bundle is written inside its container: the public
// roots and the CA.
const HostJoinProbeBundle = "/tmp/qits-ca.pem"

// hostJoinTemporaryLabel is SeedPhases.TEMPORARY_LABEL, spelled here because this file builds
// without the seed port (build tag port_seed); SeedPhases.temporary is what the Java called.
// TODO(qits-4295): once the tags are joined, call seedTemporary(HostJoinForwardImage) instead.
const hostJoinTemporaryLabel = "qits.bootstrap.temporary"

// hostJoinTargetID is a target id as qits-system writes one; anything else is refused before it
// reaches a script.
var hostJoinTargetID = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

// hostJoinRequireTargetId answers the id, or the refusal when it is not one this program puts on a
// host command line.
func hostJoinRequireTargetId(targetID string) (string, error) {
	if !hostJoinTargetID.MatchString(targetID) {
		return "", errors.New("qits-system's target id '" + targetID + "' is not " +
			"one this program puts on a host command line")
	}
	return targetID, nil
}

// hostJoinBaseUrl is http://127.0.0.1:<port>/network-access: the join URL, through the forward.
func hostJoinBaseUrl() string {
	return "http://127.0.0.1:" + strconv.Itoa(HostJoinForwardPort) + "/network-access"
}

// hostJoinHelperUrl is the helper's download door, which admits qits:system.
func hostJoinHelperUrl() string {
	return hostJoinBaseUrl() + "/api/nodes/qits-node-tunnel"
}

// hostJoinForwardCreate is `docker create` of the forward: temporary, on qits-private, the host's
// loopback only. Created and then started, so its id is known before anything can fail.
func hostJoinForwardCreate(envName string) ([]string, error) {
	alias := model.WireAlias(model.NetworkAccess, envName)
	port := strconv.Itoa(HostJoinServicePort)
	return platform.DockerHostRunArgv(docker.HostRunCreatedSpec(HostJoinForwardImage).
		Label(hostJoinTemporaryLabel, "true").
		Name(HostJoinForwardContainer).
		Network(model.PrivateNetwork).
		Publish("127.0.0.1:"+strconv.Itoa(HostJoinForwardPort)+":"+port).
		Args("TCP-LISTEN:"+port+",fork,reuseaddr", "TCP:"+alias+":"+port).
		Build())
}

// hostJoinHostHelper is a one-shot in the host's namespaces, as SeedPhases.onHost is, carrying the
// bearer by name when withToken. --pid host is what makes pid 1 the host's init.
func hostJoinHostHelper(withToken bool) *docker.HostRunBuilder {
	spec := docker.HostRunRemovedSpec(HostJoinHelperImage).Privileged().PidHost().Network("host")
	if withToken {
		spec.EnvName(HostJoinTokenEnv)
	}
	return spec
}

// hostJoinJoinedCheck is ALREADY JOINED AS THIS TARGET? The unit active and HostJoinTargetFile
// naming it. The id is a positional parameter, never part of the script.
func hostJoinJoinedCheck(targetID string) ([]string, error) {
	id, err := hostJoinRequireTargetId(targetID)
	if err != nil {
		return nil, err
	}
	return platform.DockerHostRunArgv(hostJoinHostHelper(false).
		Args("nsenter", "-t", "1", "-m", "-n", "--", "sh", "-c",
			"systemctl is-active --quiet "+HostJoinUnit+" && [ \"$(cat "+HostJoinTargetFile+
				" 2>/dev/null)\" = \"$1\" ]",
			"sh", id).
		Build())
}

// hostJoinFetchHelper is THE HELPER, FETCHED AND INSTALLED. busybox's wget in the helper's own
// filesystem — the host need not have a client — then written into the host's mount namespace
// through a temporary name and renamed, so a running helper is never written over in place. The
// bearer is expanded by the script from the environment: the command line carries its NAME.
func hostJoinFetchHelper() ([]string, error) {
	script := "set -eu\n" +
		"wget -q -O /tmp/qits-node-tunnel --header \"Authorization: Bearer $" + HostJoinTokenEnv +
		"\" '" + hostJoinHelperUrl() + "'\n" +
		"nsenter -t 1 -m -- sh -c 'mkdir -p /usr/local/bin && cat > " + HostJoinHelperPath +
		".new && chmod 0755 " + HostJoinHelperPath + ".new && mv -f " + HostJoinHelperPath + ".new " +
		HostJoinHelperPath + "' < /tmp/qits-node-tunnel\n"
	return platform.DockerHostRunArgv(hostJoinHostHelper(true).Args("sh", "-c", script).Build())
}

// hostJoinJoin is THE JOIN, in the host's mount and network namespaces, as plain argv: no shell,
// so nothing in the target id or the name is ever read as script. The helper reads the bearer from
// HostJoinTokenEnv, which nsenter hands on.
func hostJoinJoin(targetID, name string) ([]string, error) {
	id, err := hostJoinRequireTargetId(targetID)
	if err != nil {
		return nil, err
	}
	return platform.DockerHostRunArgv(hostJoinHostHelper(true).
		Args("nsenter", "-t", "1", "-m", "-n", "--", HostJoinHelperPath, "join",
			"--url", hostJoinBaseUrl(), "--target", id, "--name", name).
		Build())
}

// hostJoinConflict is the helper's words for a join that qits-network-access answered with a 409
// (join.go).
const hostJoinConflict = "refused the join: 409"

// hostJoinTooEarly is whether this join came before the tunnel's holder reported itself, so it is
// worth repeating.
func hostJoinTooEarly(join proc.ProcessResult) bool {
	return !join.OK() && strings.Contains(join.TailText(20), hostJoinConflict)
}

// hostJoinRecordTarget records which target this host joined as — see HostJoinTargetFile.
func hostJoinRecordTarget(targetID string) ([]string, error) {
	id, err := hostJoinRequireTargetId(targetID)
	if err != nil {
		return nil, err
	}
	return platform.DockerHostRunArgv(hostJoinHostHelper(false).
		Args("nsenter", "-t", "1", "-m", "-n", "--", "sh", "-c",
			"mkdir -p "+HostJoinStateDir+" && printf '%s\\n' \"$1\" > "+HostJoinTargetFile,
			"sh", id).
		Build())
}

// hostJoinReachCheck is ONE POLL OF THE WAIT: the unit active (asked of the host's systemd), then a
// TCP connect to the tunnel's resolver from the host's network namespace. The gateway accepts that
// connect only once its own dial to qits-dns succeeded, so a pass is the tunnel and qits-dns both
// up. Each failure says which half it was.
func hostJoinReachCheck() ([]string, error) {
	script := "nsenter -t 1 -m -- systemctl is-active --quiet " + HostJoinUnit +
		" || { echo '" + HostJoinUnit + " is not active'; exit 1; }\n" +
		"nc -z -w 3 " + HostJoinTunnelResolver + " 53" +
		" || { echo 'no TCP connect to " + HostJoinTunnelResolver + ":53'; exit 1; }\n" +
		"echo 'reached " + HostJoinTunnelResolver + ":53'\n"
	return platform.DockerHostRunArgv(hostJoinHostHelper(false).Args("sh", "-c", script).Build())
}

// hostJoinRegistryProbe is THE PURPOSE, PROVED: https://registry.qits.<domain>/v2/, with the name
// resolved by the tunnel's resolver, printing the status alone. 401 is the registry asking for the
// credential every pull presents; 000 is no answer at all.
//
// Resolved, not pinned to an address: qits-dns answers the private edge while the registry is
// served there and the store's own address once it is `ingress: direct`, so the probe follows
// whichever holds the name (qits-3261). On docker's default bridge with --dns at the tunnel, so
// both the lookup and the connect leave through the host's routes into qits0, as the host's pulls
// do. The host's dockerd resolves through the split DNS the join sets up.
//
// With anchorsPem, the same, trusting the platform CA besides the public roots (qits-3273), as the
// host's docker daemon does once docker-anchor has written it: the registry serves the temporary
// platform-CA certificate until the Let's Encrypt one exists. The anchors travel by environment,
// so nothing is written on the host. anchorsPem is the platform CA bundle, or blank for the public
// roots alone — the Java's one-argument registryProbe(registryHost) is this with "".
func hostJoinRegistryProbe(registryHost, anchorsPem string) ([]string, error) {
	curl := []string{"curl", "-s", "-o", "/dev/null", "-w", "%{http_code}",
		"--connect-timeout", "5", "--max-time", "20"}
	url := "https://" + registryHost + "/v2/"
	if strings.TrimSpace(anchorsPem) == "" {
		args := append(append([]string{}, curl[1:]...), url)
		return platform.DockerHostRunArgv(docker.HostRunRemovedSpec(HostJoinProbeImage).
			DNS(HostJoinTunnelResolver).Args(args...).Build())
	}
	quoted := make([]string, len(curl))
	for i, word := range curl {
		quoted[i] = hostJoinQuoted(word)
	}
	// The variable the probe reads the anchors from is the one HttpProbe reads too.
	script := "cat /etc/ssl/certs/ca-certificates.crt > " + HostJoinProbeBundle +
		" && printf '%s\\n' \"$" + api.AnchorsEnv + "\" >> " + HostJoinProbeBundle +
		" && exec " + strings.Join(quoted, " ") +
		" --cacert " + HostJoinProbeBundle + " " + hostJoinQuoted(url)
	return platform.DockerHostRunArgv(docker.HostRunRemovedSpec(HostJoinProbeImage).
		DNS(HostJoinTunnelResolver).
		Env(api.AnchorsEnv, anchorsPem).
		Entrypoint("sh").
		Args("-c", script).
		Build())
}

func hostJoinQuoted(word string) string {
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// hostJoinShortName is the host's short name, as the helper itself would take it: up to the first
// dot, lower case. Asked of the daemon, because this program's own hostname is its container's id.
func hostJoinShortName(hostName string) string {
	name := strings.TrimSpace(hostName)
	if dot := strings.IndexByte(name, '.'); dot >= 0 {
		name = name[:dot]
	}
	return strings.ToLower(name)
}
