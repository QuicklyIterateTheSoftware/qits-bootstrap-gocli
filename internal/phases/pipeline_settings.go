package phases

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// deploymentSettings is WHAT ONLY THIS INSTALLATION KNOWS, INTO THE DEPLOYER'S SETTINGS STORE
// (qits-765).
//
// The deployer takes every deployment's environment from its pd_setting rows and nothing else —
// no extras file, no qits-configuration. So the values no image can ship (the domain, the
// passwords this run generated, the port, the ACME account) are written here, one
// PUT /deployments/api/settings/{application}/{environment}/{key} each, and
// platform.DeploymentSettingsOf is the list.
//
// WHERE IT SITS IS THE WHOLE OF THE ORDERING ARGUMENT. After seed-health and environment, because
// the store is the running seed deployer's and the environment reconcile is what proves it answers
// writes. Before the first seed-deploy-*, because that is the first deployment the deployer makes:
// qits-githost and qits-projects are seed-deployed with their rows, and the edge — last of the
// seed deploys — needs its TLS and ACME rows or its cutover takes the certificate away. The
// deployer's own rows are read at its self-update, last of the train. The seed deployer itself
// never reads them: it was started from the stack file, before any store existed.
//
// RERUN-SAFE BECAUSE A PUT IS AN UPSERT: the same row written again changes nothing.
// NO VALUE IS PRINTED — each line names the place and the key alone.
func (p *pipelinePhases) deploymentSettings() engine.Phase {
	return engine.Phase{ID: "deployment-settings",
		Title: "write this installation's settings into qits-deployments",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			env := b.Config.EnvName
			domain, err := b.Config.RequiredDomain()
			if err != nil {
				return err
			}
			mode, err := config.AcmeModeOf(b.Config)
			if err != nil {
				return err
			}
			// Made on the first run and kept: see platform.BootstrapReleaseSealingKey.
			recorded := platform.NewBootstrapState(filepath.Join(b.State.WrapperDir,
				platform.BootstrapStateFileName))
			if err := recorded.Read(); err != nil {
				return err
			}
			sealingKey, origin, err := p.releaseSealingKey(ctx, recorded)
			if err != nil {
				return err
			}
			pc.Log("  release sealing key: " + origin)
			publicIP, err := config.PublicIP(b.Config)
			if err != nil {
				return err
			}
			extraSans, err := config.ExtraSans(b.Config, domain)
			if err != nil {
				return err
			}
			names, err := b.SourceNames(ctx)
			if err != nil {
				return err
			}
			settings, err := platform.DeploymentSettingsOf(platform.DeploymentInputs{
				EnvName: env, Domain: domain, Port: b.Config.Port,
				AcmeEnabled: mode != config.AcmeOff, AcmeMode: mode.Word(),
				AcmeEmail:    config.AcmeEmail(b.Config, domain),
				HetznerToken: strings.TrimSpace(b.Config.DNSHetznerToken),
				NodeAddress:  publicIP, ExtraSans: extraSans,
				PostgresPassword: b.State.PgSuperuserPassword, PushToken: b.Config.PushToken,
				ReleaseSealingKey: sealingKey, SourceNames: names})
			if err != nil {
				return err
			}
			for _, setting := range settings {
				pc.Status("writing " + setting.String() + " in " + env)
				answer, err := b.Pd.PutSetting(ctx, setting.Application, env, setting.Key,
					setting.Value, setting.Secret)
				if err != nil {
					return err
				}
				if !answer.OK() {
					// The status alone: the answer to a write echoes the row, and a plain row's
					// value is in it.
					return fmt.Errorf("the deployer refused the setting %s in %s: HTTP %d",
						setting.String(), env, answer.Status)
				}
				pc.Log("  " + setting.String())
			}
			if err := p.holdBack(ctx, pc, env, pipelineBumps); err != nil {
				return err
			}
			if err := p.holdBack(ctx, pc, env, pipelineCleanup); err != nil {
				return err
			}
			pc.Note(fmt.Sprintf("%d settings", len(settings)))
			return nil
		}}
}

