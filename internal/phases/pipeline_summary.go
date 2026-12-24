//go:build port_pipeline || pipeline_s4

package phases

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// --- the closing report ------------------------------------------------------------------------

// summary is the closing report: what runs, where every door is, and what is the person's to do.
// Java: PipelinePhases.summary.
func (p *pipelinePhases) summary() engine.Phase {
	return engine.Phase{ID: "summary", Title: "the platform",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			report := b.State.Summary
			add := func(lines ...string) { report = append(report, lines...) }
			add("")
			for _, line := range b.Docker.Ps(ctx, "table {{.Names}}\t{{.Status}}") {
				if strings.Contains(line, "qits") || strings.HasPrefix(line, "NAMES") {
					add(line)
				}
			}
			env := b.Config.EnvName
			add("")
			// THE BROWSER DOOR IS THIS PLATFORM'S OWN PROJECT DOOR — see
			// BootstrapConfig.publicOrigin.
			door, err := b.Config.PublicOrigin()
			if err != nil {
				return err
			}
			// THE LOGIN IS A SERVICE HOST, like every other. A door serves no /idp path.
			idp, err := b.Config.IdpOrigin()
			if err != nil {
				return err
			}
			authority, err := b.Config.EnvAuthority()
			if err != nil {
				return err
			}
			// EVERY PUBLIC NAME IS READ RIGHT TO LEFT, <app>[.<env>].<project>.<domain>, and the
			// PROJECT LABEL IS MANDATORY: there is no unqualified application tier and no
			// top-level <env>.<domain> tier. This platform is simply the project called `qits`, so
			// an app host is <app>. of ITS innermost door and nothing else — <app>.qits.<domain>,
			// since that project has environments disabled (PlatformModel.PROJECT_HAS_ENVIRONMENTS).
			apex, err := b.Config.RequiredDomain()
			if err != nil {
				return err
			}
			appHost := "https://<app>." + authority
			// Both depths on the return list whatever this project's shape: it is an allow-list,
			// not a router.
			projectAuthority, err := b.Config.ProjectAuthority()
			if err != nil {
				return err
			}
			returns := "*." + projectAuthority + " and *." +
				model.InnermostDoorOf(true, env, projectAuthority)
			cookieDomain, err := b.Config.BrowserSsoCookieDomain()
			if err != nil {
				return err
			}
			add("door:      " + door + "/ — the address of the platform's web app, " +
				"qits-landing-app. This boot")
			add("           does not deploy that app, so nothing answers there yet. Each " +
				"service answers on a")
			add("           name of its own below.")
			add("           The registry, the mirror and the git host publish no port of " +
				"their own: each is")
			add("           reached at its public name below, over TLS. " +
				"EVERY method on")
			add("           those three names needs a bearer, reads included. All three " +
				"are private: their")
			add("           names resolve to their VIPs on qits-private, which this " +
				"host reaches through")
			add("           its qits0 node tunnel — joined by the host-join phase as the " +
				"localhost target's")
			add("           node. Containers resolve them through qits-dns.")
			add("apps:      EVERY SERVICE HAS A HOST OF ITS OWN: " + appHost + "/ serves")
			add("           that service's UI at / and its wire routes beside it — idp, " +
				"projects,")
			add("           workspaces, artifacts, events, " +
				"deployments, system, and the")
			add("           three above.")
			add("           EVERY NAME CARRIES ITS PROJECT: <app>." + apex + " and " +
				"<app>." + env + "." + apex + " are retired")
			add("           and serve nothing, and so is the bare apex " + apex +
				" — a name is read right to")
			add("           left, <app>[.<env>].<project>." + apex + ". Another " +
				"project's hosts have the same")
			add("           shape with its own slug: <app>.<env>.<project>." + apex +
				", or <app>.<project>." + apex)
			add("           where that project supports no environments.")
			add("           ONE LOGIN COVERS THEM ALL: the session cookie is scoped to " +
				cookieDomain + " and the")
			add("           idp accepts a return to " + returns + " — exactly one extra " +
				"label, same port.")
			add("sign in:   " + idp + "/idp/login — the login page, on the idp's own host.")
			add("           It is where a passkey ceremony happens and the only origin the " +
				"idp accepts one")
			add("           from. Any service host sends an anonymous browser here and " +
				"takes it back after.")
			registry := pipelinePublicRegistryHost(apex)
			if b.State.ProgressMovedTo != "" {
				add("progress:  the bootstrap's progress page moved to " +
					b.State.ProgressMovedTo + " at registry-tls-handoff,")
				add("           when 443 went to the platform's registry.")
			}
			add("registry:  " + registry +
				" — the platform's OWN images and packages (" +
				model.WireAlias(model.Artifacts, env) + ")")
			stateFile := filepath.Join(b.State.WrapperDir, platform.BootstrapStateFileName)
			publicIP, err := config.PublicIP(b.Config)
			if err != nil {
				return err
			}
			add(pipelineRegistryLoginLines(b.Config.IdpDialURL(), registry, env, stateFile)...)
			add(pipelineRegisterLines(idp+"/idp/register", door,
				"https://"+api.EdgeHost("public", apex)+"/onboarding",
				publicIP, b.State.RegisterToken,
				b.State.RegisterTokenRecorded, stateFile,
				pipelineDeviceTokenLines(b.Config.IdpDialURL(), "http://"+
					model.WireAlias("onboarding", env)+":8080/onboarding", env,
					stateFile),
				pipelineMintLines(b.Config.IdpDialURL(), env, stateFile))...)
			add("ipv6:      ONE HOST RULE, and without it every vhost client HANGS rather " +
				"than fails. The")
			add("           launcher installs it on each run, so it is already in place " +
				"unless the run said")
			add("           otherwise — it needs root, and a warning there means it is " +
				"yours to run:")
			add("             sudo ip6tables -I INPUT -i lo -p tcp --dport " +
				strconv.Itoa(b.Config.Port) + " -j REJECT \\")
			add("               --reject-with tcp-reset")
			add("           The resolver answers ::1 first for a *.localhost name and " +
				"swarm's routing mesh is")
			add("           IPv4-only: the ingress listener ACCEPTS the v6 connection and " +
				"never serves it, so")
			add("           curl, docker, git, maven and npm all sit there. The reset " +
				"makes each one fall back")
			add("           to IPv4 at once. A host-mode publish never had this — " +
				"docker-proxy bound both")
			add("           families — so it arrives with ingress. The rule does NOT " +
				"survive a reboot, which")
			add("           is why the launcher installs it every time rather than once.")
			add("memory:    the host-oom phase configures systemd-oomd and swap on this host, " +
				"so memory")
			add("           pressure kills ONE workload instead of hanging the machine — the " +
				"kernel's own")
			add("           killer never fires in time, and oomd ignores oom_score_adj. A " +
				"warning there")
			add("           means it is yours to run:")
			add("             sudo apt-get install -y systemd-oomd")
			add("             printf '[Slice]\\nManagedOOMMemoryPressure=kill\\n" +
				"ManagedOOMMemoryPressureLimit=" + HostOomdPressureLimit + "\\n' \\")
			add("               | sudo tee /etc/systemd/system/system.slice.d/" +
				HostOomdDropIn)
			add("             printf '[Slice]\\nManagedOOMSwap=kill\\n' \\")
			add("               | sudo tee /etc/systemd/system/-.slice.d/" + HostOomdDropIn)
			add("             # and [Service] ManagedOOMPreference=omit under " +
				"/etc/systemd/system/<unit>.d/ for")
			add("             #   " + strings.Join(HostOomdOmitUnits, " ") +
				" — containerd holds every")
			add("             #   container's shim, so oomd killing it stops every " +
				"container at once")
			add("             sudo systemctl daemon-reload && sudo systemctl restart " +
				"systemd-oomd")
			add("             # swap: oomd asks for it — without it a host livelocks faster " +
				"than oomd reacts")
			add("           `oomctl` lists the two rules when it is in place.")
			add("network:   the host-bbr phase makes BBR this host's TCP congestion control, " +
				"because cubic")
			add("           collapses on a route that drops 1-2% and BBR does not. A new " +
				"container is born")
			add("           with the host's value; a running one keeps its own until it " +
				"is recreated. A")
			add("           warning there means it is yours to run:")
			add("             echo tcp_bbr | sudo tee " + HostBbrModulesFile)
			add("             echo net.ipv4.tcp_congestion_control=bbr | sudo tee " +
				HostBbrSysctlFile)
			add("             sudo sysctl -w net.ipv4.tcp_congestion_control=bbr")
			add("           and remove any other net.ipv4.tcp_congestion_control line the " +
				"phase named.")
			// THE TARGET THIS RUN STARTED OR FOUND, by container — the one name a person needs to
			// read its log. It is not a deployment, so nothing else here names it.
			if b.State.TargetContainer != "" {
				add("target:    " + b.State.TargetContainer + " (" + p.targetLabel(ctx) +
					") — a plain container on this host, not a")
				add("           deployment: it rolls itself over when qits-system pins a " +
					"newer version.")
				add("           Read it with: docker logs -f " +
					b.State.TargetContainer)
			}
			// THE PUBLIC FORM AND NOTHING ELSE. /git/<repoId> is the storage scheme — qits-projects'
			// internal address for the bare — and the deployed git host serves it to that service's
			// client alone. Printing it here would be printing an address a person is refused.
			//
			// THE SLUG IS THE PUBLIC SPELLING OF THE FIRST SEGMENT. qits-projects matches the
			// project segment by id OR slug and the git host passes it through verbatim, so
			// /git/qits/<repo>.git is the address a person is given — a name they can read and
			// type, rather than the uuid a machine holds. The machine form is printed beside it,
			// below, because that is what every service on qits-net dials.
			project := b.State.ProjectID
			if strings.TrimSpace(project) == "" {
				project = "<projectId>"
			}
			githost := "https://" + api.EdgeHost("githost", apex)
			add("git host:  " + githost + "/git/" +
				model.Project + "/<repo>.git — qits-githost.")
			add("           The first segment is the PROJECT (" + model.Project +
				" holds every repository this run seeded)")
			add("           and the second is the repository's name. That pair is the only " +
				"clone url there is:")
			add("           /git/<repoId> is the storage scheme, and the git host serves it " +
				"to its storage client alone.")
			add("           EVERY method needs a bearer here, reads included — as on the " +
				"two registry names.")
			add("           Mint one with the credential of the login: lines, which curl asks " +
				"for, and clone with it:")
			add("             curl -u <clientId> " + githost +
				"/token        (the access_token is in the answer)")
			add("             git -c http.extraHeader=\"Authorization: Bearer <token>\" " +
				"clone \\")
			add("               " + githost + "/git/" +
				model.Project + "/qits-qits.git")
			add("           The first segment is the SLUG above or the project's id, and " +
				"both always resolve.")
			add("           On qits-net it is " + b.Config.GitHostURL() + "/" + project +
				"/<repo>, which is what every service dials.")
			add("mode:      restore — every checkout was stood at its newest release tag, " +
				"and that is what the seed")
			add("           images and the deployments were both built from. Local mains " +
				"were pushed and deploy")
			add("           nothing.")
			if b.Config.ShipMains {
				add("           --ship-mains WAS SET AND IGNORED: a deployment is " +
					"qits/<app>:<version> and an unreleased")
				add("           main has no version, so shipping one is not something this " +
					"platform can be asked for.")
			}
			add("dev loop:  there is no push that deploys. Cut a release request in " +
				"qits-release and the platform")
			add("           deploys it: the tag fires the release build, the build " +
				"announces the version, and the")
			add("           deployer pulls qits/<app>:<version>. A rerun of this boot " +
				"restores the last release.")
			add("deploy:    a RELEASE deploys — qits-release tags, publishes " +
				"qits/<app>:<version> and")
			add("           announces it, qits-deployments enters a deployment request " +
				"and pulls that image.")
			add("           Pushing a branch deploys nothing, and environment/<name> is " +
				"retired: there is no")
			add("           deploy ref on this platform. Every application takes that " +
				"same road into the one")
			add("           environment: there is no second kind of service and no " +
				"second plane to deploy onto.")
			add("swarm:     " + b.State.Swarm + ". qits-net is an attachable overlay: " +
				"swarm services and")
			add("           plain containers share it and resolve each other by name.")
			add("topology:  qits-deployments owns the environments, the services,")
			add("           the links AND the deployments — one component, at " +
				b.Config.PlatformDeploymentsURL())
			add("names:     every service answers to " + env +
				"-qits-<app>, and deployed containers are")
			add("           qits-pd-" + env + "-qits-<app>-<id8>. One shape: the bare " +
				"qits-<app> a platform")
			add("           service used to answer to is not a name on this platform " +
				"any more.")
			add("trial:     while this is a trial, do not merge anything to main of any " +
				"repository. The next start of")
			add("           the bootstrap reads the mains again, and a changed main is " +
				"another commit to release.")
			add("android:   a release of the Android app runs an emulator and needs /dev/kvm " +
				"on this server, which a")
			add("           virtual machine has with nested virtualisation only. Nothing " +
				"else needs it.")
			add("main:      finalized by the release AFTER its deployment lands — " +
				"qits-release merges the release")
			add("           tag back. A direct push needs -o qits.token=" +
				b.Config.PushToken)
			if b.Config.MachineAuth {
				add("machines:  ENFORCED on release, deployments, artifacts — the idp " +
					"derives its own issuer from the domain")
				add("           the seed services' clients were created at the idp and " +
					"their secrets recorded")
				add("           in qits-deployments' resource registry. Only " +
					model.BootstrapClientID(env) + "'s is in")
				add("           " + filepath.Join(b.State.WrapperDir, ".qits-bootstrap.env"))
			} else {
				add("machines:  gate OFF (QITS_MACHINE_AUTH=0) — release, deployments " +
					"and artifacts trust the network")
			}
			add("state:     seed compose + .qits-bootstrap.env in " + b.State.WrapperDir)
			// qits-dns keeps the zone; the report reads it back and looks two names up, and every
			// answer — a failed one included — is a line rather than a failed boot.
			mode, err := config.AcmeModeOf(b.Config)
			if err != nil {
				return err
			}
			extraSans, err := config.ExtraSans(b.Config, apex)
			if err != nil {
				return err
			}
			dnsReport, err := p.dnsReport(ctx, apex)
			if err != nil {
				return err
			}
			add(pipelineDomainLines(apex, env, mode,
				config.AcmeEmail(b.Config, apex), b.State.Certificate,
				// The name budget grows per PROJECT, so the list comes from the platform. A
				// read that does not answer prints the shape without the count — the same
				// courtesy every optional read in this program keeps.
				p.projectSlugs(ctx),
				extraSans, dnsReport)...)
			add("images:    phase 1 built qits/workspace-base and qits/workspace")
			add("           at the versions qits-workspaces, qits-projects and the train pin,")
			add("           and images-publish pushed them; the train's release requests rebuild " +
				"them. Nothing is supplied by hand.")
			add(pipelineDeferredLines()...)
			b.State.Summary = report
			for _, line := range report {
				pc.Log(line)
			}
			return nil
		}}
}

