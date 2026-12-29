package phases

// --- the train: one qits-release request per repository (qits-4061) --------------------------

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// PipelineBootstrapFile is the file the bootstrap commit adds at a repository's root.
const PipelineBootstrapFile = "BOOTSTRAP.md"

// PipelineStopStates are the states a request does not leave without a person (or a later push).
var PipelineStopStates = map[string]bool{"REJECTED": true, "CONFLICTED": true,
	"SOURCE_MISSING": true, "WITHDRAWN": true, "OBSOLETE": true, "FAILED": true}

// PipelineShortSlugWait is how long an open waits for the git host to give a repository its short
// slug.
const PipelineShortSlugWait = 10 * time.Minute

// pipelineBootstrapBranch is the branch a train request releases, named after main's commit so a
// rerun finds it.
func pipelineBootstrapBranch(mainSha string) string {
	return "bootstrap/" + mainSha
}

// pipelineBootstrapNote is what PipelineBootstrapFile says.
func pipelineBootstrapNote(mainSha string) string {
	return "The bootstrap released this repository's main (" + mainSha +
		") through qits-release.\n"
}

// pipelineBootstrapMessage is the message of the bootstrap commit, after platform.GitCommitSubject.
func pipelineBootstrapMessage(mainSha string) string {
	return "the bootstrap releases main at " + mainSha + "\n"
}

// release is ONE REPOSITORY RELEASED THROUGH qits-release (qits-4061), the way every other release
// on the platform is made: a release request for a branch, built, tagged, deployed when the
// repository deploys, and merged to main.
//  1. main is pushed;
//  2. a branch bootstrap/<main sha> is pushed. It holds one commit on main that adds
//     PipelineBootstrapFile and nothing else, so the request has a change to release. The commit is
//     the same on every run (platform.Git.CommitAddingFile);
//  3. for a consumer, the phase waits until qits-maintenance knows what its producers released
//     earlier in this train (awaitMaintenance);
//  4. the request is opened for that branch, and the phase waits for FINALIZED.
//
// A request that needs a person stops the boot with the request's own words and with the commands
// to look into it (requestHelp). A rerun finds its request again: a FINALIZED one is passed by, one
// that is released and not finished is taken up, and an open one is joined. One that had already
// failed is rerun once (rerunFailed).
func (p *pipelinePhases) release(name string) engine.Phase {
	return p.releaseRequest("release-", name, "")
}

// deploy is release for a deployable: the same request, which also deploys it.
//
// application is what its deployments.yml declares — estate.Estate.Application.
func (p *pipelinePhases) deploy(name, application string) engine.Phase {
	return p.releaseRequest("deploy-", name, application)
}

