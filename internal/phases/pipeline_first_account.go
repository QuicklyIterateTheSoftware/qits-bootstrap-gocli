package phases

import (
	"context"
	"net"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// --- the first account ------------------------------------------------------------------------

// registerToken is THE KEY TO THE FIRST ACCOUNT, minted once per installation. A person registers
// at /idp/register with it, gets an admin, and the token is spent — so it is minted here, printed
// by the closing report and recorded beside the client secrets.
//
// ONCE, AND THE RECORDED VALUE IS WHAT MAKES IT ONCE. The idp mints a fresh token on every call
// and every one of them creates an admin, so a boot that minted on each rerun would leave a pile
// of live keys to this platform behind it. A rerun that finds IDP_REGISTER_TOKEN in
// .qits-bootstrap.env mints nothing — whether the first account exists yet or not, which is the
// same answer for both and needs no question asked of the idp. A lost or ended token is replaced by
// hand, with the closing report's command.
//
// HERE BECAUSE THIS IS THE FIRST POINT THE IDP ANSWERS, and a row it writes outlives every
// redeploy after it — the store is postgres, not the container. It is dialled with the
// BOOTSTRAP's static client: minting is a static client's right and a commissioned credential may
// not make a person, and the bootstrap's is the one static pair this program holds. It was the
// edge's until the seed clients moved to the idp — the edge's secret is the deployer registry's
// now, and borrowing it here would mean reading a row back to make one call.
//
// A REFUSAL WARNS AND THE BOOT GOES ON. Nothing this platform runs waits on a person registering,
// and the closing report says how to mint one by hand (pipelineMintLines).
func (p *pipelinePhases) registerToken() engine.Phase {
	b := p.boot
	return engine.Phase{ID: "register-token", Title: "mint the first account's register token", Action: func(ctx context.Context, pc engine.PhaseContext) error {
		if b.State.RegisterTokenRecorded {
			return engine.Skip("an earlier run minted one — it is in " + platform.BootstrapStateFileName)
		}
		client := b.State.BootstrapClientID
		secret := b.State.BootstrapSecret
		url := b.Config.IdpDialURL() + "/api/register-tokens"
		pc.Status("POST " + url + " as " + client)
		response := b.Idp.MintRegisterToken(ctx, client, secret)
		if !response.OK() {
			pc.Warn("no register token: " + url + " answered " + response.Describe() +
				". Nobody can register the first account until one is minted; the " +
				"closing report has the command.")
			return nil
		}
		answer := api.Parse(response.Body)
		token, ends := api.Text(answer, "token"), api.Text(answer, "expiresAt")
		if strings.TrimSpace(token) == "" {
			pc.Warn("no register token: " + url + " answered " + strconv.Itoa(response.Status) +
				" with no 'token' field. The closing report has the command to mint one.")
			return nil
		}
		// Recorded before it is printed: a token this run holds and never wrote down is a token
		// lost to a closed terminal, and the next run would mint a second one.
		state := platform.NewBootstrapState(filepath.Join(b.State.WrapperDir, platform.BootstrapStateFileName))
		state.Put(platform.BootstrapRegisterTokenKey, token)
		state.Put(platform.BootstrapRegisterTokenEndsKey, ends) // blank too: not the end of an older token
		if err := state.Write(); err != nil {
			return err
		}
		b.State.RegisterToken, b.State.RegisterTokenEnds = token, ends
		// Not logged here. The closing report prints it once, where a person is reading.
		pc.Log("  minted and recorded in " + state.File())
		pc.Note("minted")
		return nil
	}}
}

// pipelineRegisterLines is THE FIRST LOGIN, STEP BY STEP, IN THE CLOSING REPORT (qits-4837).
//
// WHY IT GOES THROUGH THIS HOST. The idp is private, a private name answers only inside the
// platform's network, and joining that network takes a token only an admin can mint. This host
// has joined (host-join), and its resolver sends the platform's names into the tunnel. So SSH's
// SOCKS proxy reaches every private host by its own name, over its own certificate, which is what
// a passkey is bound to. Nothing is opened to anyone. One forwarded port would not do: the login
// page and its passkey need the idp's own name.
//
// WHY STEP 4 IS A COMMAND AND NOT A PAGE (qits-4841): the page that mints an onboarding token is
// qits-landing-app's, and this boot does not deploy that app. The redeeming needs no app:
// qits-onboarding serves it on the public host.
//
// THE TOKEN IS PRINTED ON THE RUN THAT MINTED IT AND ON NO OTHER. A credential reprinted by every
// boot is on every screen and in every run log. After that the state file holds it, and a run with
// none says how to mint one, because its phase only warned.
//
// ends is when the token ends, as the idp said it; "" is an older idp, which names no end.
//
// door is the project's door, where the landing app would be; onboarding the public page that
// redeems an onboarding token; deviceToken the commands of pipelineDeviceTokenLines; mint the
// commands of pipelineMintLines.
func pipelineRegisterLines(registerURL, door, onboarding, publicIP, minted string, recorded bool,
	ends, stateFile string, deviceToken, mint []string) []string {
	fresh := strings.TrimSpace(minted) != ""
	lines := []string{
		"register:  THE FIRST LOGIN. The login page is private, so go through this server " +
			"with SSH:",
		"           1. On your own computer, run this and leave it open:",
		"                ssh -N -D 1080 <user>@" + publicIP,
		"           2. Open a browser that sends everything through it, name lookups too:",
		"                google-chrome --user-data-dir=\"$HOME/qits-first-login\" \\",
		"                  --proxy-server=socks5://127.0.0.1:1080",
		"              In Firefox: Settings, Network Settings, Manual proxy, SOCKS Host " +
			"127.0.0.1,",
		"              Port 1080, SOCKS v5, and tick \"Proxy DNS when using SOCKS v5\".",
		"           3. There, open " + registerURL + " and register.",
		"              On a certificate warning, stop: the Let's Encrypt certificate is not " +
			"there yet.",
		"              Registering then opens " + door + "/, where no app answers yet. " +
			"That is expected.",
	}
	if fresh {
		lines = append(lines,
			"              The ONE-TIME token makes one user, an admin:",
			"                "+minted,
			"              It is printed only here and kept in "+stateFile+".")
		if ends != "" {
			lines = append(lines, "              It ends at "+ends+", used or not.")
		}
	} else if recorded {
		lines = append(lines,
			"              The ONE-TIME token is IDP_REGISTER_TOKEN in "+stateFile+".",
			"              It is spent once an account exists.")
		if ends != "" {
			lines = append(lines, "              It ends at "+ends+", used or not. After that, mint another "+
				"with the last command below.")
		} else {
			lines = append(lines, "              It may have ended. If it is refused, mint another with the "+
				"last command below.")
		}
	} else {
		lines = append(lines, "              This run minted NO token. Mint one with the command below.")
	}
	lines = append(lines, "           4. On this server, mint a token for your computer or phone. First find "+
		"your user's id:")
	lines = append(lines, deviceToken...)
	lines = append(lines,
		"           5. The answer's \"token\" works once, within 24 hours. Redeeming it joins "+
			"the private network:",
		"              - On Linux with Docker, run this there and paste the token when it asks:",
		"                  curl -fsSL "+onboarding+" | sh",
		"                It installs the qits CLI and prints the sign-in command. A browser "+
			"needs the proxy",
		"                configuration http://127.0.0.1:47813/proxy.pac.",
		"              - On any other computer or phone, install the WireGuard app, open the "+
			"answer's",
		"                \"pageUrl\" there and import the config the page makes.",
		"              After that you need neither SSH nor its proxy. Once signed in, "+
			"`qits onboarding tokens",
		"              mint` makes the next token.",
		"           Another register token, when this one is lost or has ended. Run on this "+
			"server; each one makes an admin and lasts 7 days:")
	lines = append(lines, mint...)
	return lines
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

// pipelineMintLines is the mint registerToken makes, for a person on this host.
func pipelineMintLines(idpURL, envName, stateFile string) []string {
	return pipelineClientCurl(envName, stateFile, "-H 'Content-Type: application/json' \\",
		"-d '"+api.RegisterTokenAsk+"' \\", idpURL+"/api/register-tokens")
}

// pipelineDeviceTokenLines is the mint of a DEVICE onboarding token at qits-onboarding. A service
// client has to name the user the token is for by the idp's id, which no page shows, so the first
// command lists the users.
func pipelineDeviceTokenLines(idpURL, onboardingURL, envName, stateFile string) []string {
	lines := pipelineClientCurl(envName, stateFile, idpURL+"/api/user-subjects")
	lines = append(lines, "              Then, with that \"subject\" in place of <subject>:")
	lines = append(lines, pipelineClientCurl(envName, stateFile, "-H 'Content-Type: application/json' \\",
		"-d '{\"kind\":\"DEVICE\",\"label\":\"first\",\"ownerUserId\":\"<subject>\"}' \\",
		onboardingURL+"/api/tokens")...)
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