// releaseSealingKey is the key qits-release seals its signing key with, and where it came from:
// recorded, else read back from the deployer's settings, else made. The middle one is a run that
// lost its state file (qits-5130): a new key over the deployer's would leave the sealed one
// unreadable. For the same reason a read that fails is an error. The key is recorded before it is
// used, whichever way it came.
func (p *pipelinePhases) releaseSealingKey(ctx context.Context, recorded *platform.BootstrapState) (key, origin string, err error) {
	b := p.boot
	origin = "kept"
	if _, kept := recorded.Value(platform.BootstrapReleaseSealingKey); !kept {
		origin = "made, and recorded in " + platform.BootstrapStateFileName
		var held string
		var found bool
		if err := b.askPostgres(ctx, SeedDeploymentsDatabase, func(deployments platform.PgSession) (err error) {
			held, found, err = platform.PgReleaseSealingKey(ctx, deployments, b.Config.EnvName)
			return err
		}); err != nil {
			return "", "", fmt.Errorf("the release sealing key is not recorded, and reading it back from "+
				"the deployer's settings failed: %w. No new key was made, because it would replace the one "+
				"qits-release may already use. Rerun once this read works", err)
		}
		if found {
			origin = "read back from the deployer's settings, and recorded in " + platform.BootstrapStateFileName
			recorded.Put(platform.BootstrapReleaseSealingKey, held)
			if err := recorded.Write(); err != nil {
				return "", "", err
			}
		}
	}
	key, err = recorded.ReleaseSealingKey(rand.Reader)
	return key, origin, err
}

// PipelineBumpQuietHours is qits-maintenance's setting for the hours in which it opens no bump
// request by itself.
const PipelineBumpQuietHours = "QITS_MAINTENANCE_BUMP_DISPATCH_QUIET_HOURS"

// PipelineBumpsHeld is the whole day, in the two halves the setting can say.
const PipelineBumpsHeld = "00:00-12:00,12:00-00:00"

// PipelineBumpsOpen is no quiet hours: the deployer takes no empty value, and qits-maintenance
// trims this one.
const PipelineBumpsOpen = " "

// PipelineCleanupEnabled is NO CLEAN-UP OF qits-orchestrator WHILE THE TRAIN RUNS (qits-4849),
// neither the nightly one nor the one after a deployment: this one switch is asked by both. The
// clean-up keeps what qits-deployments, qits-maintenance, qits-projects and qits-workspaces name as
// in use, and deletes nothing where one of them does not answer. But a version that the bootstrap
// put into the store, and that a repository still to be released will build from, is named by
// qits-maintenance alone, from the manifests it has scanned by then. That this covers every one of
// them is not proven, and the store itself only keeps a version for its first six hours, and the
// newest two of each package.
const PipelineCleanupEnabled = "QITS_ORCHESTRATOR_GC_ENABLED"

// PipelineCleanupHeld is off, in the spelling Go reads and no person writes, so a person's own
// "false" is not ours.
const PipelineCleanupHeld = "F"

// PipelineCleanupOpen is on again.
const PipelineCleanupOpen = "T"

// pipelineHeldBack is something a service does by itself and must not do while the train runs.
// Java: PipelinePhases.HeldBack.
type pipelineHeldBack struct {
	// Model is the application, by its model name.
	Model string
	Key   string
	// Held is the setting's value while the train runs.
	Held string
	// Open is its value once the train is through, until the row goes.
	Open string
	// Stands is what the service does not do while it is held, after its name.
	Stands string
}

// wrote is whether the row is this program's: a held one, or one a stopped run left open.
func (h pipelineHeldBack) wrote(value string) bool {
	return value == h.Held || strings.TrimSpace(value) == strings.TrimSpace(h.Open)
}

var pipelineBumps = pipelineHeldBack{Model: model.Maintenance, Key: PipelineBumpQuietHours,
	Held: PipelineBumpsHeld, Open: PipelineBumpsOpen, Stands: "opens no bump request by itself"}

var pipelineCleanup = pipelineHeldBack{Model: model.Orchestrator, Key: PipelineCleanupEnabled,
	Held: PipelineCleanupHeld, Open: PipelineCleanupOpen, Stands: "starts no clean-up"}

// holdBack is NO BUMP REQUEST OF ITS OWN WHILE THE TRAIN RUNS (qits-4838): one takes the release
// memory a request of the train needs, and holds later ones back. Quiet hours and no other switch,
// because qits-maintenance still joins an owed bump to an open request in them, and the train's
// consumers need that. PipelineCleanupEnabled says why the clean-up is held too.
//
// A setting reaches a service with its next deployment, so this is written before the service is
// deployed at all. One that is deployed keeps what it has: on a rerun of a whole platform there is
// no train to protect, and on a rerun of a stopped one the row is there already. startAgain ends
// it.
func (p *pipelinePhases) holdBack(ctx context.Context, pc engine.PhaseContext, env string,
	what pipelineHeldBack) error {
	b := p.boot
	application := model.Application(what.Model)
	if platform.NewPrivateEdgeResolvers(b.Runner).VIP(ctx, application).Address != "" {
		return nil
	}
	_, present, err := b.Pd.Setting(ctx, application, env, what.Key)
	if err != nil {
		return err
	}
	if present {
		return nil
	}
	if err := p.putHeldBack(ctx, application, env, what, what.Held); err != nil {
		return err
	}
	pc.Log("  " + application + " " + what.Stands + " until the train is through")
	return nil
}