// releaseRequest is the phase of both. application is what the release deploys, or "" for a
// repository that deploys nothing.
func (p *pipelinePhases) releaseRequest(idPrefix, name, application string) engine.Phase {
	b := p.boot
	repo := model.Repo(name)
	deploys := application != ""
	title := repo + ": release request through qits-release"
	if deploys {
		title += ", deployed when FINALIZED"
	}
	return engine.Phase{ID: idPrefix + name, Title: title, Action: func(ctx context.Context, pc engine.PhaseContext) error {
		src := b.State.RepoDir(name)
		repoID := b.StorageID(name)
		mainSha := b.Git.CommitOf(ctx, src, "main")
		if strings.TrimSpace(mainSha) == "" {
			return errors.New(repo + " has no main branch to release")
		}
		branch := pipelineBootstrapBranch(mainSha)
		// A rerun: the request of this branch may be released already. Asked before any push,
		// because qits-release merged it into main and this checkout's main is now behind.
		released, isReleased, err := p.releasedRequest(ctx, repoID, branch)
		if err != nil {
			return err
		}
		if isReleased && api.Text(released, "state") == "FINALIZED" {
			version := api.Text(released, "version")
			if err := p.recordRelease(ctx, name, version); err != nil {
				return err
			}
			skip := repo + " " + version + " is released from " + branch + " (" +
				api.Text(released, "qualifiedId") + ")"
			// A blank version leaves nothing to hand over.
			if !deploys || strings.TrimSpace(version) == "" {
				return engine.Skip(skip)
			}
			// FINALIZED says it was deployed once, not that it runs (qits-5129): unwrap removes
			// every service and keeps the deployer's rows, and the deployer never deploys a
			// vanished service again.
			newer, serving, err := p.servesRelease(ctx, application, version)
			if err != nil {
				return err
			}
			if serving {
				if newer != "" {
					skip += ", and " + application + " serves the newer " + newer
				}
				return engine.Skip(skip)
			}
			if err := p.deployAgain(ctx, pc, name, repoID, application, version); err != nil {
				return err
			}
			if err := p.clearSeedRecord(application); err != nil {
				return err
			}
			pc.Log("  " + repo + " " + version + " FINALIZED")
			pc.Note(version)
			return nil
		}
		var request api.Node
		var found bool
		if isReleased {
			// Tagged already, and not opened again: qits-release puts nothing new into a tagged
			// request, so it would open a second one and give this one up.
			request = released
			found = true
		} else {
			if err := p.pushMain(ctx, pc, name, src); err != nil {
				return err
			}
			commit, err := b.Git.CommitAddingFile(ctx, src, mainSha, PipelineBootstrapFile,
				pipelineBootstrapNote(mainSha), pipelineBootstrapMessage(mainSha))
			if err != nil {
				return err
			}
			if _, err := b.Push(ctx, pc, repo+" "+branch, src, b.GitURL(name),
				[]string{"qits.token=" + b.Config.PushToken}, commit+":refs/heads/"+branch); err != nil {
				return err
			}
			pc.Log("  " + branch + " pushed: " + seedShortSha(commit) + " adds " + PipelineBootstrapFile)
			if err := p.awaitMaintenance(ctx, pc, name); err != nil {
				return err
			}
			opened, err := p.openRequest(ctx, pc, repo, repoID, branch)
			if err != nil {
				return err
			}
			request = opened.Path("request")
			found = api.Text(opened.Path("placement"), "outcome") == "PRESENT"
		}
		requestID := api.Text(request, "qualifiedId")
		pc.Log("  " + api.Text(request, "qualifiedId") + " carries " + branch)
		// Read before the wait: only a failure an earlier run left behind is rerun. One that
		// happens from here on stops the run.
		rerunOf := ""
		var handed *handedOver
		if found {
			rerunOf, handed, err = p.rerunFailed(ctx, pc, name, repoID, request, application)
			if err != nil {
				return err
			}
		}
		var pdLog *deployLogStream
		if deploys {
			pdLog = newDeployLogStream(b.Docker, pc, application,
				model.WireAlias(model.Deployments, b.Config.EnvName),
				model.PdNamePrefix(model.Deployments, b.Config.EnvName))
		}
		progress := newPipelineRequestProgress(b.Config.ReleaseTimeout)
		version, err := engine.Await(ctx, pc, api.Text(request, "qualifiedId")+" of "+repo+
			" to be FINALIZED", PipelineReleaseEnd, b.Config.PollInterval,
			func(ctx context.Context) (engine.Poll[string], error) {
				if pdLog != nil {
					pdLog.follow(ctx)
				}
				if handed != nil {
					// qits-release may have read the refusal before the rerun began, and would then
					// wait for a verdict that does not come.
					if _, err := p.refusal(ctx, *handed); err != nil {
						return engine.Poll[string]{}, err
					}
				}
				answer, err := b.Release.Request(ctx, repoID, requestID)
				if err != nil {
					return engine.Poll[string]{}, err
				}
				now := time.Now().UnixMilli()
				if !answer.OK() {
					seen := "qits-release answered " + answer.Describe()
					if err := progress.check(seen, now); err != nil {
						return engine.Poll[string]{}, err
					}
					return engine.PollPending[string](seen), nil
				}
				// The answer is {"request": {...}, "checkout": {...}}.
				read := api.Parse(answer.Body).Path("request")
				verdict := pipelineRequestVerdict(read)
				// The rerun is accepted at once and the old failure stands until qits-release
				// begins it.
				old := rerunOf != "" && pipelineFailure(read) == rerunOf
				if verdict.Stop != "" && !old {
					return engine.Poll[string]{}, errors.New(repo + ": " + verdict.Stop +
						p.requestHelp(read, repoID))
				}
				// FINALIZED ends the wait at once, with or without a version: the Java's
				// verdict.version() is "" then, not null. What follows records nothing for a
				// blank version (recordRelease), and says it as it is.
				if verdict.Finalized {
					return engine.PollDone(verdict.Version, "FINALIZED"), nil
				}
				waiting := verdict.Waiting
				if old {
					waiting = api.Text(read, "qualifiedId") + " " + api.Text(read, "state") +
						" — its rerun has not begun yet"
				}
				progress.read(read, now)
				if err := progress.check(waiting, now); err != nil {
					return engine.Poll[string]{}, err
				}
				return engine.PollPending[string](waiting), nil
			})
		var timeout *engine.TimeoutError
		if errors.As(err, &timeout) {
			return errors.New(repo + "'s release request was not FINALIZED. " + timeout.Error() +
				". Rerun to wait again: the request is found by its branch." +
				p.requestHelp(request, repoID))
		}
		if err != nil {
			return err
		}
		if err := p.recordRelease(ctx, name, version); err != nil {
			return err
		}
		if pdLog != nil {
			if err := p.clearSeedRecord(application); err != nil {
				return err
			}
		}
		pc.Log("  " + repo + " " + version + " FINALIZED")
		pc.Note(version)
		return nil
	}}
}

