package phases

import (
	"encoding/json"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-integrations-golib/docker"
)

// The agent of nodes-control on the platform host, as the docker runs that install it (qits-5767).
// It is what the join script of nodes-control does on every other machine (its internal/server/join.sh):
// the program goes into the host, and `nodes-agent join` installs it as a systemd service.
//
// The script itself cannot be used: it downloads the program from the platform's store and joins at
// https://nodes.<domain>, and that name is answered inside the private network, by a qits-dns that is
// deployed later, by the agent that is not there yet. So the program comes from this run's own build,
// and until the host has its way into qits-private the agent takes a TEMPORARY WAY:
//
//	the host's /etc/hosts     127.0.0.1 nodes.<domain>      (one marked line)
//	alpine/socat              127.0.0.1:18091 -> <env>-nodes-control:443 on qits-private
//
// The name stays the real one, so the certificate is checked as always. The phase node-agent-home
// takes the way away again.
//
// The join token is an environment NAME on every command line, never its value. Pure,
// so every command is provable without a daemon; pipeline_nodes.go runs them.

// NodeAgentTokenEnv is the environment name the agent reads its join token from (its main.go).
const NodeAgentTokenEnv = "QITS_NODES_TOKEN"

// NodeAgentForwardContainer is the temporary way's container.
const NodeAgentForwardContainer = "qits-bootstrap-node-agent"

// NodeAgentForwardImage is its image.
const NodeAgentForwardImage = "alpine/socat"

// NodeAgentForwardPort is the host loopback port of the temporary way. 443 is the seed registry's.
const NodeAgentForwardPort = 18091

// NodeAgentHostsMarker ends the temporary way's line in the host's /etc/hosts.
const NodeAgentHostsMarker = "# qits-bootstrap: temporary way to nodes-control"

// NodeAgentUnit is the systemd unit of the agent's tunnel, and NodeAgentPath its program.
const (
	NodeAgentUnit = "nodes-agent"
	NodeAgentPath = "/usr/local/bin/nodes-agent"
)

// nodeAgentControlFile says at which address the agent joined (its internal/agent/control.go).
const nodeAgentControlFile = "/etc/nodes-agent/control.json"

// nodeAgentProgram is where the program lies in the container that installs it.
const nodeAgentProgram = "/nodes-agent-program"

// nodeAgentURL is nodes-control's real address, which the agent keeps.
func nodeAgentURL(domain string) string { return "https://" + nodeAgentHost(domain) }

func nodeAgentHost(domain string) string { return "nodes." + domain }

// nodeAgentTemporaryURL is the same service through the temporary way.
func nodeAgentTemporaryURL(domain string) string {
	return nodeAgentURL(domain) + ":" + strconv.Itoa(NodeAgentForwardPort)
}

// nodeAgentAudience is whom the agent's tokens are for (nodes-control's AgentAudience). Said, because
// the agent can derive it only from an address without a port.
func nodeAgentAudience(domain string) string { return "nodes-control." + domain }

// HostHelperImage is the image of the one-shots in the host's namespaces: busybox and nsenter.
const HostHelperImage = "alpine:3"

// hostHelper is a one-shot in the host's namespaces, as seedOnHost is. --pid host is what makes pid 1 the
// host's init.
func hostHelper() *docker.HostRunBuilder {
	return docker.HostRunRemovedSpec(HostHelperImage).Privileged().PidHost().Network("host")
}

// hostShortName is the host's short name: up to the first dot, in lower case. Asked of the daemon, because
// this program's own hostname is its container's id.
func hostShortName(hostName string) string {
	name := strings.TrimSpace(hostName)
	if dot := strings.IndexByte(name, '.'); dot >= 0 {
		name = name[:dot]
	}
	return strings.ToLower(name)
}

// nodeAgentOnHost is a script in the host's mount and network namespaces, its words positional.
func nodeAgentOnHost(script string, words ...string) ([]string, error) {
	args := append([]string{"nsenter", "-t", "1", "-m", "-n", "--", "sh", "-c", script, "sh"}, words...)
	return platform.DockerHostRunArgv(hostHelper().Args(args...).Build())
}

// nodeAgentForwardCreate is the temporary way's container. It survives a restart of the host, because
// the agent does too and has no other way until node-agent-home.
func nodeAgentForwardCreate(envName string) ([]string, error) {
	return platform.DockerHostRunArgv(seedTemporary(NodeAgentForwardImage).
		Name(NodeAgentForwardContainer).
		Restart("unless-stopped").
		Network(model.PrivateNetwork).
		Publish("127.0.0.1:"+strconv.Itoa(NodeAgentForwardPort)+":443").
		Args("TCP-LISTEN:443,fork,reuseaddr", "TCP:"+model.WireAlias(model.NodesControl, envName)+":443").
		Build())
}