func (p *pipelinePhases) putHeldBack(ctx context.Context, application, env string,
	what pipelineHeldBack, value string) error {
	answer, err := p.boot.Pd.PutSetting(ctx, application, env, what.Key, value, false)
	if err != nil {
		return err
	}
	if !answer.OK() {
		return fmt.Errorf("the deployer refused the setting %s %s in %s: HTTP %d",
			application, what.Key, env, answer.Status)
	}
	return nil
}

// bumpsOn is THE BUMPS THE TRAIN HELD BACK BEGIN (qits-4838): startAgain.
func (p *pipelinePhases) bumpsOn() engine.Phase {
	return engine.Phase{ID: "bumps-on", Title: "let qits-maintenance open bump requests again",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			return p.startAgain(ctx, pc, pipelineBumps, "bump requests start by themselves from now on")
		}}
}

// cleanupOn is THE CLEAN-UP THE TRAIN HELD BACK BEGINS (qits-4849): startAgain.
func (p *pipelinePhases) cleanupOn() engine.Phase {
	return engine.Phase{ID: "cleanup-on", Title: "let qits-orchestrator clean up again",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			return p.startAgain(ctx, pc, pipelineCleanup, "the clean-up runs by itself from now on")
		}}
}

// startAgain opens the setting holdBack wrote, and the service is deployed again at the version it
// runs, which is what brings the setting into effect. The row goes last. So a run that stops
// anywhere in here leaves it, and the next one does the whole of it again. A person's own value is
// left alone.
//
// A FAILURE HERE ONLY WARNS: the platform is up, and the summary after this phase holds the way to
// the first login.
func (p *pipelinePhases) startAgain(ctx context.Context, pc engine.PhaseContext, what pipelineHeldBack,
	note string) error {
	b := p.boot
	env := b.Config.EnvName
	application := model.Application(what.Model)
	value, present, err := b.Pd.Setting(ctx, application, env, what.Key)
	if err != nil {
		return err
	}
	if !present {
		return engine.Skip("nothing holds it back")
	}
	if !what.wrote(value) {
		return engine.Skip(what.Key + " is this installation's own: " + value)
	}
	live, ok, err := b.Pd.ActiveDeployment(ctx, b.Config.EnvName, application)
	// The Java's catch (IllegalStateException): an unread listing, or no bearer to read it with.
	if api.IllegalState(err) {
		pc.Warn(err.Error() + ", so " + application + " still " + what.Stands + ". Rerun to try again")
		return nil
	}
	if err != nil {
		return err
	}
	if !ok {
		pc.Warn(application + " is not live, so it still " + what.Stands + ". Rerun once it is")
		return nil
	}
	version := api.Text(live, "version")
	if err := p.putHeldBack(ctx, application, env, what, what.Open); err != nil {
		return err
	}
	answer, handed, err := p.handOver(ctx, b.StorageID(what.Model), model.Repo(what.Model), application,
		version)
	if api.IllegalState(err) {
		pc.Warn(err.Error() + ", so " + application + " still " + what.Stands + ". Rerun to try again")
		return nil
	}
	if err != nil {
		return err
	}
	if !answer.OK() {
		pc.Warn("the deployer refused " + application + " " + version + " at its manual door: " +
			answer.Describe() + ". It still " + what.Stands + ". Rerun to try again")
		return nil
	}
	landed, err := p.awaitDeployment(ctx, pc, handed,
		deploymentBaseline{id: api.Text(live, "id"), held: true})
	var refused *deploymentRefused
	if errors.As(err, &refused) {
		// The setting is open already, so any later deployment brings it into effect.
		pc.Warn(refused.what() + "\nSo " + application + " still " + what.Stands +
			", until its next release is deployed")
		return nil
	}
	if err != nil {
		return err
	}
	if !landed {
		pc.Warn(application + " " + version + " was not deployed again, so it still " +
			what.Stands + ". Rerun to try again")
		return nil
	}
	gone, err := b.Pd.DeleteSetting(ctx, application, env, what.Key)
	if err != nil {
		return err
	}
	if !gone.OK() && gone.Status != 404 {
		pc.Warn(fmt.Sprintf("the deployer kept the setting %s %s: HTTP %d. It is open, so nothing "+
			"is held back", application, what.Key, gone.Status))
	}
	pc.Note(note)
	return nil
}