// clearSeedRecord empties SEED_DEPLOYED_<APP>: the release's own image runs now, so there is no
// seed left to hand over again.
func (p *pipelinePhases) clearSeedRecord(application string) error {
	recorded := platform.NewBootstrapState(filepath.Join(p.boot.State.WrapperDir,
		platform.BootstrapStateFileName))
	if err := recorded.Read(); err != nil {
		return err
	}
	if _, ok := recorded.SeedDeployed(application); ok {
		recorded.PutSeedDeployed(application, "")
		return recorded.Write()
	}
	return nil
}

// servesRelease is whether docker runs application, serving, at version or at a newer release
// whose row is ACTIVE; newer is that release, or "". The image TAG decides, and that matters for
// qits-deployments: after unwrap its seed service runs under the same service name as its
// release.
func (p *pipelinePhases) servesRelease(ctx context.Context, application, version string) (newer string,
	serving bool, err error) {
	b := p.boot
	if _, ok := p.applicationContainer(ctx, application, version); ok {
		return "", true, nil
	}
	active, ok, err := b.Pd.ActiveDeployment(ctx, b.Config.EnvName, application)
	if err != nil || !ok {
		return "", false, err
	}
	live := api.Text(active, "version")
	if !pipelineNewerRelease(live, version) {
		return "", false, nil
	}
	if _, ok := p.applicationContainer(ctx, application, live); ok {
		return live, true, nil
	}
	return "", false, nil
}

// deployAgain hands a FINALIZED release that does not run to the deployer's manual door, as
// rerunFailed does, and waits for it, as a seed deploy does.
//
// qits-deployments' own release is no exception: the door restarts the deployer, and the wait
// outlives that. A listing it cannot give while it restarts is waited past (missedDeployment), and
// its successor marks the row ACTIVE when it starts (the deployer's SweepInFlight).
func (p *pipelinePhases) deployAgain(ctx context.Context, pc engine.PhaseContext, name, repoID,
	application, version string) error {
	b := p.boot
	repo := model.Repo(name)
	// BEFORE ANYTHING IS HANDED OVER: the row of the deployment that went away must not end the
	// wait.
	before, found, err := b.Pd.NewestDeployment(ctx, b.Config.EnvName, application)
	if err != nil {
		return err
	}
	baseline := deploymentBaseline{}
	if found {
		baseline = deploymentBaseline{id: api.Text(before, "id"), held: true}
	}
	pc.Log("  " + application + " " + version + " is released but not running — handing it to " +
		"the deployer again")
	answer, handed, err := p.handOver(ctx, repoID, repo, application, version)
	if err != nil {
		return err
	}
	if !answer.OK() {
		return errors.New("the deployer refused " + application + " " + version +
			" at its manual door: " + answer.Describe())
	}
	missed, err := p.missedDeployment(ctx, pc, handed, baseline)
	if err != nil {
		return err
	}
	if missed != "" {
		return errors.New("the deployment of " + missed + ". Rerun the bootstrap: it hands " +
			application + " " + version + " over again. The deployer's own account: " +
			"docker service logs --tail 100 " + platform.DockerStackService(platform.DockerStack,
			model.WireAlias(model.Deployments, b.Config.EnvName)))
	}
	return nil
}