// dnsReport is the dns: lines' IO: the zone read twice — public, then private — with this run's
// token, and node.<domain> and idp.qits.<domain> looked up. Done here, at the very end, because a
// lookup now caches nothing a later phase depends on.
func (p *pipelinePhases) dnsReport(ctx context.Context, domain string) ([]string, error) {
	b := p.boot
	token := strings.TrimSpace(b.Config.DNSHetznerToken)
	var publics, privates *api.Listing
	if token != "" {
		zone := api.NewHetznerZone(b.HTTP, api.HetznerAPI, token, domain)
		public := zone.Labelled(ctx, api.Public)
		private := zone.Labelled(ctx, api.Private)
		publics, privates = &public, &private
	}
	address, err := config.PublicIP(b.Config)
	if err != nil {
		return nil, err
	}
	return pipelineDnsLines(domain, address, publics, privates, []pipelineLookupRecord{
		pipelineLookup(ctx, "node."+domain), pipelineLookup(ctx, api.EdgeHost(IdpLabel, domain))}), nil
}

// pipelineDeferredLines is WHAT PHASE 1 DID NOT BUILD, AND WHY — model.DeferredToPhase4 and
// model.NotBuilt, one line each under its own heading, so the boot states its own gap rather than
// leaving it to be found (qits-889). The two are not the same gap: the train deploys the first, and
// nothing in this boot builds the others. Java: PipelinePhases.deferredLines.
func pipelineDeferredLines() []string {
	lines := []string{"deferred:  phase 1 left these to the train, which deployed them:"}
	for _, entry := range model.DeferredToPhase4 {
		lines = append(lines, "             "+model.Repo(entry.Name)+" — "+entry.Reason)
	}
	lines = append(lines, "not built: this boot built and deployed none of these:")
	for _, entry := range model.NotBuilt {
		lines = append(lines, "             "+model.Repo(entry.Name)+" — "+entry.Reason)
	}
	return lines
}
