package phases

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// PipelineCertificateOrders is the orders asked for by one certificate-ready, each by a restart.
// Let's Encrypt allows five failed validations of a name in an hour, and the service starts one or
// two itself.
const PipelineCertificateOrders = 2

// PipelineCertificateIdle: the service orders 30 s after its start; longer than this without one,
// it has none to make.
const PipelineCertificateIdle = 3 * time.Minute

// PipelineCertificateLease is how long qits-certificates' order lease holds: an older order with
// no end was killed.
const PipelineCertificateLease = 30 * time.Minute

// pipelineCertificateLogLines is far enough back for the last order between the lines of a service
// that waited for one.
const pipelineCertificateLogLines = 2000

// certificateReady is THE LET'S ENCRYPT CERTIFICATE IS HELD BEFORE THE DEPLOYER STARTS ANYTHING
// (qits-4836).
//
// qits-certificates serves a temporary certificate of the platform CA until its order is through,
// and registry-ready accepts that one. Nothing after this phase does: the deployer reads the
// certificate over TLS and trusts public roots only, and so do the services it deploys, the runner
// and the node mirror. And the order has to be through before
// seed-deploy-certificates-goservice: the deployed service sends its Hetzner calls through
// qits-egress, which the train deploys much later. It finds this certificate on its volume and
// orders nothing.
//
// A CERTIFICATE FROM AN EARLIER RUN PASSES AT ONCE. The service orders by itself 30 s after its
// start and then every 12 h, and has no door to order again. So after a failed order this restarts
// it, PipelineCertificateOrders times at most and never while an order runs. A failure another
// order cannot mend fails the phase at once. One from before this phase gets its new order all the
// same: the reason may be mended, and a rerun is how one says so.
func (p *pipelinePhases) certificateReady() engine.Phase {
	return engine.Phase{ID: "certificate-ready",
		Title: "wait until qits-certificates holds the Let's Encrypt certificate",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			domain, err := b.Config.RequiredDomain()
			if err != nil {
				return err
			}
			mode, err := config.AcmeModeOf(b.Config)
			if err != nil {
				return err
			}
			if refusal := config.AcmeEdgeRunnerRefusal(mode); refusal != "" {
				return errors.New(refusal)
			}
			// The names every order starts from. Not QITS_ACME_EXTRA_SANS: a deployed service hears
			// of a new one at its next deployment, and no seed deploy needs it.
			names := []string{domain, "*." + domain, "*." + model.Project + "." + domain}
			begun := time.Now()
			since := time.Unix(0, 0)
			asked := 0
			held, err := engine.Await(ctx, pc, "the Let's Encrypt certificate for "+domain,
				b.Config.EdgeReadyTimeout, b.Config.PollInterval,
				func(ctx context.Context) (engine.Poll[api.Node], error) {
					answer, err := b.Certificates.PublicCertificateStatus(ctx)
					if err != nil {
						return engine.Poll[api.Node]{}, err
					}
					if !answer.OK() {
						return engine.PollPending[api.Node]("qits-certificates: " + answer.Describe()), nil
					}
					status := api.Parse(answer.Body)
					lacking, err := pipelineCertificateLacks(status, names, time.Now())
					if err != nil {
						return engine.Poll[api.Node]{}, err
					}
					if lacking == "" {
						return engine.PollDone(status, "held"), nil
					}
					service := p.certificatesService(ctx)
					last, found := certificateOrdersLast(
						b.Docker.ServiceLogsTail(ctx, service, pipelineCertificateLogLines), since)
					failed := found && last.kind == certificateOrderFailed
					if failed && (asked == PipelineCertificateOrders ||
						last.isFinal() && last.at.After(begun)) {
						return engine.Poll[api.Node]{}, errors.New(pipelineCertificateOrderFailed(last.text, domain))
					}
					// Nothing in the log counts from when this began to look, or last asked.
					from := since
					if found {
						from = last.at
					} else if asked == 0 {
						from = begun
					}
					window := PipelineCertificateLease
					if !found {
						window = PipelineCertificateIdle
					}
					over := failed || from.Add(window).Before(time.Now())
					seen := lacking + "; "
					if found {
						seen += last.text
					} else {
						seen += "no order yet"
					}
					if over && asked < PipelineCertificateOrders {
						asked++
						pc.Log(fmt.Sprintf("  %s — restarting %s for a new order (%d of %d)", seen,
							service, asked, PipelineCertificateOrders))
						since = time.Now()
						if err := Must(b.Docker.ServiceRestart(ctx, service, 2*time.Minute, pc.Log),
							"restarting "+service+" failed"); err != nil {
							return engine.Poll[api.Node]{}, err
						}
					}
					return engine.PollPending[api.Node](seen), nil
				})
			var gaveUp *engine.TimeoutError
			if errors.As(err, &gaveUp) {
				return errors.New(gaveUp.Error() + "\nNothing is deployed " +
					"before it is held. `docker service logs " + p.certificatesService(ctx) +
					"` says what became of the order; rerun once it can pass.")
			}
			if err != nil {
				return err
			}
			pc.Log("  held: " + api.Text(held, "serial") + " for " + strings.Join(names, ", ") +
				", until " + api.Text(held, "notAfter"))
			pc.Note("held until " + api.Text(held, "notAfter"))
			return nil
		}}
}

