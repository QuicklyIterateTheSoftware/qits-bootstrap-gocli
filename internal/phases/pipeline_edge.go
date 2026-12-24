//go:build port_pipeline || pipeline_s4

package phases

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-integrations-golib/docker"
)

// --- what the platform's applications are called ----------------------------------------------

// --- the platform's own door, before the target dials it -------------------------------------

// pipelineEdgeProbe is one thing the edge has to answer before the target is started: the URL, the
// public label it is asked at, and whether it is asked THROUGH THE RESOLVER EDGE — from a helper
// container resolving as this host's runner does — or straight from this process, through the
// public edge (qits-2811). Java: PipelinePhases.EdgeProbe.
type pipelineEdgeProbe struct {
	What            string
	Label           string
	ViaResolverEdge bool
}

// pipelineEdgeProbes is the paths each label is asked at, in the order the probes are listed.
// Java: PipelinePhases.EDGE_PROBES.
var pipelineEdgeProbes = [][2]string{
	{"system", "/system/api/targets/install.sh"},
	{"idp", "/idp/token"}, {"registry", "/v2/"},
	{ProjectsLabel, "/projects/q/health/ready"},
}

// edgeProbes is WHAT THE TARGET AND ITS CI SLOTS ARE ABOUT TO DIAL, ASKED THE WAY THEY WILL DIAL
// IT.
//
// The public names https://<host>.qits.<domain> — the platform project's applications, with no
// environment label — each at a path the dialler uses: qits-system's target install script (the
// door the target's runner registers through), the idp's token endpoint, the registry's /v2/ the
// runner and every lease pull from. qits-ci's readiness was probed too, for the ci-daemon inside a
// slot, until qits-ci left the seed (qits-4058); the probe of its retired runner install script
// went earlier (qits-1547). And qits-projects' readiness, because a pass here is also what the
// latch records (api.EdgeAddresses): every name it records has to be one the edge was seen to
// serve. Over HTTPS with the JVM's own trust store, so an answer at all is a certificate a machine
// trusts; a placeholder or a staging certificate is a failed handshake, which is no answer.
//
// A PRIVATE application's name is asked through qits-dns (qits-2811) — today that is every one of
// the four. A container on this host resolves its name to the service's VIP only through
// qits-dns's VIP on qits-private; that is how the runner and every lease it starts reach it, so
// that is how it is proved (askThroughResolverEdge). Only a PUBLIC application's name
// (model.PublicLabel) is asked of the public edge, from this process.
func (p *pipelinePhases) edgeProbes(_ context.Context, domain string) []pipelineEdgeProbe {
	probes := make([]pipelineEdgeProbe, 0, len(pipelineEdgeProbes))
	for _, entry := range pipelineEdgeProbes {
		probes = append(probes, pipelineEdgeProbe{What: "https://" + api.EdgeHost(entry[0], domain) + entry[1],
			Label: entry[0], ViaResolverEdge: !model.PublicLabel(entry[0])})
	}
	return probes
}

// pipelineEdgeServes is: does the name SERVE this? Any answer of the service's own does: a 401 from
// a guarded API is the API. No answer does not (with a domain that includes a certificate nobody
// trusts), a 5xx is a service not up, and a 404 is a path nothing serves yet. A 421 DOES NOT
// EITHER (qits-2811, qits-3260): the service's direct ingress refuses a host it does not serve, so
// it proves nothing a dialler can use. Java: PipelinePhases.edgeServes.
func pipelineEdgeServes(answer api.Response) bool {
	return answer.Reached() && answer.Status < 500 && answer.Status != 404 && answer.Status != 421
}