// PipelineReleaseEnd is the end of the wait for one release request, however much it still moves.
const PipelineReleaseEnd = 12 * time.Hour

// PipelineStepLimit is the longest qits-release lets one step run: 7200 s and a minute's grace, and
// some room.
const PipelineStepLimit = 125 * time.Minute

// pipelineRequestProgress is WHETHER A RELEASE REQUEST STILL MOVES (qits-4838). On a cold platform
// one request may build several images, each with a limit of its own at qits-release, so the time
// of the whole says nothing. What counts is the time since something last changed: its state, its
// release stage, or the step it is at. A step that runs is left to qits-release, which ends it.
//
// A release that qits-release tries again by itself goes round between its states, twice a minute
// and without an end. So all of that is one standing still (qits-4849).
// Java: PipelinePhases.RequestProgress.
type pipelineRequestProgress struct {
	timeout   time.Duration
	repeating bool
	seen      string
	hasSeen   bool
	since     int64
	limit     time.Duration
}

// newPipelineRequestProgress: timeout is how long a request may stand still while no step of it
// runs.
func newPipelineRequestProgress(timeout time.Duration) *pipelineRequestProgress {
	return &pipelineRequestProgress{timeout: timeout, limit: timeout}
}

func (r *pipelineRequestProgress) read(request api.Node, now int64) {
	release := request.Path("release")
	placement := request.Path("placement")
	// Not the queue's reason or the detail: their words change while nothing moves.
	at := strings.Join([]string{api.Text(request, "state"), api.Text(release, "stage"),
		api.Text(release, "publishState"), api.Text(release, "deployState"),
		api.Text(request.Path("buildVerdict"), "state"),
		placement.Path("stepRunId").AsText(), api.Text(placement, "phase"),
		api.Text(placement, "step"), api.Text(placement, "since")}, "|")
	// READY is where the next try begins.
	r.repeating = pipelineRepeatsItself(request) ||
		r.repeating && api.Text(request, "state") == "READY"
	if r.repeating {
		at = "repeating"
	}
	running := strings.TrimSpace(api.Text(placement, "step")) != "" &&
		strings.TrimSpace(api.Text(placement, "wait")) == ""
	if running && PipelineStepLimit > r.timeout {
		r.limit = PipelineStepLimit
	} else {
		r.limit = r.timeout
	}
	if !r.hasSeen || at != r.seen {
		r.seen = at
		r.hasSeen = true
		r.since = now
	}
}

// check answers a *engine.TimeoutError when nothing changed for longer than the limit.
func (r *pipelineRequestProgress) check(waiting string, now int64) error {
	if r.since == 0 {
		r.since = now
	}
	if now-r.since > r.limit.Milliseconds() {
		which := ", longer than qits-release lets a step run"
		if r.limit == r.timeout {
			which = " (QITS_RELEASE_TIMEOUT)"
		}
		return &engine.TimeoutError{Message: "Nothing changed for " +
			strconv.FormatInt(int64(r.limit/time.Second), 10) + "s" + which + " — last seen: " + waiting}
	}
	return nil
}

