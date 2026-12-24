package phases

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// --- secrets, compose, credentials --------------------------------------------------------------

// idpBootstrapClient is THE ONE CREDENTIAL THIS PROGRAM STILL RESOLVES FOR ITSELF.
//
// It used to resolve one per platform client and write them all into the seed stack. It does not:
// a secret in a generated file is a second copy of a credential the idp already holds, and the two
// drift the first time either side is edited. Every other client is CREATED against the running
// idp by idpClients and its secret recorded in qits-deployments' pd_resource registry, which is
// the authority for an application credential anyway.
//
// THIS ONE CANNOT BE, BECAUSE IT IS THE CREDENTIAL THE CREATING IS DONE WITH. The idp seeds its
// first database service client from QITS_IDP_SEED_CLIENT_ID / _SECRET at its first start, so the
// bootstrap's pair has to exist BEFORE the idp does — which is why this phase is above seed-idp
// rather than beside the clients it makes.
//
// Precedence unchanged in spirit: an explicit override, else what a previous run recorded, else a
// fresh random. The recorded arm is what makes a rerun keep working — the idp's seed is
// once-per-installation (an idp_seed marker row, not the variables), so a boot that generated a
// new secret would present one the standing idp never accepted. So the random is made only when the
// idp has not seeded yet; otherwise the secret was lost, and the phase stops and says the ways out
// (qits-5130).
//
// The ORIGIN reaches the screen. The value never does.
func (s *seedPhases) idpBootstrapClient() engine.Phase {
	return engine.Phase{ID: "idp-bootstrap-client", Title: "resolve the bootstrap's idp client and record the run state",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := s.boot
			client := model.BootstrapClientID(b.Config.EnvName)
			state := platform.NewBootstrapState(filepath.Join(b.State.WrapperDir, platform.BootstrapStateFileName))
			if err := state.Read(); err != nil {
				return err
			}
			var origin, value string
			if given, ok := b.Config.Lookup(platform.BootstrapSecretProperty(b.Config.EnvName)); ok {
				value, origin = given, "given"
			} else if kept, ok := state.BootstrapSecret(client); ok {
				value, origin = kept, "kept"
			} else {
				if err := s.refuseSeededIdp(ctx, state.File()); err != nil {
					return err
				}
				generated, err := seedRandomSecret()
				if err != nil {
					return err
				}
				value, origin = generated, "generated"
			}
			b.State.BootstrapClientID = client
			b.State.BootstrapSecret = value
			pc.Log(fmt.Sprintf("  %-24s %s", client, origin))
			if err := state.WriteSecret(client, value); err != nil {
				return err
			}
			pc.Log("  recorded in " + state.File())
			pc.Note(origin)
			return nil
		}}
}

// refuseSeededIdp is the error of a run that would make a new secret for an idp that has its client
// already, nil when the idp never started here.
func (s *seedPhases) refuseSeededIdp(ctx context.Context, stateFile string) error {
	b := s.boot
	client := model.BootstrapClientID(b.Config.EnvName)
	seeded := false
	if err := b.askPostgres(ctx, SeedIdpDatabase, func(idp platform.PgSession) (err error) {
		seeded, err = platform.PgIdpSeeded(ctx, idp)
		return err
	}); err != nil {
		return fmt.Errorf("no secret of %s is recorded or given, and whether the idp has that client "+
			"already could not be read: %w. No secret was made. Rerun once postgres answers", client, err)
	}
	if !seeded {
		return nil
	}
	return errors.New("the idp has the client " + client + " already, and its secret is neither in " +
		stateFile + " nor given (" + platform.BootstrapSecretVariable(b.Config.EnvName) + "). The idp " +
		"does not accept a new one, so none was made. " + platform.LostStateWaysOut(stateFile,
		b.Config.EnvName, model.DataVolume(model.PrivatePostgres)))
}