// namesReady is THE PLATFORM'S NAMES SERVE WHAT THE TARGET IS ABOUT TO DIAL — before the target's
// runner is started.
//
// The runner reaches qits-system, the idp and the registry by name and nothing else, and so does
// every lease it starts; a certificate it does not trust is a target that never connects, and
// waiting that out in target-connected would say "not connected" about a TLS problem. So this
// waits, bounded (QITS_EDGE_READY_TIMEOUT), and names each host's last answer while it does. Since
// qits-3273 no edge serves these names: each service serves its own (ingress: direct) with what
// qits-certificates holds, the temporary platform-CA certificate first, which this run trusts
// after docker-anchor.
//
// PRIVATE HOSTS ARE PROVED THROUGH THE RESOLVER (qits-2811). Every one of the four names is a
// private application's, which a container here reaches only through a resolver VIP on
// qits-private. So the wait first waits for the resolver to answer the lookup
// (platform.PrivateEdgeResolvers, from the same budget) — qits-dns, up since seed-deploy-dns — and
// then asks each private name from a short-lived helper on qits-private created with
// --dns <vip> --dns <upstream>…, exactly the resolvers target-localhost starts the runner with.
//
// NO DOMAIN, OR ACME OFF OR ON STAGING, IS REFUSED, here and before the boot started
// (BootstrapConfig.RequiredDomain, config.AcmeEdgeRunnerRefusal): none can ever pass.
//
// A PASS IS THE names-ready SIGNAL OF THE RUN: it latches Boot.Addresses for the labels it proved.
// Only a PUBLIC application's label then moves this run's calls onto its public name; a private
// one — today every one — stays on its alias over qits-private for the whole run (see
// api.EdgeAddresses). The deployer is not among them — it is not seed-deployed, so its name is
// projected only by its own self-update at the end of the train — and stays on its alias.
func (p *pipelinePhases) namesReady() engine.Phase {
	return engine.Phase{ID: "names-ready", Title: "wait for the platform's names to serve what the target dials",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			domain, err := b.Config.RequiredDomain()
			if err != nil {
				return err
			}
			if err := pipelineRefuseEdgeRunner(b.Config); err != nil {
				return err
			}
			probes := p.edgeProbes(ctx, domain)
			started := time.Now()
			budget := b.Config.EdgeReadyTimeout
			var resolvers platform.PrivateEdgeResolverSet
			image := ""
			viaResolverEdge := false
			for _, probe := range probes {
				viaResolverEdge = viaResolverEdge || probe.ViaResolverEdge
			}
			if viaResolverEdge {
				image = b.probeImage(ctx)
				if strings.TrimSpace(image) == "" {
					return errors.New("cannot identify this bootstrap payload image," +
						" which the probes of the private hosts run in — names-ready asks" +
						" them from a helper container on " + PrivateNetwork)
				}
				resolvers, err = p.awaitResolverEdge(ctx, pc, budget, "The private hosts' probes")
				if err != nil {
					return err
				}
			}
			left := budget - time.Since(started)
			if left < 0 {
				left = 0
			}
			if err := p.awaitServed(ctx, pc, "the platform's names", probes, resolvers, image, left); err != nil {
				return err
			}
			labels := make([]string, 0, len(probes))
			for _, probe := range probes {
				labels = append(labels, probe.Label)
			}
			if err := b.Addresses.Ready(labels); err != nil {
				return err
			}
			// Only a PUBLIC application moves (qits-2811): a private one stays on its alias,
			// resolved over qits-private, for the whole run — see EdgeAddresses.
			moved := []string{}
			for _, label := range labels {
				if label != "system" && b.Addresses.ThroughEdge(label) {
					moved = append(moved, api.EdgeHost(label, domain))
				}
			}
			if len(moved) == 0 {
				pc.Log("  every name proved is a private application's, so this run stays on their" +
					" aliases over " + PrivateNetwork)
			} else {
				pc.Log("  from here on this run dials " + strings.Join(moved, ", ") +
					" at their public names — never their aliases again")
			}
			pc.Note(strconv.Itoa(len(probes)) + " names served")
			return nil
		}}
}

// pipelineRefuseEdgeRunner is Acme.edgeRunnerRefusal(Acme.mode(boot.config)) as an error: the mode
// that cannot be read, or the refusal, or nil.
func pipelineRefuseEdgeRunner(c config.BootstrapConfig) error {
	mode, err := config.AcmeModeOf(c)
	if err != nil {
		return err
	}
	if refusal := config.AcmeEdgeRunnerRefusal(mode); refusal != "" {
		return errors.New(refusal)
	}
	return nil
}