// releasedRequest is the request that released branch, if there is one: pipelineReleasedIn.
func (p *pipelinePhases) releasedRequest(ctx context.Context, repoID, branch string) (api.Node, bool, error) {
	answer, err := p.boot.Release.Requests(ctx, repoID)
	if err != nil {
		return api.Node{}, false, err
	}
	if !answer.OK() {
		return api.Node{}, false, errors.New("qits-release did not list the requests of " + repoID +
			": " + answer.Describe())
	}
	request, ok := pipelineReleasedIn(api.Parse(answer.Body).Path("requests"), branch)
	return request, ok, nil
}

// pipelineReleasedIn is the request among these that released branch: the FINALIZED one, or else
// one that has its version and is not finished, which is RELEASED, or FAILED at its publish or its
// deploy.
func pipelineReleasedIn(requests api.Node, branch string) (api.Node, bool) {
	var unfinished api.Node
	hasUnfinished := false
	for _, request := range requests.Elements() {
		if !pipelineCarries(request, branch) {
			continue
		}
		state := api.Text(request, "state")
		if state == "FINALIZED" {
			return request, true
		}
		if !hasUnfinished && strings.TrimSpace(api.Text(request, "version")) != "" &&
			(state == "RELEASED" || state == "FAILED") {
			unfinished = request
			hasUnfinished = true
		}
	}
	return unfinished, hasUnfinished
}

// pipelineCarries is whether one of the request's sources is branch.
func pipelineCarries(request api.Node, branch string) bool {
	for _, source := range request.Path("sources").Elements() {
		if branch == api.Text(source, "name") {
			return true
		}
	}
	return false
}

// openRequest opens the request, or finds the open one that already carries the branch (placement
// PRESENT), and returns the whole answer: the request and its placement. A 409 NO_SHORT_SLUG is a
// git host that has not named the repository yet: asked again, for PipelineShortSlugWait.
func (p *pipelinePhases) openRequest(ctx context.Context, pc engine.PhaseContext, repo, repoID,
	branch string) (api.Node, error) {
	b := p.boot
	opened, err := engine.Await(ctx, pc, "qits-release to open a request for "+repo,
		PipelineShortSlugWait, b.Config.PollInterval, func(ctx context.Context) (engine.Poll[api.Node], error) {
			answer, err := b.Release.Open(ctx, repoID, branch)
			if err != nil {
				return engine.Poll[api.Node]{}, err
			}
			if answer.Status == 409 && api.Text(api.Parse(answer.Body), "code") == "NO_SHORT_SLUG" {
				return engine.PollPending[api.Node](repo + " has no short slug yet"), nil
			}
			if !answer.OK() {
				return engine.Poll[api.Node]{}, errors.New("qits-release refused a request for " +
					repo + " " + branch + ": " + answer.Describe())
			}
			body := api.Parse(answer.Body)
			pc.Log("  " + api.Text(body.Path("placement"), "outcome") + ": " +
				api.Text(body.Path("placement"), "detail"))
			return engine.PollDone(body, "opened"), nil
		})
	var timeout *engine.TimeoutError
	if errors.As(err, &timeout) {
		return api.Node{}, errors.New(repo + " got no short slug from the git host in " +
			strconv.FormatInt(int64(PipelineShortSlugWait/time.Minute), 10) + " minutes, so qits-release cannot " +
			"name its request. " + timeout.Error())
	}
	return opened, err
}

// pipelineRequestVerdictRecord is what one read of a request says. Java: PipelinePhases.RequestVerdict.
type pipelineRequestVerdictRecord struct {
	// Finalized is the request done. Its Version may still be "": the Java's Json.text answers ""
	// for a request without one, never null, and the wait ends on it all the same.
	Finalized bool
	// Version is the released version once FINALIZED, else "".
	Version string
	// Stop is the request's own words when it waits for a person, else "".
	Stop string
	// Waiting is what it is doing, while it moves on by itself.
	Waiting string
}

