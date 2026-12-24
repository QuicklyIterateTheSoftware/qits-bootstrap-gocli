//go:build port_pipeline || pipeline_s1

package phases

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// gitRepositories is EVERY REPOSITORY THIS PLATFORM HAS, created and given its public address in
// one pass. Creating one is a wire call: qits-githost keeps a repository as blobs in its own store,
// so there is no volume to seed and nothing on disk to initialise. The PUT is idempotent — 201
// when this call created it, 200 when one was already there.
//
// THREE ACTS PER REPOSITORY, AND THE ORDER INSIDE THEM IS THE WHOLE DESIGN. MINT a storage id — an
// opaque UUID, model.SeedStorageID — then PUT /git/<id>, then hand the git host's registry the
// pair through its adopt route (POST /githost/api/projects/<projectId>/repositories/adopt), before
// the next repository is touched. Adoption last of the three because the registry pairs a name
// with a bare that has to exist; adoption BEFORE ANY PUSH because a name resolves only through the
// row, and a push to a name that resolves nowhere is a 404 rather than a repository.
//
// THE REGISTRY IS THE GIT HOST'S, NOT qits-projects' (epic qits-3368). It used to be
// qits-projects' alias table, copied to the git host on every change; the deployed qits-projects
// no longer serves the adopt and by-name routes, and the git host serves both.
//
// IT IS THE WHOLE OF WHAT register-repos USED TO BE, AND IT HAPPENS FORTY PHASES EARLIER. That
// phase hung off qits-projects' own deployment, sixth of seventeen, because nothing before it
// could resolve a name — so every push of the boot's first half was id-addressed and carried no
// name onto its event. qits-projects is a seed service since 2026-08-21, so the qits project
// exists before the first push, the git host's registry answers from the start, and Boot.GitURL
// flips here, once, for the rest of the run.
//
// THE ID IS RECORDED AS IT IS MINTED, NOT RE-DERIVED. A UUID has nothing to derive it from, so the
// pairing is written to .qits-bootstrap.env per repository — before the next one is created — and
// read back at recorded-state. A run that lost it would address bares it never made and leave the
// platform's history in the ones it had.
//
// A NAME THAT ALREADY RESOLVES IS NOT CREATED AGAIN, AND THAT IS WHAT MAKES A RERUN WORK AT ALL.
// The deployed git host closes /git/<id> to everything but qits-projects' client
// (qits.githost.storage-client), so this phase's own PUT is 403 there — it runs before that
// deployment on a bootstrap from nothing and against a guarded host on every rerun. Asking the git
// host's registry first — by the project's SLUG, the spelling its by-name route resolves — costs
// nothing when the answer is yes, and the id it answers with is the one this run then uses. A
// repository that is neither registered nor creatable fails here with both facts named, which is
// the honest end of a rerun that added a repository to the model after the cutover.
func (p *pipelinePhases) gitRepositories() engine.Phase {
	b := p.boot
	return engine.Phase{ID: "git-repos",
		Title: "create the platform's repositories and register their names",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			// The seed stack can replace a same-tag githost task after seed-health observed the
			// previous task. Close that rollout race at the point that needs the service: every
			// PUT below is idempotent, but the first one must not be sacrificed to a brief socket
			// gap between Swarm tasks.
			if err := b.AwaitHealth(ctx, pc, model.WireAlias(model.Githost, b.Config.EnvName)+
				" before repository PUTs", b.Githost.Health); err != nil {
				return err
			}
			projectID := b.State.ProjectID
			if strings.TrimSpace(projectID) == "" {
				return errors.New("the " + model.Project + " project has no " +
					"id on this run — qits-project is the phase that reads it, and nothing " +
					"can be registered without one")
			}
			// A run that has the id but never read the slug (restored state, a test) asks under
			// the name the slug always is on a platform this program seeds.
			projectSlug := b.State.ProjectSlug
			if strings.TrimSpace(projectSlug) == "" {
				projectSlug = model.Project
			}
			recorded := platform.NewBootstrapState(filepath.Join(b.State.WrapperDir, platform.BootstrapStateFileName))
			if err := recorded.Read(); err != nil {
				return err
			}
			e, err := b.Estate(ctx)
			if err != nil {
				return err
			}
			created := 0
			adopted := 0
			for _, name := range e.Repos() {
				repo := model.Repo(name)
				known, isKnown := b.State.RepositoryIDs[repo]
				resolved, isResolved := p.resolvedStorageId(ctx, projectSlug, repo)
				if isResolved {
					// The git host already answers for this name, so the bare it points at exists
					// and this run must not ask the storage scheme about it. The id it names wins
					// over anything recorded: the row is what every clone url resolves through.
					if isKnown && known != resolved {
						pc.Warn(repo + " resolves to /git/" + resolved + " and this machine had " +
							"recorded /git/" + known + ". The row wins — every push of this " +
							"run goes to the bare the git host names, and the recorded one " +
							"is left behind holding whatever an earlier run put in it")
					}
					b.State.RepositoryIDs[repo] = resolved
					recorded.PutRepositoryID(repo, resolved)
					if err := recorded.Write(); err != nil {
						return err
					}
					adopted++
					continue
				}
				id := b.StorageID(name)
				recorded.PutRepositoryID(repo, id)
				// WRITTEN BEFORE THE BARE IS MADE, not after the loop: an id this run minted and
				// did not record is a bare nothing can address again.
				if err := recorded.Write(); err != nil {
					return err
				}
				pc.Status("PUT " + b.Githost.StorageURL(id))
				token, err := b.GithostToken(ctx)
				if err != nil {
					return err
				}
				response, err := b.Githost.CreateRepository(ctx, id, token)
				if err != nil {
					return err
				}
				if response.Status == 403 {
					return errors.New("create of " + repo + " at /git/" + id +
						" was refused: the git host serves its storage scheme only to " +
						"its storage client now, and the git host's registry holds no " +
						"repository named " + repo + " under project " + projectSlug +
						". Add it through the platform, or unwrap and bootstrap again.")
				}
				if response.Status != 200 && response.Status != 201 {
					return errors.New("create of " + repo + " answered " + response.Describe())
				}
				if response.Status == 201 {
					created++
				}
				if err := p.register(ctx, pc, projectID, projectSlug, repo, id); err != nil {
					return err
				}
				suffix := ""
				if response.Status == 201 {
					suffix = "  (created)"
				}
				pc.Log("  " + repo + " -> /git/" + id + suffix + ", registered")
			}
			b.State.RepositoriesRegistered = true
			pc.Log("  every push from here on is " + b.Config.GitHostURL() + "/" + projectID + "/<repo>")
			pc.Note(strconv.Itoa(created) + " created, " +
				strconv.Itoa(len(e.Repos())-created-adopted) +
				" already there, " + strconv.Itoa(adopted) + " already registered")
			return nil
		}}
}