// awaitResolverEdge WAITS, BOUNDED, FOR qits-dns TO ANSWER THE LOOKUP — the VIP and upstreams a
// container on this host needs to reach a private application by its public name. The one wait
// names-ready and target-localhost share, so both start what they start with the same resolvers.
// A timeout fails the phase naming the lookup's last miss, and never falls back to a container
// without qits-dns.
//
// forWhat is what the resolvers are for, in the failure's words.
func (p *pipelinePhases) awaitResolverEdge(ctx context.Context, pc engine.PhaseContext,
	timeout time.Duration, forWhat string) (platform.PrivateEdgeResolverSet, error) {
	b := p.boot
	resolvers, err := platform.NewPrivateEdgeResolvers(b.Runner).
		Await(ctx, pc, timeout, b.Config.PollInterval, b.resolvConf)
	var gaveUp *engine.TimeoutError
	if errors.As(err, &gaveUp) {
		return resolvers, errors.New(gaveUp.Error() + "\n" + forWhat + " need " +
			"qits-dns: a container on this host reaches a private application's " +
			"public name only by resolving through its VIP on " + PrivateNetwork +
			", and nothing is started without it. qits-dns comes up at seed-deploy-dns" +
			" — rerun once it is deployed.")
	}
	if err != nil {
		return resolvers, err
	}
	pc.Log("  resolver: qits-dns VIP " + resolvers.VIP + " on " + resolvers.Network +
		", then " + strings.Join(resolvers.Upstreams, ", "))
	return resolvers, nil
}

// awaitServed waits, bounded, until every probe is served over a certificate this program trusts —
// the one wait registry-ready and names-ready share, so "served" means the same thing in both.
// Each poll asks the public probes from this process and every private probe in ONE helper
// container (askThroughResolverEdge).
//
// resolvers is qits-dns's, or the zero set when no probe goes through it; image is the helper's
// image, or "" when no probe goes through it.
func (p *pipelinePhases) awaitServed(ctx context.Context, pc engine.PhaseContext, what string,
	probes []pipelineEdgeProbe, resolvers platform.PrivateEdgeResolverSet, image string,
	timeout time.Duration) error {
	b := p.boot
	privateURLs := []string{}
	for _, probe := range probes {
		suffix := ""
		if probe.ViaResolverEdge {
			suffix = "  (through qits-dns)"
			privateURLs = append(privateURLs, probe.What)
		}
		pc.Log("  " + probe.What + suffix)
	}
	if len(privateURLs) > 0 {
		argv, err := pipelineResolverEdgeProbe(resolvers, image, privateURLs)
		if err != nil {
			return err
		}
		pc.Log("  $ " + strings.Join(argv, " "))
	}
	_, err := engine.Await(ctx, pc, what, timeout, b.Config.PollInterval,
		func(ctx context.Context) (engine.Poll[string], error) {
			answers := map[string]api.Response{}
			if len(privateURLs) > 0 {
				answers = p.askThroughResolverEdge(ctx, resolvers, image, privateURLs)
			}
			waiting := []string{}
			for _, probe := range probes {
				var answer api.Response
				if probe.ViaResolverEdge {
					answer = answers[probe.What]
				} else {
					answer = b.HTTP.Get(ctx, probe.What, map[string]string{})
				}
				if !pipelineEdgeServes(answer) {
					waiting = append(waiting, probe.What+": "+answer.Describe())
				}
			}
			if len(waiting) == 0 {
				return engine.PollDone("served", "served"), nil
			}
			return engine.PollPending[string](strings.Join(waiting, "; ")), nil
		})
	var gaveUp *engine.TimeoutError
	if errors.As(err, &gaveUp) {
		return errors.New(gaveUp.Error() + "\nA failed handshake is a " +
			"certificate this host does not trust yet: qits-certificates orders it " +
			"over DNS-01, so the records have to resolve — rerun once they do. A 421 is " +
			"a service refusing a host it does not serve.")
	}
	return err
}

// awaitServedProbes is names-ready's registry probe only, for registry-ready's wait. Java: the
// three-argument PipelinePhases.awaitServed overload.
func (p *pipelinePhases) awaitServedProbes(ctx context.Context, pc engine.PhaseContext, what string,
	probes []pipelineEdgeProbe) error {
	return p.awaitServed(ctx, pc, what, probes, platform.PrivateEdgeResolverSet{}, "",
		p.boot.Config.EdgeReadyTimeout)
}