// nodeAgentHostsAdd writes the marked line, in the place of one that is there already. The file is
// written in place, as it may be a mount.
func nodeAgentHostsAdd(domain string) ([]string, error) {
	return nodeAgentOnHost("set -eu\n"+
		"kept=\"$(grep -vF -- \"$1\" /etc/hosts || true)\"\n"+
		"printf '%s\\n%s\\n' \"$kept\" \"$2 $1\" > /etc/hosts",
		NodeAgentHostsMarker, "127.0.0.1 "+nodeAgentHost(domain))
}

// nodeAgentHostsRemove takes the marked line away, and does not write a file that has none.
func nodeAgentHostsRemove() ([]string, error) {
	return nodeAgentOnHost("set -eu\n"+
		"grep -qF -- \"$1\" /etc/hosts || exit 0\n"+
		"kept=\"$(grep -vF -- \"$1\" /etc/hosts || true)\"\n"+
		"printf '%s\\n' \"$kept\" > /etc/hosts\n"+
		"echo 'the temporary line is gone from /etc/hosts'",
		NodeAgentHostsMarker)
}

// nodeAgentStateRead prints the address the agent joined at, and then the state of its unit.
func nodeAgentStateRead() ([]string, error) {
	return nodeAgentOnHost("cat " + nodeAgentControlFile + " 2>/dev/null; echo\n" +
		"systemctl is-active " + NodeAgentUnit + " 2>/dev/null || true")
}

// NodeAgentDevice is the agent's tunnel device (its internal/agent/machine/tunnel.go).
const NodeAgentDevice = "nodes0"

// nodeAgentRouteRead prints the route of the host's own packets to address.
func nodeAgentRouteRead(address string) ([]string, error) {
	return platform.DockerHostRunArgv(docker.HostRunRemovedSpec(HostHelperImage).Network("host").
		Args("ip", "route", "get", address).Build())
}

// nodeAgentState is the agent on this host: the address it joined at, "" without one, and whether its
// service runs.
type nodeAgentState struct {
	URL    string
	Active bool
}

// nodeAgentStateOf reads what nodeAgentStateRead printed.
func nodeAgentStateOf(lines []string) nodeAgentState {
	text := strings.TrimSpace(strings.Join(lines, "\n"))
	return nodeAgentState{URL: nodeAgentURLIn(text), Active: strings.TrimSpace(text[strings.LastIndexByte(text, '\n')+1:]) == "active"}
}

// nodeAgentURLIn is the address in the agent's control file, "" without one. Docker may have said before
// it that it pulls the helper's image.
func nodeAgentURLIn(text string) string {
	from, to := strings.IndexByte(text, '{'), strings.LastIndexByte(text, '}')
	var file struct {
		URL string `json:"url"`
	}
	if from < 0 || to < from || json.Unmarshal([]byte(text[from:to+1]), &file) != nil {
		return ""
	}
	return strings.TrimSuffix(file.URL, "/")
}

// nodeAgentInstalled is the line that nodeAgentInstalledRead prints where the agent's program is.
const nodeAgentInstalled = "nodes-agent is installed"

// nodeAgentInstalledRead says whether the agent is on this host, and at which address it joined. It
// succeeds without one.
func nodeAgentInstalledRead() ([]string, error) {
	return nodeAgentOnHost("[ -x " + NodeAgentPath + " ] || exit 0\n" +
		"echo '" + nodeAgentInstalled + "'\ncat " + nodeAgentControlFile + " 2>/dev/null || true")
}

// nodeAgentJoinCreate is the container that installs the program and joins with it: the program goes
// into the host under a name of its own, joins, which copies it to its place, and is removed. The exit
// code is the join's.
func nodeAgentJoinCreate(url, domain string) ([]string, error) {
	script := "set -eu\n" +
		"file=" + NodeAgentPath + ".qits-bootstrap\n" +
		"nsenter -t 1 -m -- sh -c 'mkdir -p /usr/local/bin && cat > \"$1\" && chmod 0755 \"$1\"' sh \"$file\" < " +
		nodeAgentProgram + "\n" +
		"code=0\n" +
		"nsenter -t 1 -m -n -- \"$file\" join --url \"$1\" --audience \"$2\" </dev/null || code=$?\n" +
		"nsenter -t 1 -m -- rm -f \"$file\"\n" +
		"exit $code"
	return platform.DockerHostRunArgv(seedTemporary(HostHelperImage).
		Privileged().PidHost().Network("host").
		EnvName(NodeAgentTokenEnv).
		Args("sh", "-c", script, "sh", url, nodeAgentAudience(domain)).
		Build())
}

// nodeAgentUninstall takes the agent off the host. Its containers and services run on.
func nodeAgentUninstall() ([]string, error) {
	return nodeAgentOnHost(NodeAgentPath + " uninstall")
}