// pipelineCertificateLacks is what the certificate served lacks for the deploys to start, or "".
// The error is a notAfter that is no instant (Java: Instant.parse's exception, which ended the
// wait).
func pipelineCertificateLacks(status api.Node, names []string, now time.Time) (string, error) {
	if status.Path("temporary").AsBool(false) || strings.TrimSpace(api.Text(status, "serial")) == "" {
		return "no Let's Encrypt certificate is held yet", nil
	}
	if status.Path("staging").AsBool(false) {
		return "only a staging certificate is held", nil
	}
	var covered []string
	for _, name := range status.Path("names").Elements() {
		covered = append(covered, name.AsText())
	}
	var missing []string
	for _, name := range names {
		if !slices.Contains(covered, name) {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return "the certificate held does not name " + strings.Join(missing, ", "), nil
	}
	// A day: the run is over by then, and the service renews 30 days ahead.
	until := api.Text(status, "notAfter")
	end, err := time.Parse(time.RFC3339Nano, until)
	if err != nil {
		return "", fmt.Errorf("the certificate's notAfter %q is no instant: %w", until, err)
	}
	if end.After(now.Add(24 * time.Hour)) {
		return "", nil
	}
	return "the certificate held ends at " + until, nil
}

// pipelineCertificateOrderFailed is what the service said, and what a person can do about it.
func pipelineCertificateOrderFailed(said, domain string) string {
	var advice string
	switch {
	case strings.Contains(said, "rateLimited"):
		advice = "Let's Encrypt refuses more orders for " + domain + " until the time it names: " +
			"rerun after that, not before."
	case strings.Contains(said, "hetzner dns"):
		advice = "The challenge records are written with " +
			"QITS_DNS_HETZNER_TOKEN: it has to be a token of the project that holds " +
			"the zone " + domain + ", with write access. Correct it, then rerun."
	default:
		advice = "The challenges are DNS records in " + domain + ", so its nameservers have to be " +
			"the zone's at Hetzner. Rerun once they answer."
	}
	return "qits-certificates' order for the Let's Encrypt certificate failed: " + said + "\n" + advice
}

// certificatesService is the seed's service until its seed deploy, the deployer's from then on.
func (p *pipelinePhases) certificatesService(ctx context.Context) string {
	alias := model.WireAlias(model.Certificates, p.boot.Config.EnvName)
	if slices.Contains(p.boot.Docker.ServiceNames(ctx), alias) {
		return alias
	}
	return platform.DockerStackService(platform.DockerStack, alias)
}