// PipelineProbeHelperTimeout is how long one helper round may take: every private host in turn,
// each with its own budget. Java: PipelinePhases.PROBE_HELPER_TIMEOUT.
const PipelineProbeHelperTimeout = 2 * time.Minute

// pipelineProbeHelperTimeoutText is PipelineProbeHelperTimeout as the Java printed it (a
// java.time.Duration), so the helper's failure reads the same.
const pipelineProbeHelperTimeoutText = "PT2M"

// PipelineProbeHelperEntrypoint is the payload image's own binary, which the helper runs as
// `qits-bootstrap http-probe <url>…` (api.ProbeSubcommand). The Java ran
// `java -Xmx96m -cp /opt/qits/app/* …HttpProbe` (PROBE_HELPER_HEAP, "the JVM heap the helper is
// given: one HTTP client at a time, nothing else"); a Go binary needs no heap flag. The path is
// docker/Dockerfile.bootstrap's ENTRYPOINT.
const PipelineProbeHelperEntrypoint = "/usr/local/bin/qits-bootstrap"

// pipelineResolverEdgeProbe is THE HELPER THAT ASKS THE PRIVATE HOSTS WHERE THE RUNNER STANDS
// (qits-2811): docker run --rm --network qits-private --dns <vip> --dns <upstream>…
// --entrypoint /usr/local/bin/qits-bootstrap <payload image> http-probe <url>…. On qits-private,
// so the VIP is reachable; with qits-dns first, so the private names resolve to their services'
// VIPs; and in the payload image, whose binary and trust answered every probe before — see
// api.ProbeMain. Java: PipelinePhases.resolverEdgeProbe.
func pipelineResolverEdgeProbe(resolvers platform.PrivateEdgeResolverSet, image string,
	urls []string) ([]string, error) {
	spec := docker.HostRunRemovedSpec(image).Network(resolvers.Network)
	for _, server := range resolvers.DNS() {
		spec.DNS(server)
	}
	// The platform CA this run trusts, so the helper trusts it too (qits-3273).
	if strings.TrimSpace(api.Anchors()) != "" {
		spec.Env(api.AnchorsEnv, api.Anchors())
	}
	args := append([]string{api.ProbeSubcommand}, urls...)
	return platform.DockerHostRunArgv(spec.Entrypoint(PipelineProbeHelperEntrypoint).Args(args...).Build())
}

// askThroughResolverEdge is one helper round: every private URL's answer, by URL. A helper that
// did not run — a missing image, the network gone, its deadline — is no answer for each of them,
// carrying docker's own last words; a URL the helper printed nothing for is no answer naming that.
func (p *pipelinePhases) askThroughResolverEdge(ctx context.Context,
	resolvers platform.PrivateEdgeResolverSet, image string, urls []string) map[string]api.Response {
	var ran proc.ProcessResult
	argv, err := pipelineResolverEdgeProbe(resolvers, image, urls)
	if err != nil {
		ran = proc.ProcessResult{ExitCode: 127, Tail: []string{err.Error()}}
	} else {
		ran = p.boot.Docker.Run(ctx, proc.CmdOf(argv).WithTimeout(PipelineProbeHelperTimeout), nil)
	}
	read := map[string]api.Response{}
	if ran.OK() {
		read = api.ProbeRead(ran.Captured)
	}
	answers := make(map[string]api.Response, len(urls))
	for _, url := range urls {
		answer, ok := read[url]
		if !ok {
			why := "the probe helper printed no answer for it"
			if !ran.OK() {
				if ran.TimedOut {
					why = "the probe helper did not finish in " + pipelineProbeHelperTimeoutText
				} else {
					why = "the probe helper exited " + strconv.Itoa(ran.ExitCode)
				}
				if last := strings.TrimSpace(ran.TailText(1)); last != "" {
					why += ": " + last
				}
			}
			answer = api.Response{Status: 0, Body: why}
		}
		answers[url] = answer
	}
	return answers
}

