package platform

import (
	"context"
	"net/netip"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-integrations-golib/docker"
)

// PrivateEdgeResolvers is THE RESOLVERS A CONTAINER NEEDS TO REACH A PRIVATE APPLICATION BY ITS
// PUBLIC NAME (qits-2811): qits-dns's VIP on qits-private first, then the upstreams that answer
// every other name. It is a copy of one lookup, and it is a copy on purpose: there is no shared
// code to call. qits-system-runner-godaemon's internal/edge (which qits-2775 starts the platform
// host's runner successor with) and qits-deployments' SwarmDeploymentDriver.resolverVip() each
// restate it, and neither is on this program's path. Walk the same order as they do, or a
// container started here resolves through a different resolver than its successor will.
//
// WHY THE BOOT NEEDS IT AT ALL. Nearly every application the seed deploys is exposure: private.
// qits-dns's overlay view answers system.qits.<domain> and its siblings with each service's VIP on
// qits-private (qits-3256). The payload container's own resolv.conf was fixed when it was created,
// before qits-dns existed, so what needs this is everything the boot STARTS after qits-dns is up:
// this host's runner (target-localhost) and the helper names-ready probes through, each created
// with --dns <vip> --dns <upstream>… and connected to qits-private.
//
// The steps, read-only:
//
//  1. `docker network inspect --format {{.Id}} qits-private` — the overlay's id;
//  2. PrivateEdgeApplications — qits-dns alone since qits-3261 retired the edges:
//     `docker service ls -q --filter label=qits.platform.deployments.app-name=<app>`. No service
//     is a miss that names the phase that brings one; two services, a refused listing or no VIP
//     on the overlay is a miss with its reason;
//  3. `docker service inspect --format` over .Endpoint.VirtualIPs: the one entry on the overlay's
//     id is the VIP, its /prefix stripped;
//  4. the upstreams, from the resolv.conf text the caller hands in (privateEdgeUpstreams): the
//     `# ExtServers:` line docker writes on a user-defined network, else the nameserver lines —
//     less loopback, less the VIP, and less every address inside qits-private's own subnet
//     (`docker network inspect` over .IPAM.Config), because an address there is a former VIP
//     that ExtServers never ages out (qits-2588). An IPv4 CIDR test; a subnet that does not parse
//     drops nothing.
//
// ALL OR NOTHING, AND IT NEVER FAILS. Only the overlay, exactly one VIP and at least one upstream
// make an answer: --dns REPLACES the resolvers rather than prepending, so a VIP-only list would
// answer every public name with qits-dns's REFUSED. Anything else is a miss (Lookup.Why) carrying
// the reason in words a person can act on — the caller fails its phase with it; it never falls
// back to a container without qits-dns.
//
// Java: platform.PrivateEdgeResolvers.
type PrivateEdgeResolvers struct {
	docker  proc.Runner
	network string
}

// PrivateEdgeApplications is the resolvers, in order of preference: qits-dns alone (qits-3256,
// qits-3270). The two edges that used to follow it are retired (qits-3261). The same list as the
// deployer's qits.deployments.swarm.private-edge.resolver-applications.
var PrivateEdgeApplications = []string{"qits-dns"}

const (
	// PrivateEdgeAppNameLabel is qits-deployments' DeploymentDriver.APP_NAME_LABEL: every swarm
	// service it deploys carries it.
	PrivateEdgeAppNameLabel = "qits.platform.deployments.app-name"

	// PrivateEdgeResolvConf is where Lookup reads the upstreams: this container's own resolv.conf.
	PrivateEdgeResolvConf = "/etc/resolv.conf"

	// privateEdgeExtServers is the comment docker writes into a container's resolv.conf naming the
	// real upstreams.
	privateEdgeExtServers = "# ExtServers:"

	// PrivateEdgeVIPsFormat is the service inspect's template: one `<NetworkID> <Addr>` line per
	// virtual IP.
	PrivateEdgeVIPsFormat = `{{range .Endpoint.VirtualIPs}}{{.NetworkID}} {{.Addr}}{{"\n"}}{{end}}`

	// privateEdgeSubnetsFormat is the network inspect's template for the overlay's subnets,
	// space-separated.
	privateEdgeSubnetsFormat = "{{range .IPAM.Config}}{{.Subnet}} {{end}}"

	// privateEdgeReadTimeout bounds each docker read: a lookup that hangs is a phase that hangs
	// silently.
	privateEdgeReadTimeout = 30 * time.Second
)