// nodesControlCreate is `docker service create` of nodes-control's hand-started service, with the
// names of its secrets only (nodesControlSecrets has the values). The deployer's first deployment of
// nodes-control replaces it in place, through nodes-control itself, and takes the environment from
// nodes-control's deployments.yml then; what is here is what that file and the resources come to.
func nodesControlCreate(envName, domain string) []string {
	alias := model.WireAlias(model.NodesControl, envName)
	at := func(app, path string) string {
		return "http://" + model.WireAlias(app, envName) + ":8080" + path
	}
	argv := []string{platform.DockerBin, "service", "create", "--detach", "--no-resolve-image",
		"--name", alias,
		"--label", PipelineApplicationLabel + "=" + envName + ":" + model.Application(model.NodesControl),
		"--network", Network, "--network", PrivateNetwork,
		"--replicas", "1", "--restart-condition", "any", "--restart-delay", "5s",
		"--limit-memory", "256m",
		// What qits-certificates writes, as the seed registry reads it.
		"--mount", "type=volume,source=" + platform.SeedTLSVolume + ",target=" + platform.SeedTLSDir + ",readonly",
	}
	for _, pair := range [][2]string{
		{"QITS_DOMAIN", domain},
		{"QITS_ENVIRONMENT", envName},
		{"QITS_RESOURCE_DB_URL", nodesControlDatabaseURL(envName, SeedNodesControlDatabase)},
		{"QITS_RESOURCE_DB_USERNAME", SeedNodesControlDatabase},
		{"QITS_RESOURCE_EVENTSTREAM_URL", nodesControlDatabaseURL(envName, SeedNodesControlEventstreamDatabase)},
		{"QITS_RESOURCE_EVENTSTREAM_USERNAME", SeedNodesControlEventstreamDatabase},
		{"QITS_RESOURCE_IDP_URL", at("idp", "/idp")},
		{"QITS_RESOURCE_IDP_CLIENT_ID", alias},
		{"QITS_NODES_SYSTEM_URL", at("system", "/system")},
		{"QITS_NODES_ARTIFACTS_URL", at(model.Artifacts, "/artifacts")},
		{"QITS_EVENTS_URL", at(model.Events, "")},
		{"QITS_TLS_CERT_FILE", platform.SeedTLSDir + "/current/tls.crt"},
		{"QITS_TLS_KEY_FILE", platform.SeedTLSDir + "/current/tls.key"},
		{"QITS_SERVED_HOSTS", nodeAgentHost(domain)},
	} {
		argv = append(argv, "--env", pair[0]+"="+pair[1])
	}
	for _, name := range nodesControlSecretNames {
		argv = append(argv, "--env", name)
	}
	return append(argv, seedImage(nodesControlImage, "latest"))
}

func nodesControlDatabaseURL(envName, database string) string {
	return "jdbc:postgresql://" + model.WireAlias(model.PrivatePostgres, envName) + ":5432/" + database
}

// nodesControlSecretNames is the secrets of the hand-started service, whose values are in the docker
// client's environment only.
var nodesControlSecretNames = []string{"QITS_RESOURCE_DB_PASSWORD", "QITS_RESOURCE_EVENTSTREAM_PASSWORD",
	"QITS_RESOURCE_IDP_CLIENT_SECRET"}

// nodeAgentWorks is what the swarms that nodes-control lists say of the machine target: "" when an agent carries
// out what is wanted in its swarm, or else what is missing.
func nodeAgentWorks(swarms []api.Node, target string) string {
	said := "nodes-control lists no swarm with this machine"
	for _, swarm := range swarms {
		acting := api.Text(swarm.Path("actingManager"), "id")
		here := acting == target
		for _, node := range swarm.Path("nodes").Elements() {
			here = here || api.Text(node.Path("node"), "id") == target
		}
		switch {
		case !here:
		case acting == "":
			said = "no manager of the swarm of this machine can carry out services yet"
		case swarm.Path("away").AsBool(true):
			said = "no manager of the swarm of this machine has called for a minute"
		default:
			return ""
		}
	}
	return said
}

// nodeAgentEntries is the services that nodes-control wants to run in the swarms this machine manages: on a
// machine that was set up again over kept volumes, those of before (qits-5767). No other machine's are
// among them, as Docker here knows nothing of those.
func nodeAgentEntries(swarms, services []api.Node, target string) []api.Node {
	here := map[string]bool{}
	for _, swarm := range swarms {
		if api.Text(swarm.Path("actingManager"), "id") == target {
			here[api.Text(swarm, "id")] = true
		}
	}
	var entries []api.Node
	for _, service := range services {
		if here[api.Text(service, "swarm")] && api.Text(service, "wanted") == "running" {
			entries = append(entries, service)
		}
	}
	return entries
}