// registryProbes is the registry's own probe: https://registry.qits.<domain>/v2/, names-ready's
// entry — but asked from THIS process through the host's own resolvers, never through qits-dns.
// registry-ready runs before the seed images are pushed, long before seed-deploy-dns brings
// qits-dns up, and what it proves is the name the HOST's daemon pushes to: the seed registry on
// this host's 443 (dns-records). After host-join, the host's daemon reaches the deployed registry
// through its qits0 node tunnel.
func (p *pipelinePhases) registryProbes(ctx context.Context, domain string) []pipelineEdgeProbe {
	probes := []pipelineEdgeProbe{}
	for _, probe := range p.edgeProbes(ctx, domain) {
		if probe.Label == RegistryLabel {
			probes = append(probes, pipelineEdgeProbe{What: probe.What, Label: probe.Label})
		}
	}
	return probes
}

// dockerAnchor is THE HOST'S DOCKER DAEMON TRUSTS THE PLATFORM CA FOR THE REGISTRY, before the
// first push by name (qits-3273).
//
// qits-certificates serves a TEMPORARY certificate signed by the platform CA until the Let's
// Encrypt wildcard exists, and the seed registry serves whatever it holds. The host's docker daemon
// trusts only public roots, so this phase reads the CA bundle from qits-certificates
// (GET /certificates/api/anchors, open to anyone: it holds no key) and writes it to
// /etc/docker/certs.d/registry.qits.<domain>/ca.crt. The daemon adds that file to its public roots
// for that host alone, so the file stays harmless once the real certificate is served. No daemon
// restart: the daemon reads the directory on every connection.
//
// This run trusts the same bundle from here on (api.AddTrust), so registry-ready accepts a
// certificate that chains to the platform CA or to a public root.
func (p *pipelinePhases) dockerAnchor() engine.Phase {
	return engine.Phase{ID: "docker-anchor",
		Title: "give the host's docker daemon the platform CA for registry.qits.<domain>",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			anchorsURL := b.Config.CertificatesURL() + "/api/anchors"
			pem, err := engine.Await(ctx, pc, "the platform CA at "+anchorsURL,
				b.Config.EdgeReadyTimeout, b.Config.PollInterval,
				func(ctx context.Context) (engine.Poll[string], error) {
					answer := b.HTTP.Get(ctx, anchorsURL, map[string]string{"Accept": "text/plain"})
					if answer.OK() && strings.Contains(answer.Body, "BEGIN CERTIFICATE") {
						return engine.PollDone(answer.Body, "read"), nil
					}
					return engine.PollPending[string](answer.Describe()), nil
				})
			if err != nil {
				return err
			}
			if err := api.AddTrust(pem); err != nil {
				return err
			}
			domain, err := b.Config.RequiredDomain()
			if err != nil {
				return err
			}
			registryHost := pipelinePublicRegistryHost(domain)
			argv, err := pipelineDockerAnchorCommand(registryHost, pem)
			if err != nil {
				return err
			}
			wrote := b.Docker.Run(ctx, proc.CmdOf(argv), pc.Log)
			if err := Must(wrote, "writing "+pipelineDockerAnchorPath(registryHost)+" on this host failed"); err != nil {
				return err
			}
			pc.Log("  " + pipelineDockerAnchorPath(registryHost) + " holds the platform CA")
			count, err := api.ParseCount(pem)
			if err != nil {
				return err
			}
			pc.Note(strconv.Itoa(count) + " anchor(s) for " + registryHost)
			return nil
		}}
}

// pipelineDockerAnchorPath is where docker reads a registry's extra CA from.
func pipelineDockerAnchorPath(registryHost string) string {
	return "/etc/docker/certs.d/" + registryHost + "/ca.crt"
}

// pipelineDockerAnchorCommand is the host command: the bundle written beside the target and moved
// over it, so the daemon never reads half a file. The PEM is data in a quoted here-document:
// nothing in it expands.
func pipelineDockerAnchorCommand(registryHost, pem string) ([]string, error) {
	path := pipelineDockerAnchorPath(registryHost)
	script := "set -eu\n" +
		"mkdir -p '/etc/docker/certs.d/" + registryHost + "'\n" +
		"cat > '" + path + ".new' <<'QITS_PLATFORM_CA'\n" +
		strings.TrimSpace(pem) + "\n" +
		"QITS_PLATFORM_CA\n" +
		"chmod 0644 '" + path + ".new'\n" +
		"mv '" + path + ".new' '" + path + "'\n" +
		"echo 'wrote " + path + "'\n"
	return seedOnHost(script)
}