var (
	// privateEdgeDockerID is a docker object id as network inspect and service ls -q print one.
	privateEdgeDockerID = regexp.MustCompile(`^[0-9a-z]{1,128}$`)

	// privateEdgeHostForm is the host(x) spelling docker uses for a server reached from the host's
	// namespace.
	privateEdgeHostForm = regexp.MustCompile(`^host\((.*)\)$`)
)

// PrivateEdgeResolverSet is WHAT A CONTAINER ON qits-private IS STARTED WITH: DNS() as its --dns
// list, in order, and Network as the network it is connected to. VIP is qits-dns's virtual IP on
// qits-private; Upstreams the resolvers for every other name, never empty. Java: Resolvers.
type PrivateEdgeResolverSet struct {
	VIP       string
	Upstreams []string
	Network   string
}

// DNS is the VIP, then the upstreams: one --dns each, in this order.
func (r PrivateEdgeResolverSet) DNS() []string {
	return append([]string{r.VIP}, r.Upstreams...)
}

// PrivateEdgeLookup is one lookup's answer: the resolvers, or why there are none. Exactly one of
// the two is set. Java: Lookup.
type PrivateEdgeLookup struct {
	Resolvers *PrivateEdgeResolverSet
	Why       string
}

func privateEdgeFound(resolvers PrivateEdgeResolverSet) PrivateEdgeLookup {
	return PrivateEdgeLookup{Resolvers: &resolvers}
}

func privateEdgeMiss(why string) PrivateEdgeLookup { return PrivateEdgeLookup{Why: why} }

// Found is whether there are resolvers.
func (l PrivateEdgeLookup) Found() bool { return l.Resolvers != nil }

// Value is the resolvers, and false when there are none.
func (l PrivateEdgeLookup) Value() (PrivateEdgeResolverSet, bool) {
	if l.Resolvers == nil {
		return PrivateEdgeResolverSet{}, false
	}
	return *l.Resolvers, true
}

// NewPrivateEdgeResolvers is the lookup on model.PrivateNetwork, through this run's docker facade
// (a *Docker is a proc.Runner).
func NewPrivateEdgeResolvers(docker proc.Runner) *PrivateEdgeResolvers {
	return NewPrivateEdgeResolversOn(docker, model.PrivateNetwork)
}

// NewPrivateEdgeResolversOn is the same on another network.
func NewPrivateEdgeResolversOn(docker proc.Runner, network string) *PrivateEdgeResolvers {
	return &PrivateEdgeResolvers{docker: docker, network: network}
}

// Lookup is the lookup with this container's own PrivateEdgeResolvConf as the upstreams' source.
// The payload container is on qits-net, a user-defined network, so docker wrote the host's real
// upstreams into its `# ExtServers:` line — the right ones for a container started on this host.
// A file that cannot be read is a miss naming it.
func (r *PrivateEdgeResolvers) Lookup(ctx context.Context) PrivateEdgeLookup {
	text, err := PrivateEdgeOwnResolvConf()
	if err != nil {
		return privateEdgeMiss(privateEdgeUnreadable(err))
	}
	return r.LookupIn(ctx, text)
}