// idpClients is THE SEED SERVICES' IDP CLIENTS, created against the idp that is already running.
//
// Five applications (model.SeedIdpClientApps) and one act each: find a working secret, or make
// one. Everything else on this platform declares an idp:client resource and is handed its triple
// by qits-deployments at deploy time; these five are up before there is a deployer to hand them
// anything, so the bootstrap stands in — and it stands in by writing the SAME registry row the
// deployer would, so the deployer inherits the credential rather than rotating it out from under a
// running service on its first sweep.
//
// THE ORDER OF THE THREE ARMS IS WHAT MAKES A RERUN SAFE.
//   - RECORDED AND IT STILL WORKS — the registry row is the authority, and a token minted with it
//     is the only proof that it is current. The probe is not ceremony: the idp stores a HASH, so a
//     row that has gone stale looks exactly like one that has not.
//   - CREATE — a first boot, where the idp knows nothing about this client.
//   - 409, THEN ROTATE — the client is there and its secret is unrecoverable. Rotating is the only
//     way back to a usable pair, which is why a conflict is a step in this phase and never a
//     failure of it.
//
// A REGISTRY THAT IS NOT THERE YET DOES NOT STOP THE BOOT. On a cold machine qits-deployments'
// Flyway has not run, so platform.PgRecordIdpClient has no table to write to. The secret is still
// good for this run — the seed containers are started with what this phase resolved — and the next
// run finds no row, creates, meets the 409 and rotates. The log says so rather than leaving a
// person to work it out.
//
// THREE SPELLINGS OF ONE IDENTITY, AND ONLY ONE OF THEM FOLLOWS THE PLANE. The registry row is
// keyed by the APPLICATION and the TIER — the tier for every application, platform services
// included, because that is what qits-deployments keys a pd_resource row by and what its
// ResourceProvisioning refuses a deployment for lacking. The CLIENT ID in that row is the WIRE
// ALIAS, which is bare for a platform service and qualified for an environment one. Writing the
// tier into the alias, or the plane into the key, is a row the deployer cannot find and a second
// credential rotated over a running container.
//
// One aligned line per client, with the client id and the outcome. No secret reaches the screen,
// the run log or .qits-bootstrap.env.
func (s *seedPhases) idpClients() engine.Phase {
	return engine.Phase{ID: "idp-clients", Title: "create the seed services' idp clients",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := s.boot
			env := b.Config.EnvName
			clients := api.NewServiceClientsAPI(b.HTTP, b.Config.IdpDialURL(),
				b.State.BootstrapClientID, b.State.BootstrapSecret)
			// The registry, read ONCE: one connection for five questions, and every row is
			// answered from the same snapshot.
			registryURL := s.deploymentsRegistryURL()
			recorded := platform.PgRecordedIdpClients(ctx, registryURL, "postgres", b.State.PgSuperuserPassword, env)
			plural := "s"
			if len(recorded) == 1 {
				plural = ""
			}
			pc.Log("  " + strconv.Itoa(len(recorded)) + " idp client" + plural + " already in the deployer's registry")
			registryWrote := true
			for _, app := range model.SeedIdpClientApps {
				clientID := model.WireAlias(app, env)
				application := model.Application(app)
				row, found := recorded[application]
				var secret, outcome string
				if found && clientID == row.ClientID && s.probes(ctx, clientID, row.Secret) {
					secret = row.Secret
					outcome = "reused"
				} else {
					made := clients.Create(ctx, clientID)
					outcome = "created"
					if made.Conflict {
						// The row is there and its secret is a hash. Rotating is the repair, and the
						// only one: nothing anywhere can read the old value back.
						made = clients.Rotate(ctx, clientID)
						outcome = "rotated"
					}
					if !made.OK {
						return errors.New("the idp issued no secret for " + clientID + ": " + made.Detail)
					}
					secret = made.Secret
					// Recorded the moment it arrives, before anything else can fail: a secret this
					// run holds and never wrote down is a credential nobody can recover.
					// THE TIER, for every one of the five. A registry row's key is the
					// environment's name and there is always one: a platform service is deployed
					// into the designated environment like anything else since qits-deployments'
					// V8 rekey, and its ResourceProvisioning REFUSES a deployment that names no
					// environment. What IS plane-dependent is the client id above, which
					// model.WireAlias already answers.
					wrote, err := platform.PgRecordIdpClient(ctx, registryURL, "postgres",
						b.State.PgSuperuserPassword, application, env, clientID, secret)
					if err != nil {
						return err
					}
					if !wrote {
						registryWrote = false
					}
				}
				b.State.ServiceClientSecrets[application] = secret
				pc.Log(fmt.Sprintf("  %-28s %s", clientID, outcome))
			}
			if !registryWrote {
				pc.Log("  qits-deployments' pd_resource registry does not exist yet — its Flyway " +
					"has not run on this machine, so nothing was recorded. The seed starts " +
					"with what this phase resolved, and the next run finds no row, creates, " +
					"meets the 409 and rotates into a fresh one.")
			}
			pc.Note(strconv.Itoa(len(model.SeedIdpClientApps)) + " clients")
			return nil
		}}
}

// probes is whether a recorded secret is still the one the idp accepts. The service stores a
// hash, so there is no cheaper question than asking for a token — GET /service-clients/<id> says
// only that a row exists, which a stale secret says too.
//
// A refusal is an ANSWER: api.IdpAPI.Token errs on one, and here that means "rotate", not "stop".
func (s *seedPhases) probes(ctx context.Context, clientID, secret string) bool {
	token, err := s.boot.Idp.Token(ctx, clientID, secret, PlatformAudience)
	return err == nil && strings.TrimSpace(token) != ""
}

// deploymentsRegistryURL is the deployer's own database on the seed postgres, as an admin url. The
// same server seed-postgres started and the same superuser credential it resolved — this phase
// invents no second source for either, because two sources are two clusters the day one moves.
// Java: deploymentsRegistryUrl.
func (s *seedPhases) deploymentsRegistryURL() string {
	return s.boot.postgresURL(SeedDeploymentsDatabase)
}
