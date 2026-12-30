package phases

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
)

// dnsRecords is THE REGISTRY'S RECORD IS IN THE ZONE BEFORE ANYTHING LOOKS THE NAME UP (qits-2293).
//
// registry-ready dials registry.qits.<domain> through the host's resolver. A lookup made before the
// record exists caches NXDOMAIN for the zone's negative TTL — an hour on wohlben.eu — and a record
// arriving a minute later still stalls the boot. So this asks the ZONE, never a resolver: the
// Hetzner API with this run's token, every page of the RRSets labelled qits-exposure=public, until
// the registry host's A record holds QITS_PUBLIC_IP. Bounded by QITS_EDGE_READY_TIMEOUT, because it is
// the first half of the same wait.
//
// THIS RUN WRITES THE RECORD ITSELF (qits-3273). The seed edge wrote them until qits-3256's D3
// took the record writer out of the edge; qits-dns, the zone's writer since, starts only at its
// seed deploy, long after the first push. So it is created here first when it is
// missing (pipelineRecordsToCreate), in qits-dns's shape, and the registry's seed deploy gives it the
// private address (seedRecord). There is no node.<domain> any more (qits-5772); an unfinished bootstrap
// of before left the name as a CNAME to it, which will do. A record that exists
// is never changed: a refused write (409 for a name that exists unlabelled) or a record with
// another value is left as it is, and the wait names it.
//
// ONCE THE DEPLOYED REGISTRY RUNS, THE NAME IS NOT THIS PHASE'S (qits-4839): it has the registry's
// private address, and this would wait for the public one for ever.
//
// No phase before this one dials a name in the zone: everything up to here dials wire aliases on
// qits-net and qits-private, and a docker tag under the registry host is a local name, not a dial.
func (p *pipelinePhases) dnsRecords() engine.Phase {
	return engine.Phase{ID: "dns-records",
		Title: "write registry.qits.<domain> and wait for it",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			domain, err := b.Config.RequiredDomain()
			if err != nil {
				return err
			}
			registry := api.EdgeHost(RegistryLabel, domain)
			if b.RegistryCertificateProven() {
				return engine.Skip(registry + " is already proven")
			}
			if p.registryDeployed(ctx) {
				return engine.Skip("the deployed registry runs, and " + registry + " has its private address")
			}
			address, err := config.PublicIP(b.Config)
			if err != nil {
				return err
			}
			token := strings.TrimSpace(b.Config.DNSHetznerToken)
			if token == "" {
				return errors.New("QITS_DNS_HETZNER_TOKEN is unset, so this run " +
					"cannot write " + registry + " into the zone. Set it to " +
					"the Hetzner Cloud token for " + domain + " and rerun.")
			}
			zone := api.NewHetznerZone(b.HTTP, api.HetznerAPI, token, domain)
			before := zone.Labelled(ctx, api.Public)
			if before.OK() {
				for _, wanted := range pipelineRecordsToCreate(before, domain, address) {
					what := wanted.Name + " " + wanted.Type + " " + strings.Join(wanted.Values, ", ")
					created := zone.Create(ctx, wanted.Name, wanted.Type, wanted.Values, api.Public)
					// A refusal is logged, not thrown: the wait below names what the zone holds,
					// which says more than Hetzner's answer to one write.
					if created.OK() {
						pc.Log("  wrote " + what + " (TTL " + strconv.Itoa(api.HetznerTTL) + ")")
					} else {
						pc.Log("  writing " + what + " answered " + created.Describe() +
							" — left as it is")
					}
				}
			}
			pc.Log("  asking the Hetzner zone, not a resolver, for " + registry + " A " + address)
			_, err = engine.Await(ctx, pc, registry+" in the zone of "+domain, b.Config.EdgeReadyTimeout,
				b.Config.PollInterval, func(ctx context.Context) (engine.Poll[string], error) {
					missing := pipelineRecordsMissing(zone.Labelled(ctx, api.Public), domain, address)
					if len(missing) == 0 {
						return engine.PollDone("listed", "listed"), nil
					}
					return engine.PollPending[string](strings.Join(missing, "; ")), nil
				})
			var gaveUp *engine.TimeoutError
			if errors.As(err, &gaveUp) {
				return errors.New(gaveUp.Error() + "\nThis run creates a " +
					"missing record and changes none that exists. A record named above with " +
					"another value is someone else's: correct it in the zone, then rerun.")
			}
			if err != nil {
				return err
			}
			pc.Note(pipelineRelativeName(registry, domain) + " listed")
			return nil
		}}
}