// PrivateEdgeOwnResolvConf is this container's own PrivateEdgeResolvConf, as Lookup reads it —
// the source a phase hands Await by default. Await reports an unreadable file as the poll's miss.
func PrivateEdgeOwnResolvConf() (string, error) {
	data, err := os.ReadFile(PrivateEdgeResolvConf)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func privateEdgeUnreadable(err error) string {
	return PrivateEdgeResolvConf + " could not be read (" + err.Error() +
		"), so there is no upstream resolver to follow qits-dns's VIP"
}

// LookupIn is the type comment's steps, with the upstreams read from resolvConf. Java:
// lookup(String).
func (r *PrivateEdgeResolvers) LookupIn(ctx context.Context, resolvConf string) PrivateEdgeLookup {
	return r.resolve(ctx, resolvConf)
}

// Await WAITS, BOUNDED, UNTIL qits-dns ANSWERS THE LOOKUP — it comes up at seed-deploy-dns, and a
// phase after it may still be early. Through engine.Await, so the wait shows what it polls and the
// last reason it missed; a timeout is an *engine.TimeoutError naming that reason. Part of the
// QITS_EDGE_READY_TIMEOUT budget, by the caller's choice.
//
// resolvConf is the resolv.conf text, asked per poll.
func (r *PrivateEdgeResolvers) Await(ctx context.Context, pc engine.PhaseContext, timeout,
	interval time.Duration, resolvConf func() (string, error)) (PrivateEdgeResolverSet, error) {
	return r.AwaitWith(ctx, pc, timeout, interval, resolvConf,
		func() int64 { return time.Now().UnixMilli() }, privateEdgeSleep)
}

func privateEdgeSleep(ctx context.Context, millis int64) error {
	timer := time.NewTimer(time.Duration(millis) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// AwaitWith is the same, with the clock and the sleep given — a test runs the wait in no time.
func (r *PrivateEdgeResolvers) AwaitWith(ctx context.Context, pc engine.PhaseContext, timeout,
	interval time.Duration, resolvConf func() (string, error), clock engine.Clock,
	sleeper engine.Sleeper) (PrivateEdgeResolverSet, error) {
	return engine.AwaitWith(ctx, pc, "the resolver on "+r.network, timeout, interval,
		func(ctx context.Context) (engine.Poll[PrivateEdgeResolverSet], error) {
			text, err := resolvConf()
			if err != nil {
				return engine.PollPending[PrivateEdgeResolverSet](privateEdgeUnreadable(err)), nil
			}
			lookup := r.LookupIn(ctx, text)
			if resolvers, ok := lookup.Value(); ok {
				return engine.PollDone(resolvers, "VIP "+resolvers.VIP), nil
			}
			return engine.PollPending[PrivateEdgeResolverSet](lookup.Why), nil
		}, clock, sleeper)
}

func (r *PrivateEdgeResolvers) resolve(ctx context.Context, resolvConf string) PrivateEdgeLookup {
	inspected := r.read(ctx, dockerArgv.SwarmNetworkInspect(r.network, "{{.Id}}"))
	networkID := ""
	if inspected.OK() {
		networkID = privateEdgeLastLine(inspected)
	}
	if !privateEdgeDockerID.MatchString(networkID) {
		reason := ""
		if !inspected.OK() {
			reason = " (" + privateEdgeBrief(inspected) + ")"
		}
		return privateEdgeMiss("there is no " + r.network + " network on this host's daemon" + reason +
			" — the network phase creates it, and the deployer joins every private service to it")
	}

	var absentFrom []string
	for _, application := range PrivateEdgeApplications {
		found := r.vipOf(ctx, application, networkID)
		if found.vip != "" {
			upstreams := privateEdgeUpstreams(resolvConf, found.vip, r.subnets(ctx))
			if len(upstreams) == 0 {
				return privateEdgeMiss("the resolv.conf names no upstream resolver besides the" +
					" resolver's VIP " + found.vip + ", loopback and " + r.network +
					"'s own subnet — and a resolver list holding only the VIP would" +
					" answer every public name REFUSED")
			}
			return privateEdgeFound(PrivateEdgeResolverSet{VIP: found.vip, Upstreams: upstreams, Network: r.network})
		}
		if !found.absent {
			return privateEdgeMiss(found.why)
		}
		absentFrom = append(absentFrom, application)
	}
	return privateEdgeMiss("no resolver is deployed yet: no swarm service labelled " +
		PrivateEdgeAppNameLabel + "=<application> for any of [" + strings.Join(absentFrom, ", ") +
		"] — qits-dns comes up at seed-deploy-dns")
}

// PrivateEdgeVIP is one application's virtual IP on qits-private: Address, or Why there is none.
// Exactly one of the two is set. Java: Vip.
type PrivateEdgeVIP struct {
	Address string
	Why     string
}

// VIP is THE VIP ON qits-private OF THE ONE SWARM SERVICE LABELLED app-name=<application>
// (qits-3261): the address qits-dns answers that application's private name with, read the same
// way.
func (r *PrivateEdgeResolvers) VIP(ctx context.Context, application string) PrivateEdgeVIP {
	inspected := r.read(ctx, dockerArgv.SwarmNetworkInspect(r.network, "{{.Id}}"))
	networkID := ""
	if inspected.OK() {
		networkID = privateEdgeLastLine(inspected)
	}
	if !privateEdgeDockerID.MatchString(networkID) {
		return PrivateEdgeVIP{Why: "there is no " + r.network + " network on this host's daemon"}
	}
	found := r.vipOf(ctx, application, networkID)
	if found.vip != "" {
		return PrivateEdgeVIP{Address: found.vip}
	}
	if found.absent {
		return PrivateEdgeVIP{Why: "no swarm service labelled " + PrivateEdgeAppNameLabel + "=" + application}
	}
	return PrivateEdgeVIP{Why: found.why}
}

// ServiceVIP is the same for a service by its own name: a seed stack service, which carries no
// such label.
func (r *PrivateEdgeResolvers) ServiceVIP(ctx context.Context, service string) PrivateEdgeVIP {
	inspected := r.read(ctx, dockerArgv.SwarmNetworkInspect(r.network, "{{.Id}}"))
	networkID := ""
	if inspected.OK() {
		networkID = privateEdgeLastLine(inspected)
	}
	found := r.vipOfService(ctx, service, service, networkID)
	return PrivateEdgeVIP{Address: found.vip, Why: found.why}
}

// privateEdgeVIPLookup is one preference's VIP, or absent for no service at all — the one
// skippable answer.
type privateEdgeVIPLookup struct {
	vip    string
	absent bool
	why    string
}

func (r *PrivateEdgeResolvers) vipOf(ctx context.Context, application, networkID string) privateEdgeVIPLookup {
	listed := r.read(ctx, dockerArgv.ServiceLsQuiet([]string{docker.LabelFilter(PrivateEdgeAppNameLabel, application)}))
	if !listed.OK() {
		return privateEdgeVIPLookup{why: "docker service ls for " + application + " answered " +
			privateEdgeBrief(listed)}
	}
	services := privateEdgeLines(listed)
	if len(services) == 0 {
		return privateEdgeVIPLookup{absent: true}
	}
	if len(services) != 1 || !privateEdgeDockerID.MatchString(services[0]) {
		return privateEdgeVIPLookup{why: "expected exactly one swarm service labelled " +
			PrivateEdgeAppNameLabel + "=" + application + ", found " + strconv.Itoa(len(services))}
	}
	return r.vipOfService(ctx, services[0], application, networkID)
}

func (r *PrivateEdgeResolvers) vipOfService(ctx context.Context, service, application, networkID string) privateEdgeVIPLookup {
	inspected := r.read(ctx, dockerArgv.ServiceInspect(service, PrivateEdgeVIPsFormat))
	if !inspected.OK() {
		return privateEdgeVIPLookup{why: "docker service inspect " + service + " (" + application +
			") answered " + privateEdgeBrief(inspected)}
	}
	vip, ok := privateEdgeVIPOn(privateEdgeLines(inspected), networkID)
	if !ok {
		return privateEdgeVIPLookup{why: "the service " + service + " (" + application + ") has no single" +
			" virtual IP on " + r.network + " (" + networkID + ")"}
	}
	return privateEdgeVIPLookup{vip: vip}
}

// subnets is qits-private's subnets, or none when the inspect fails — which then drops nothing.
func (r *PrivateEdgeResolvers) subnets(ctx context.Context) []string {
	inspected := r.read(ctx, dockerArgv.SwarmNetworkInspect(r.network, privateEdgeSubnetsFormat))
	var subnets []string
	for _, line := range privateEdgeLines(inspected) {
		subnets = append(subnets, strings.Fields(line)...)
	}
	return subnets
}

// privateEdgeVIPOn is the Addr of the one line whose NetworkID is the overlay's, without its
// prefix; false when no line or more than one names it, or the address is no literal.
func privateEdgeVIPOn(vipLines []string, networkID string) (string, bool) {
	var found []string
	for _, line := range vipLines {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == networkID {
			address, _, _ := strings.Cut(fields[1], "/")
			found = append(found, address)
		}
	}
	if len(found) != 1 {
		return "", false
	}
	return privateEdgeDNSServer(found[0])
}

// privateEdgeUpstreams is the upstream resolvers in resolvConf: the servers of the first
// `# ExtServers: [a b host(c)]` line (host(x) is x) when there is one, else every nameserver
// line's, in order — less anything that is no address literal, loopback, vip, and every address
// inside one of subnets; repeats kept once. On a user-defined network the nameserver is docker's
// embedded 127.0.0.11 and the comment holds the real upstreams; on bridge there is no comment.
func privateEdgeUpstreams(resolvConf, vip string, subnets []string) []string {
	var lines []string
	for _, line := range bootstrapStateLineBreaks.Split(resolvConf, -1) {
		lines = append(lines, strings.TrimSpace(line))
	}
	var candidates []string
	ext := ""
	hasExt := false
	for _, line := range lines {
		if strings.HasPrefix(line, privateEdgeExtServers) {
			ext, hasExt = line, true
			break
		}
	}
	if hasExt {
		rest := strings.TrimSpace(strings.TrimPrefix(ext, privateEdgeExtServers))
		rest = strings.TrimPrefix(rest, "[")
		if end := strings.LastIndex(rest, "]"); end >= 0 {
			rest = rest[:end]
		}
		for _, token := range privateEdgeJavaSplit(strings.TrimSpace(rest)) {
			if host := privateEdgeHostForm.FindStringSubmatch(token); host != nil {
				token = host[1]
			}
			candidates = append(candidates, token)
		}
	} else {
		for _, line := range lines {
			fields := privateEdgeJavaSplit(line)
			if len(fields) >= 2 && fields[0] == "nameserver" {
				candidates = append(candidates, fields[1])
			}
		}
	}
	servers := []string{}
	for _, candidate := range candidates {
		server, ok := privateEdgeDNSServer(candidate)
		if !ok || privateEdgeLoopback(server) || server == vip || dockerContains(servers, server) {
			continue
		}
		inside := false
		for _, subnet := range subnets {
			if privateEdgeInside(server, subnet) {
				inside = true
				break
			}
		}
		if !inside {
			servers = append(servers, server)
		}
	}
	return servers
}

// privateEdgeJavaSplit is Java's split("\\s+") on stripped text: "" is one empty field.
func privateEdgeJavaSplit(text string) []string {
	if text == "" {
		return []string{""}
	}
	return strings.Fields(text)
}

// privateEdgeInside is whether an IPv4 literal lies inside an IPv4 CIDR. An IPv6 address, or a
// subnet that does not parse as a.b.c.d/n, is never inside — so a bad subnet drops nothing.
func privateEdgeInside(address, cidr string) bool {
	network, bits, ok := strings.Cut(cidr, "/")
	if !ok {
		return false
	}
	prefix, err := strconv.Atoi(strings.TrimSpace(bits))
	if err != nil || prefix < 0 || prefix > 32 {
		return false
	}
	net, err := netip.ParseAddr(strings.TrimSpace(network))
	if err != nil {
		return false
	}
	addr, err := netip.ParseAddr(address)
	if err != nil {
		return false
	}
	// Java's InetAddress answers an IPv4-mapped IPv6 literal as the IPv4 address.
	net, addr = net.Unmap(), addr.Unmap()
	if !net.Is4() || !addr.Is4() {
		return false
	}
	masked, err := net.Prefix(prefix)
	if err != nil {
		return false
	}
	return masked.Contains(addr)
}

func privateEdgeDNSServer(candidate string) (string, bool) {
	server, err := docker.RequireDNSServer(candidate)
	if err != nil {
		return "", false
	}
	return server, true
}

// privateEdgeLoopback is 127.0.0.0/8 or ::1, of a value docker.RequireDNSServer passed. A literal
// that does not parse counts as loopback, so it is dropped: it never reaches a resolver.
func privateEdgeLoopback(literal string) bool {
	addr, err := netip.ParseAddr(literal)
	if err != nil {
		return true
	}
	return addr.Unmap().IsLoopback()
}

func (r *PrivateEdgeResolvers) read(ctx context.Context, argv []string) proc.ProcessResult {
	return r.docker.Run(ctx, proc.CmdOf(argv).WithTimeout(privateEdgeReadTimeout), nil)
}

// privateEdgeLines is the output lines, without the runner's `$ ` echo or blanks.
func privateEdgeLines(result proc.ProcessResult) []string {
	var out []string
	if !result.OK() {
		return out
	}
	for _, line := range result.Captured {
		if strings.TrimSpace(line) != "" && !strings.HasPrefix(line, "$ ") {
			out = append(out, strings.TrimSpace(line))
		}
	}
	return out
}

func privateEdgeLastLine(result proc.ProcessResult) string {
	lines := privateEdgeLines(result)
	if len(lines) == 0 {
		return ""
	}
	return lines[len(lines)-1]
}

func privateEdgeBrief(result proc.ProcessResult) string {
	brief := "exit " + strconv.Itoa(result.ExitCode)
	if result.TimedOut {
		brief = "nothing before its deadline"
	}
	if last := strings.TrimSpace(result.TailText(1)); last != "" {
		brief += ": " + last
	}
	return brief
}