// register is WHERE THE PUBLIC CLONE URL OF ONE REPOSITORY COMES INTO EXISTENCE. The pair is what
// it actually is — the storage id the bare lives under, and the name the platform addresses it by
// — and the git host's registry is the only place either fact is authoritative.
//
// NO BACKUP URL IS SENT. A row's url is the forge the repository is BACKED UP to, and the git host
// refuses an absolute one while it holds no wrapper row with a backup url to check it against
// (400 backup-url-refused) — which is exactly the state of a fresh seed. Its own wrapper reconcile
// derives the target later by folding ../<name>.git against the wrapper's origin and says so with
// SYNC_TARGET_UPDATED: the same value this run used to write, from the one party that can check it.
//
// A REFUSAL IS RE-ASKED AS THE QUESTION THAT MATTERS. What this run owes the rest of the train is
// that the name RESOLVES, so that is what is asked, and only an answer of no is a failure. The
// adopt route is idempotent on the storage id, so a rerun costs one request.
//
// THIS RUN STATES NO ARCHETYPE (owner ruling 2026-11-03). A repository's kind is never derived
// from its name's role suffix or its directory again, and this was the last place that derivation
// ran. The registry stores null for an adopted row with no archetype stated, and it is filled in
// later, during the wrapper reconcile, from the repository's own .config/qits/repository.yml — the
// repository's own word on what it is, not this run's guess from where the wrapper happens to put
// it.
func (p *pipelinePhases) register(ctx context.Context, pc engine.PhaseContext, projectID, projectSlug,
	repo, id string) error {
	pc.Status("registering " + repo + " (/git/" + id + ") at the git host")
	answer, err := p.boot.Githost.AdoptRepository(ctx, projectID, id, repo)
	if err != nil {
		return err
	}
	if !answer.OK() {
		if _, resolves := p.resolvedStorageId(ctx, projectSlug, repo); !resolves {
			return errors.New("registering " + repo + " (/git/" + id +
				") at the git host under project " + projectID + " answered " +
				answer.Describe() +
				". Without it /git/" + projectID + "/" + repo + " resolves nowhere, and " +
				"every push this run has left to make is to that address.")
		}
	}
	return nil
}

// resolvedStorageId is WHAT THIS REPOSITORY'S NAME RESOLVES TO, or false. Asked of the git host's
// own registry under the project's slug — the table every public url is resolved through — so a
// value here is proof that the public url serves rather than an inference from a row this run
// wrote.
//
// Every failure answers false — including a service that is not there. A name that cannot be
// resolved is a name this run is about to register anyway.
func (p *pipelinePhases) resolvedStorageId(ctx context.Context, projectSlug, repo string) (string, bool) {
	answer, err := p.boot.Githost.RepositoryByName(ctx, projectSlug, repo)
	if err != nil {
		return "", false
	}
	return pipelineStorageIdIn(answer)
}

// pipelineStorageIdIn is the storage id in a by-name answer — the top-level repositoryId beside the
// repository row — or false when the name resolves to nothing.
//
// Kept pure so the shape of that answer is provable without a platform: it is the one read this
// run makes before deciding not to create a repository, so an answer read wrongly is either a bare
// made twice or a rerun that re-PUTs everything. Java: PipelinePhases.storageIdIn (null for none).
func pipelineStorageIdIn(answer api.Response) (string, bool) {
	if !answer.OK() {
		return "", false
	}
	id := api.Text(api.Parse(answer.Body), "repositoryId")
	if strings.TrimSpace(id) == "" {
		return "", false
	}
	return id, true
}