// registryReady is THE PUBLIC REGISTRY NAME ANSWERS OVER A CERTIFICATE THIS HOST TRUSTS — and not
// one image is pushed before this passes (owner ruling 2026-11-05; qits-3273).
//
// Every image this boot pushes goes to registry.qits.<domain>, the name the deployer, the target
// and every CI slot pull by. The seed registry (qits-artifacts-goservice since qits-3560) serves
// that name on 443 itself. It starts from what qits-certificates exported: the TEMPORARY
// certificate, signed by the platform CA, until the Let's Encrypt one exists. It then fetches the
// newer one from qits-certificates itself; a start after the export holds it already.
// docker-anchor has by now given the docker daemon the CA and this process trusts it
// (api.AddTrust), so either passes. The probe is /v2/, where the service's own 401 of the token
// dance is the answer. ACME off or on staging is refused before a poll: a staging certificate
// chains to neither.
//
// WHY NOTHING NEEDS AN EARLIER PUSH. The seed registry and qits-certificates start from local
// images, so they need nothing from the registry. Every seed deploy pulls
// registry.qits.<domain>/qits/<app>:<version> through this same name.
//
// A pass latches the registry label in Boot.Addresses. The store is still READ at its alias, over
// qits-private. Every host pull after the registry's own seed deploy goes through the qits0 tunnel
// host-join joins (registry-tunnel proves it).
//
// SO DOES EVERY PUSH OF A RERUN PAST THAT SEED DEPLOY (qits-4839): this host's 443 no longer holds
// the registry, so the phase proves it through the tunnel. That needs the host joined, which
// host-join does only later, so a tunnel that is down is joined here.
func (p *pipelinePhases) registryReady() engine.Phase {
	return engine.Phase{ID: "registry-ready",
		Title: "wait for registry.qits.<domain> to answer over a certificate this host trusts",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			domain, err := b.Config.RequiredDomain()
			if err != nil {
				return err
			}
			if err := pipelineRefuseEdgeRunner(b.Config); err != nil {
				return err
			}
			if b.RegistryCertificateProven() {
				return engine.Skip(api.EdgeHost(RegistryLabel, domain) + " is already proven")
			}
			if p.registryDeployed(ctx) {
				recorded := platform.NewBootstrapState(
					filepath.Join(b.State.WrapperDir, platform.BootstrapStateFileName))
				if err := recorded.Read(); err != nil {
					return err
				}
				// No target of this installation's: nothing to join as, and the proof decides.
				if id, ok := recorded.LocalhostTargetID(); ok {
					if err := p.ensureJoined(ctx, pc, id); err != nil {
						return err
					}
				}
				if err := p.awaitRegistryThroughTunnel(ctx, pc, pipelinePublicRegistryHost(domain)); err != nil {
					return err
				}
			} else if err := p.awaitServedProbes(ctx, pc, api.EdgeHost(RegistryLabel, domain),
				p.registryProbes(ctx, domain)); err != nil {
				return err
			}
			if err := b.Addresses.Ready([]string{RegistryLabel}); err != nil {
				return err
			}
			registryHost, err := b.RegistryHost()
			if err != nil {
				return err
			}
			pc.Log("  every push of this run goes to " + registryHost +
				"; the store is still read at its alias over " + PrivateNetwork)
			pc.Note(registryHost + " served")
			return nil
		}}
}

// registryDeployed is whether the deployer runs the registry: then the seed registry and its 443
// are gone, and the name leads into the private network. Asked of docker, because a rerun
// remembers nothing.
func (p *pipelinePhases) registryDeployed(ctx context.Context) bool {
	return seedDeployerManagedEdge(p.boot.Docker.RunningNames(ctx), p.boot.Docker.ServiceNames(ctx),
		p.boot.Config.EnvName)
}