// pipelineRequestVerdict is DONE, STOP OR WAIT — THE WHOLE READING OF ONE REQUEST, pure so each case
// is provable. FINALIZED is done: tagged, deployed when the repository deploys, and merged. A
// request in a stop state (PipelineStopStates), one whose deploy failed or is held, and one that
// waits for an approval stop the boot with the request's own words.
func pipelineRequestVerdict(request api.Node) pipelineRequestVerdictRecord {
	state := api.Text(request, "state")
	id := api.Text(request, "qualifiedId")
	if state == "FINALIZED" {
		return pipelineRequestVerdictRecord{Finalized: true, Version: api.Text(request, "version")}
	}
	if PipelineStopStates[state] {
		if pipelineRepeatsItself(request) {
			return pipelineRequestVerdictRecord{Waiting: id + " is FAILED" + pipelineWords(request) +
				" — qits-release tries the release again by itself"}
		}
		stop := id + " is " + state + pipelineWords(request) + "."
		if state == "FAILED" {
			stop += " It is not retried by itself."
		}
		return pipelineRequestVerdictRecord{Stop: stop}
	}
	if state == "RELEASED" && request.Path("retryable").AsBool(false) {
		return pipelineRequestVerdictRecord{Stop: id + " is RELEASED but its deploy failed" +
			pipelineWords(request) + ". It is not retried by itself."}
	}
	if request.Path("deployHold").AsBool(false) {
		return pipelineRequestVerdictRecord{Stop: id + "'s deploy is held by " +
			api.Text(request, "deployHoldBy") + ": " + api.Text(request, "deployHoldReason")}
	}
	approval := api.Text(request, "approvalState")
	if request.Path("approvalRequired").AsBool(false) && approval != "APPROVED" {
		decision := approval
		if strings.TrimSpace(approval) == "" {
			decision = "no decision"
		}
		return pipelineRequestVerdictRecord{Stop: id + " waits for approval (" + decision + "): " +
			pipelineRequirements(request) + ". A person approves it, then rerun"}
	}
	reason := api.Text(request.Path("queue"), "reason")
	waiting := id + " " + state
	if strings.TrimSpace(reason) != "" {
		waiting += " — " + reason
	}
	return pipelineRequestVerdictRecord{Waiting: waiting}
}

// pipelineRepeatsItself is whether qits-release repeats this failed release by itself: it does so
// until the release has its version. retryable beside a version is a failed deploy, which nothing
// repeats.
func pipelineRepeatsItself(request api.Node) bool {
	return api.Text(request, "state") == "FAILED" &&
		request.Path("retryable").AsBool(false) &&
		strings.TrimSpace(api.Text(request, "version")) == ""
}

// pipelineRerunPhase is THE PHASE WHOSE RERUN TAKES A FAILED REQUEST FURTHER (qits-4849), by
// qits-release's names, or "" when no rerun does. A REJECTED request is built again by QA, unless a
// person declined it. A FAILED one goes on with PUBLISH, which also makes the version when there is
// none yet, and one that is published with DEPLOY.
func pipelineRerunPhase(request api.Node) api.Rerun {
	state := api.Text(request, "state")
	if state == "REJECTED" {
		if api.Text(request, "approvalState") == "DECLINED" {
			return ""
		}
		return api.RerunQA
	}
	failed := state == "FAILED"
	if !failed && state != "RELEASED" || pipelineRepeatsItself(request) {
		return ""
	}
	if request.Path("retryable").AsBool(false) ||
		api.Text(request.Path("release"), "deployState") == "FAILED" {
		if request.Path("deployHold").AsBool(false) {
			return ""
		}
		return api.RerunDeploy
	}
	if failed {
		return api.RerunPublish
	}
	return ""
}

// pipelineFailure is which failure of a request this is: another one has another time or another
// step.
func pipelineFailure(request api.Node) string {
	build := request.Path("buildVerdict")
	return strings.Join([]string{api.Text(request, "state"), api.Text(request, "updatedAt"),
		api.Text(build, "updatedAt"), build.Path("stepRunId").AsText()}, "|")
}

