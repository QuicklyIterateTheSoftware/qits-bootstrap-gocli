package phases

import (
	"context"
	"net"
	"slices"
	"sort"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// --- the first account ------------------------------------------------------------------------

// pipelineRegisterLines is THE FIRST ACCOUNT IN THE CLOSING REPORT (qits-4837), and the way back for
// somebody who lost every device: the same command (qits-5482).
//
// WHY THE COMMAND GOES THROUGH THIS HOST. The idp is private, and a device joins the private network
// with a link of the idp, which only an admin can make. Whoever has SSH to this server owns the idp's
// database anyway, so the idp's own binary makes one there. The bootstrap mints nothing: a token of its
// own would make an admin and lie in a file for days.
//
// WHY -D. This boot brings up no public ingress, so the link leads to the idp's private page. This host
// has joined the network (host-join), and its resolver sends the platform's names into the tunnel. So
// SSH's SOCKS proxy reaches that page by its own name, over its own certificate, which is what a
// passkey is bound to. The command stays open for as long as the link is good.
//
// door is the project's door, where the landing app would be.
func pipelineRegisterLines(connect, door string) []string {
	return []string{
		"register:  THE FIRST ACCOUNT, and the way back for whoever lost every device. On your own " +
			"computer, run",
		"           this, with a user of this server who may use docker for <user>:",
		"             " + connect,
		"           It prints a link that is good for one hour and one device, and how to open it. The " +
			"page connects",
		"           that device to the private network and then makes your account, an admin. Leave the " +
			"command open",
		"           until then; Ctrl-C ends it. Run it again for another link.",
		"           On a certificate warning, stop: the Let's Encrypt certificate is not there yet.",
		"           Registering then opens " + door + "/, where no app answers yet. That is expected.",
		"           For a further device of somebody who can still sign in, add --user <username> after " +
			"connect-device.",
	}
}

// pipelineConnectDevice is that one command. It is in the README of qits-idp-goservice too. Two
// containers run while the idp is being replaced: docker lists the newest first. The bootstrap does not
// know who may sign in to this host, so the person puts their user in.
func pipelineConnectDevice(server, envName string) string {
	return "ssh -t -D 1080 <user>@" + server + " 'docker exec $(docker ps -q -f label=com.docker.swarm.service.name=" +
		model.WireAlias("idp", envName) + " | head -n1) /work/qits-idp-goservice connect-device && sleep 1h'"
}

// pipelineRegistryLoginLines is a credential for this workstation, to pull from the registry and
// read the git host with. It is commissioned as the bootstrap's own client, the one client whose
// secret the state file holds: those of the seed services are in qits-deployments' registry alone.
func pipelineRegistryLoginLines(idpURL, registry, envName, stateFile string) []string {
	lines := []string{
		"login:     a PULL needs a credential as much as a PUSH does, and the idp issues one " +
			"per workstation.",
		"           Ask for yours on this server, as " + model.BootstrapClientID(envName) +
			", the one client whose secret is in",
		"           " + stateFile + ":",
	}
	lines = append(lines, pipelineClientCurl(envName, stateFile, "-H 'Content-Type: application/json' \\",
		"-d '{\"contextKind\":\"workstation\",\"contextId\":\"<hostname>\"}' \\",
		idpURL+"/api/clients")...)
	lines = append(lines,
		"           The answer's clientId and secret are the credential. It pulls; only a "+
			"release publishes.",
		"           docker asks for the secret:",
		"             docker login "+registry+" -u <clientId>",
		"           Hand it back when the workstation is done with it: DELETE "+
			"/idp/api/clients/<clientId>.")
	return lines
}

// pipelineClientCurl is one curl on the private network as the bootstrap's own client, whose
// secret goes from the state file to curl's standard input, so no command line shows it.
func pipelineClientCurl(envName, stateFile string, arguments ...string) []string {
	client := model.BootstrapClientID(envName)
	lines := []string{
		"             sed -n 's/^IDP_SECRET_" + model.ClientKey(client) +
			"=\\(.*\\)$/user = \"" + client + ":\\1\"/p' \\",
		"               " + stateFile + " \\",
		"               | docker run -i --rm --network " + PrivateNetwork +
			" curlimages/curl -sS -K - \\",
	}
	for _, argument := range arguments {
		lines = append(lines, "                 "+argument)
	}
	return lines
}

// pipelineDomainLines is the domain's place in the closing report: what the zone holds, and which
// certificate qits-certificates holds.
//
// QITS-DNS KEEPS THE ZONE, AND THIS BLOCK READS IT BACK (qits-2293, qits-3256): the dns: lines are
// passed in — pipelineDnsLines over a Hetzner read and two lookups the summary made — so the block
// stays a pure function of what was found.
//
// A FAILED ORDER IS A LINE HERE, NOT A FAILED BOOT. The commonest reason is a record the world has
// not seen yet, which fixes itself in minutes to hours and which this program can neither hurry nor
// detect. qits-certificates retries by itself, so this block says where to look.
func pipelineDomainLines(domain, environment string, mode config.AcmeMode, email, certificate string,
	projectSlugs, extraSans, dnsLines []string) []string {
	lines := []string{"domain:    " + domain + " — its zone is at Hetzner, and qits-dns writes every " +
		"record in it."}
	lines = append(lines, dnsLines...)
	lines = append(lines, pipelineProjectLines(projectSlugs, extraSans)...)
	lines = append(lines, pipelineTlsLines(domain, mode, email, certificate, environment)...)
	return lines
}

// pipelineLookupRecord is one name the closing report looked up: the addresses it got, or why it
// got none. Java: PipelinePhases.Lookup.
type pipelineLookupRecord struct {
	Name      string
	Addresses []string
	// Failure is "" when the name resolved (Java: null).
	Failure string
}

// pipelineLookup is the resolver, once, for the closing report. A failure is an answer, never an
// error.
func pipelineLookup(ctx context.Context, name string) pipelineLookupRecord {
	addresses, err := pipelineResolver(ctx, name)
	if err != nil {
		return pipelineLookupRecord{Name: name, Addresses: []string{}, Failure: err.Error()}
	}
	return pipelineLookupRecord{Name: name, Addresses: addresses}
}

// pipelineResolver is this host's resolver (Java: InetAddress.getAllByName); a seam for tests.
var pipelineResolver = func(ctx context.Context, name string) ([]string, error) {
	return net.DefaultResolver.LookupHost(ctx, name)
}

// pipelineDnsLines is THE dns: LINES: WHAT THE ZONE HOLDS AND WHAT A RESOLVER ANSWERS (qits-2293).
// The RRSets the edge labelled qits-exposure=public and =private, counted and named, then
// node.<domain> and idp.qits.<domain> as this host resolves them, each held against the given
// address. A failed read or lookup, or an address that is not the given one, is a line — never a
// failed boot: the platform is up, and this is evidence.
//
// No wildcard is listed because none is wanted: the edge writes exact records only, and a wildcard
// beside them is the mixed zone behind the qits-2273 and qits-2280 outages.
//
// publics and privates are nil when the zone was not read for want of a token (Java: null).
func pipelineDnsLines(domain, address string, publics, privates *api.Listing,
	lookups []pipelineLookupRecord) []string {
	lines := []string{"dns:       qits-dns writes node." + domain + " (A " + address + "), the apex and " +
		"a CNAME per host; no wildcard."}
	lines = append(lines, pipelineRrsetLines(api.Public, publics)...)
	lines = append(lines, pipelineRrsetLines(api.Private, privates)...)
	width := 0
	for _, lookup := range lookups {
		width = max(width, len(lookup.Name))
	}
	for _, lookup := range lookups {
		name := lookup.Name + strings.Repeat(" ", width-len(lookup.Name))
		switch {
		case lookup.Failure != "":
			lines = append(lines, "             "+name+"  does NOT resolve here: "+lookup.Failure)
		case slices.Contains(lookup.Addresses, address):
			lines = append(lines, "             "+name+"  resolves to "+strings.Join(lookup.Addresses, ", ")+
				" — the given address")
		default:
			lines = append(lines, "             "+name+"  resolves to "+strings.Join(lookup.Addresses, ", ")+
				" — NOT the given address "+address)
		}
	}
	return lines
}

// pipelineRrsetLines is one exposure's RRSets as a count and the names, wrapped; or why the zone
// was not read.
func pipelineRrsetLines(exposure string, listing *api.Listing) []string {
	head := "             " + exposure + strings.Repeat(" ", 8-len(exposure))
	if listing == nil {
		return []string{head + "not read: no QITS_DNS_HETZNER_TOKEN in this run"}
	}
	if !listing.OK() {
		return []string{head + "not read: " + listing.Failure}
	}
	names := make([]string, 0, len(listing.RrSets))
	for _, rrset := range listing.RrSets {
		names = append(names, rrset.Name+" "+rrset.Type)
	}
	sort.Strings(names)
	colon := ""
	if len(names) > 0 {
		colon = ":"
	}
	lines := []string{head + strconv.Itoa(len(names)) + " RRSets labelled " + api.OwnerLabel + "=" +
		exposure + colon}
	indent := "               "
	line := ""
	for _, name := range names {
		if line != "" && len(indent)+len(line)+2+len(name) > 100 {
			lines = append(lines, indent+line)
			line = ""
		}
		if line != "" {
			line += ", "
		}
		line += name
	}
	if line != "" {
		lines = append(lines, indent+line)
	}
	return lines
}

// pipelineRecordsMissing is PHASE C'S TEST: WHAT dns-records WAITS TO SEE LISTED, as the list of
// what is missing — empty when node A holds the address and the registry host is a CNAME to
// node.<domain>.. Names are relative to the zone, the way Hetzner lists them.
func pipelineRecordsMissing(listing api.Listing, domain, address string) []string {
	if !listing.OK() {
		return []string{"the zone was not read: " + listing.Failure}
	}
	missing := []string{}
	registry := pipelineRelativeName(api.EdgeHost(RegistryLabel, domain), domain)
	target := "node." + domain + "."
	if node, ok := pipelineRrset(listing, "node", "A"); !ok {
		missing = append(missing, "no node A record")
	} else if !slices.Contains(node.Values, address) {
		missing = append(missing, "node A holds "+pipelineJavaList(node.Values)+", not "+address)
	}
	if cname, ok := pipelineRrset(listing, registry, "CNAME"); !ok {
		missing = append(missing, "no "+registry+" CNAME record")
	} else if !slices.ContainsFunc(cname.Values, func(value string) bool {
		return strings.EqualFold(pipelineAbsolute(value), target)
	}) {
		missing = append(missing, registry+" CNAME holds "+pipelineJavaList(cname.Values)+", not "+target)
	}
	return missing
}

// pipelineRecordsToCreate is WHAT dns-records CREATES: node A with the address and the registry
// host as a CNAME to node.<domain>., each only when no RRSet of that name and type is listed. Node
// first, so the CNAME never points at nothing. A listed record with another value is not here: it
// is not this run's to change.
func pipelineRecordsToCreate(listing api.Listing, domain, address string) []api.RrSet {
	create := []api.RrSet{}
	if _, ok := pipelineRrset(listing, "node", "A"); !ok {
		create = append(create, api.RrSet{Name: "node", Type: "A", Values: []string{address}})
	}
	registry := pipelineRelativeName(api.EdgeHost(RegistryLabel, domain), domain)
	if _, ok := pipelineRrset(listing, registry, "CNAME"); !ok {
		create = append(create, api.RrSet{Name: registry, Type: "CNAME", Values: []string{"node." + domain + "."}})
	}
	return create
}

func pipelineRrset(listing api.Listing, name, typ string) (api.RrSet, bool) {
	for _, rrset := range listing.RrSets {
		if strings.EqualFold(rrset.Name, name) && strings.EqualFold(rrset.Type, typ) {
			return rrset, true
		}
	}
	return api.RrSet{}, false
}

// pipelineRelativeName is registry.qits.<domain> as the zone names it: registry.qits.
func pipelineRelativeName(host, domain string) string {
	return host[:len(host)-len(domain)-1]
}

func pipelineAbsolute(name string) string {
	if strings.HasSuffix(name, ".") {
		return name
	}
	return name + "."
}

// pipelineJavaList is a list the way Java's List.toString prints it, for the texts that quote one.
func pipelineJavaList(values []string) string {
	return "[" + strings.Join(values, ", ") + "]"
}

// pipelineProjectLines is THE PROJECT TIER, BESIDE THE RECORDS: WHAT COVERS IT. The certificate is
// covered by construction: qits-certificates derives *.<project>.<domain> and
// *.<env>.<project>.<domain> from qits-projects' ProjectCreated events. A PROJECT CREATED AFTER
// THIS BOOT NEEDS NOTHING DONE TO IT. The projects are counted against the certificate's name
// budget rather than listed, because every one is covered.
func pipelineProjectLines(projectSlugs, extraSans []string) []string {
	lines := []string{
		"projects:  qits-certificates derives *.<project>.<domain> and " +
			"*.<env>.<project>.<domain> as certificate",
		"           names from qits-projects' own ProjectCreated events, so every " +
			"project's hosts are",
		"           covered by construction. A PROJECT CREATED LATER IS COVERED TOO: its " +
			"creation event",
		"           triggers the next order — no rerun of this boot, no restart.",
	}
	if len(projectSlugs) == 0 {
		lines = append(lines,
			"           No project list was read, so this run cannot count them. Nothing "+
				"turns on that: the",
			"           certificate follows the events rather than this report.")
	}
	return append(lines, pipelineSanBudgetLines(projectSlugs, extraSans)...)
}

// pipelineSanBudgetLines is THE 100-NAME CAP, AND WHERE THIS PLATFORM STANDS AGAINST IT. Let's
// Encrypt issues at most 100 SANs on one certificate, and the derived set now grows with the
// PROJECTS — so the number that used to be fixed is a number that moves while nobody is watching
// it. An order that crosses the cap fails whole: every name goes down with it, not just the one
// that was one too many.
//
// Printed with the arithmetic rather than as a total, because the total answers "am I near it" and
// the arithmetic answers "what will move it": P*E is the term that grows twice.
func pipelineSanBudgetLines(projectSlugs, extraSans []string) []string {
	lines := []string{
		"sans:      the certificate holds 2 + P + P*E + extras names — the apex and " +
			"*.<domain>, one per",
		"           project, and one per project AND environment for the projects that " +
			"HAVE environments.",
		"           The old top-level per-environment tier is gone: an environment only " +
			"exists inside a",
		"           project. Let's Encrypt caps a certificate at 100, and an order over " +
			"the cap fails WHOLE,",
		"           taking the names that would have worked with it.",
	}
	if len(projectSlugs) > 0 {
		// E is this platform's environment count, which is one. The P*E term is an upper bound:
		// a project that supports no environments pays none of it, and which projects do is a
		// live read this report does not make.
		projects := len(projectSlugs)
		total := 2 + projects + projects + len(extraSans)
		lines = append(lines, "           Here E=1 and P="+strconv.Itoa(projects)+" with "+
			strconv.Itoa(len(extraSans))+" extra, so at most "+strconv.Itoa(total)+" of 100.")
	}
	resolved := "nothing"
	if len(extraSans) > 0 {
		resolved = strings.Join(extraSans, ", ")
	}
	return append(lines,
		"           QITS_ACME_EXTRA_SANS is AD-HOC NAMES ONLY now — names outside those "+
			"shapes. The per-",
		"           project debt it used to carry is retired, so it is empty on an "+
			"ordinary platform.",
		"           This run resolved: "+resolved)
}

// pipelineTlsLines is the certificate half, in the four states a run can end in: a staging
// certificate, a production one, issuance switched off, and an order that did not go through.
// qits-certificates holds and orders the certificate (qits-3273); until the Let's Encrypt one
// exists it serves a TEMPORARY one signed by the platform CA, which platform services trust and
// browsers do not.
func pipelineTlsLines(domain string, mode config.AcmeMode, email, certificate, environment string) []string {
	logs := "docker service logs " + model.WireAlias(model.Certificates, environment)
	if config.AcmeStaging.Word() == certificate {
		return []string{
			"tls:       ISSUED — qits-certificates holds a Let's Encrypt STAGING " +
				"certificate for " + domain + ".",
			"           A browser still refuses it: staging issues from an untrusted " +
				"root. When you are",
			"           satisfied, rerun with QITS_ACME_MODE=production — NO redeploy by " +
				"hand: the deployer",
			"           rolls each new certificate out to the services that serve it.",
		}
	}
	if config.AcmeProduction.Word() == certificate {
		return []string{
			"tls:       ISSUED — qits-certificates holds a real Let's Encrypt " +
				"certificate for " + domain + ".",
			"           Browsers accept it. It renews by itself, and the deployer rolls " +
				"each new one out.",
		}
	}
	if mode == config.AcmeOff {
		return []string{
			"tls:       ISSUANCE OFF (QITS_ACME_MODE=off) — qits-certificates serves " +
				"only its TEMPORARY",
			"           certificate, signed by the platform CA, which browsers reject. " +
				"Rerun with",
			"           QITS_ACME_MODE=production to have it order one.",
		}
	}
	return []string{
		"tls:       NOT ISSUED — the order did not go through, so qits-certificates " +
			"still serves its TEMPORARY",
		"           certificate, signed by the platform CA: platform services trust " +
			"it, browsers do not.",
		"           It orders over DNS-01 and keeps retrying by itself: it writes the " +
			"_acme-challenge TXT records",
		"           at Hetzner with QITS_DNS_HETZNER_TOKEN (the seed directly, the " +
			"deployed service through",
		"           qits-egress). The usual reasons are that token, qits-egress, or a " +
			"name in the dns: lines above",
		"           that does not resolve yet. No port has to reach this host for it — " +
			"port 80 plays no part.",
		"           Its log: " + logs + " (account " + email + ", " + mode.Word() + ")",
	}
}