// PipelineRerunWait is how long a rerun that qits-release cannot take right now is asked for again.
const PipelineRerunWait = 2 * time.Minute

// rerunFailed is THE ONE RERUN OF A REQUEST THAT AN EARLIER RUN LEFT FAILED (qits-4849). Opening it
// again starts nothing: it answers "present" and the old state. A 409 did nothing and is asked
// again for PipelineRerunWait, because a release pass may hold the request for a moment.
//
// A DEPLOY rerun only makes qits-release wait for a new verdict. The deployment itself is asked for
// at the deployer's manual door, as a seed's is, and BEFORE the rerun: a run that stops between the
// two then leaves a failed request that the next one takes up again.
//
// It answers pipelineFailure of what was rerun, or "" when there was nothing to rerun, and what it
// handed to the deployer, if it did.
func (p *pipelinePhases) rerunFailed(ctx context.Context, pc engine.PhaseContext, name, repoID string,
	request api.Node, application string) (string, *handedOver, error) {
	b := p.boot
	phase := pipelineRerunPhase(request)
	if phase == "" {
		return "", nil, nil
	}
	repo := model.Repo(name)
	id := api.Text(request, "qualifiedId")
	failed := pipelineFailure(request)
	pc.Log("  " + id + " was " + api.Text(request, "state") + " before this run" +
		pipelineWords(request) + " — its " + string(phase) + " phase is rerun, once")
	var handed *handedOver
	if phase == api.RerunDeploy && application != "" {
		version := api.Text(request, "version")
		answer, to, err := p.handOver(ctx, repoID, repo, application, version)
		if err != nil {
			return "", nil, err
		}
		if !answer.OK() {
			return "", nil, errors.New("the deployer refused " + application + " " + version +
				" at its manual door: " + answer.Describe())
		}
		handed = &to
	}
	requestID := api.Text(request, "qualifiedId")
	_, err := engine.Await(ctx, pc, "qits-release to rerun "+string(phase)+" of "+id, PipelineRerunWait,
		b.Config.PollInterval, func(ctx context.Context) (engine.Poll[bool], error) {
			answer, err := b.Release.Rerun(ctx, repoID, requestID, phase)
			if err != nil {
				return engine.Poll[bool]{}, err
			}
			if answer.OK() {
				return engine.PollDone(true, "accepted"), nil
			}
			if answer.Status != 409 {
				return engine.Poll[bool]{}, errors.New(repo + ": qits-release refused the " +
					string(phase) + " rerun of " + id + ": " + answer.Describe() +
					p.requestHelp(request, repoID))
			}
			now, err := b.Release.Request(ctx, repoID, requestID)
			if err != nil {
				return engine.Poll[bool]{}, err
			}
			if now.OK() && pipelineFailure(api.Parse(now.Body).Path("request")) != failed {
				return engine.PollDone(true, "it moved on by itself"), nil
			}
			return engine.PollPending[bool](answer.Describe()), nil
		})
	var timeout *engine.TimeoutError
	if errors.As(err, &timeout) {
		return "", nil, errors.New(repo + ": qits-release did not take the " + string(phase) +
			" rerun of " + id + ". " + timeout.Error() + p.requestHelp(request, repoID))
	}
	if err != nil {
		return "", nil, err
	}
	return failed, handed, nil
}

// requestHelp is pipelineRequestHelp for this installation.
func (p *pipelinePhases) requestHelp(request api.Node, repoID string) string {
	b := p.boot
	project := b.ProjectSlug()
	for repository, id := range b.State.RepositoryIDs {
		if id == repoID {
			project = b.projectSlugOfRepository(repository)
		}
	}
	return pipelineRequestHelp(request, project, b.Config.ReleaseURL()+"/release/api/repositories/"+repoID+
		"/release-requests/"+api.Text(request, "qualifiedId"), b.Config.EnvName,
		filepath.Join(b.State.WrapperDir, platform.BootstrapStateFileName), b.Config.PublicIP)
}

// pipelineRequestHelp is WHAT A PERSON ON THIS SERVER CAN DO ABOUT A REQUEST THAT STOPPED THE BOOT
// (qits-4849): no web app is there yet, and no qits CLI is signed in. Each command presents the
// bootstrap's own client (pipelineClientCurl). It holds no role that approves or lifts a hold, so
// for those this names who does.
//
// project is the slug of the repository's project, url the request at qits-release, server the address of this one.
func pipelineRequestHelp(request api.Node, project, url, envName, stateFile, server string) string {
	id := api.Text(request, "qualifiedId")
	lines := []string{"", "To look into it on this server, without the web app and the qits CLI:"}
	lines = append(lines, "  the request:")
	lines = append(lines, pipelineClientCurl(envName, stateFile, url)...)
	step := request.Path("buildVerdict").Path("stepRunId").AsText()
	if strings.TrimSpace(step) == "" || step == "null" {
		step = "<id>"
		lines = append(lines, "  its steps, each with its id, its state and its detail:")
		lines = append(lines, pipelineClientCurl(envName, stateFile, url+"/steps")...)
	}
	which := "the failed step"
	if step == "<id>" {
		which = "one of them"
	}
	lines = append(lines, "  the log of "+which+
		" (while \"truncated\" is true, more follows at ?after=<next>):")
	lines = append(lines, pipelineClientCurl(envName, stateFile, url+"/steps/"+step+"/log \\",
		`| sed 's/\\n/\n/g'`)...)
	phase := pipelineRerunPhase(request)
	state := api.Text(request, "state")
	approval := api.Text(request, "approvalState")
	switch {
	case phase != "":
		lines = append(lines, "Correct the cause, then start the bootstrap again: it reruns the "+
			string(phase)+" phase of "+id+" once and waits for it.")
		if phase != api.RerunDeploy {
			lines = append(lines, "  To rerun it yourself first:")
			lines = append(lines, pipelineClientCurl(envName, stateFile, "-X POST "+url+"/pipeline/"+
				string(phase)+"/rerun")...)
		}
	case state == "CONFLICTED" || state == "SOURCE_MISSING" || approval == "DECLINED":
		lines = append(lines, "  To give the request up, so that the next start of the bootstrap "+
			"opens a new one:")
		lines = append(lines, pipelineClientCurl(envName, stateFile, "-X POST "+url+"/withdraw")...)
	case request.Path("deployHold").AsBool(false):
		lines = append(lines, "Only a person or an agent lifts the hold. Then start the bootstrap again.")
	case request.Path("approvalRequired").AsBool(false) && approval != "APPROVED":
		lines = append(lines, "Only a signed-in person or an agent approves it. Without an account yet, run this on "+
			"your own computer, with a user of this server who may use docker for <user>, and open the link it prints:",
			"  "+pipelineConnectDevice(server, envName))
		lines = append(lines, "Then: qits release-request approve --project="+project+
			" --request="+id+", and start the bootstrap again.")
	case PipelineStopStates[state]:
		lines = append(lines, "Start the bootstrap again: it opens a new request.")
	}
	return strings.Join(lines, "\n")
}

// pipelineWords is the request's detail, as ": <detail>", or nothing.
func pipelineWords(request api.Node) string {
	detail := api.Text(request, "detail")
	if strings.TrimSpace(detail) == "" {
		return ""
	}
	return ": " + detail
}

// pipelineRequirements is each approval requirement not yet satisfied: its id, its reason and its
// detail.
func pipelineRequirements(request api.Node) string {
	var open []string
	for _, requirement := range request.Path("approvalRequirements").Elements() {
		if requirement.Path("satisfied").AsBool(false) {
			continue
		}
		var detail []string
		for _, line := range requirement.Path("detail").Elements() {
			detail = append(detail, line.AsText())
		}
		said := ""
		if len(detail) > 0 {
			said = "; " + strings.Join(detail, "; ")
		}
		open = append(open, api.Text(requirement, "id")+" ("+api.Text(requirement, "reason")+said+")")
	}
	if len(open) == 0 {
		return "no requirement named"
	}
	return strings.Join(open, ", ")
}
