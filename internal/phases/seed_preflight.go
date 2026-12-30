package phases

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/estate"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// --- preflight and sources ----------------------------------------------------------------------

// preflight is the phase "preflight". Java: SeedPhases.preflight.
func (s *seedPhases) preflight() engine.Phase {
	return engine.Phase{ID: "preflight", Title: "preflight: docker, git and the wrapper checkouts",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := s.boot
			if !b.Docker.DaemonReachable(ctx) {
				return errors.New("cannot reach a docker daemon — is it running?")
			}
			pc.Log("  docker daemon: reachable")
			if !b.Docker.ComposePluginPresent(ctx) {
				return errors.New("docker compose plugin missing")
			}
			pc.Log("  docker compose: present")
			pc.Log("  " + platform.DockerBuildkitd + " (" + platform.DockerBuildkitImage +
				"): enforced 9g memory and 4 cpu limits")
			swarm, err := seedEnsureSwarm(ctx, b.Docker, pc.Log)
			if err != nil {
				return err
			}
			b.State.Swarm = swarm
			pc.Log("  swarm: " + b.State.Swarm)
			if err := s.noteRegistryMirror(ctx, pc); err != nil {
				return err
			}
			if !b.Git.Available(ctx) {
				return errors.New("no git on PATH")
			}
			b.State.DockerGID = b.Docker.SocketGroupID(ctx)
			pc.Log("  docker socket group: " + b.State.DockerGID)

			// The CLI is a submodule of the wrapper, so an unset QITS_WRAPPER_DIR is answered by
			// walking up from here rather than by assuming the working directory IS the
			// wrapper. Which of the two happened is printed: a run
			// against the wrong checkout is otherwise indistinguishable from a run against the
			// right one until the sources phase clones something surprising.
			here, err := os.Getwd()
			if err != nil {
				return err
			}
			resolved := config.ResolveWrapperOrClone(b.Config.WrapperDir, here)
			wrapper := resolved.Path
			// ABSENT is a cold start, and the `wrapper` phase clones it — a bare machine has no
			// checkout and no platform git host to get one from. An EMPTY directory is the same
			// thing: a script that made the path, or a mount point, holds no answer either. A path
			// that exists with ANYTHING in it and is not a checkout still stops the boot: this run
			// decides which sha the whole platform is built from, and a directory nobody cloned
			// answers that question with whatever is standing there.
			if _, statErr := os.Stat(wrapper); statErr == nil && !b.Git.IsCheckout(wrapper) {
				empty, err := seedIsEmptyDirectory(wrapper)
				if err != nil {
					return err
				}
				if !empty {
					return errors.New(wrapper + " exists, is not empty and is not a git checkout, so it " +
						"is not the wrapper repository. Move it aside, or point QITS_WRAPPER_DIR " +
						"(--wrapper-dir) at a " + config.WrapperRepo + " checkout")
				}
			}
			b.State.WrapperDir = wrapper
			src, err := filepath.Abs(b.Config.Src)
			if err != nil {
				return err
			}
			b.State.SrcDir = filepath.Clean(src)
			b.State.ComposeFile = filepath.Join(wrapper, "docker-compose.qits.yml")
			if err := os.MkdirAll(b.State.SrcDir, 0o755); err != nil {
				return err
			}
			pc.Log("  wrapper: " + wrapper + "  (" + resolved.How + ")")
			if !b.Git.IsCheckout(wrapper) {
				pc.Log("  cold start: the wrapper phase clones it from " + b.Config.OrgURL)
			}
			pc.Log("  sources: " + b.State.SrcDir)
			// Printed rather than assumed: every public name and the certificate hang under it.
			// The value was checked before the payload image was built, so this line cannot be
			// the first place a typo shows.
			domain, err := b.Config.RequiredDomain()
			if err != nil {
				return err
			}
			pc.Log("  domain: " + domain + "  (its dns records are held outside this platform)")
			// REFUSED HERE RATHER THAN DISCOVERED AT THE CUTOVER. See DomainTokens.
			mode, err := config.AcmeModeOf(b.Config)
			if err != nil {
				return err
			}
			if refusal := platform.HetznerTokenRefusal(mode != config.AcmeOff,
				b.Config.DNSHetznerToken, b.Config.DNSHetznerSecret); refusal != "" {
				return errors.New(refusal)
			}

			local := 0
			for _, name := range b.State.PlatformRepos() {
				if b.Git.IsCheckout(b.State.WrapperCheckout(name)) {
					local++
				}
			}
			total := len(b.State.PlatformRepos())
			pc.Log("  " + strconv.Itoa(local) + " of " + strconv.Itoa(total) +
				" repositories have a local checkout; the rest come from " + b.Config.OrgURL)
			pc.Note(strconv.Itoa(local) + "/" + strconv.Itoa(total) + " local checkouts")
			return nil
		}}
}

// noteRegistryMirror is ONE LINE, NEVER A REFUSAL AND NEVER A WARNING: A registry-mirrors ENTRY
// NAMING THE PLATFORM'S MIRROR GIVES NO CACHE (qits-2830).
//
// The bootstrap used to advise "registry-mirrors": ["https://mirror.qits.<domain>"], and the line
// was wrong twice. The name resolves to the private edge, which the host reaches only through its
// way into qits-private (network-use); and the mirror's vhost wants a credential for every method, while
// dockerd sends none to a registry-mirrors entry — so the entry gets 401 and dockerd pulls Docker
// Hub directly anyway, tunnel or not. A host that took the old advice is told so once and goes on;
// nothing else is said about the daemon's mirrors. The DAEMON is asked rather than the file,
// because the daemon is the thing that decides.
func (s *seedPhases) noteRegistryMirror(ctx context.Context, pc engine.PhaseContext) error {
	domain, err := s.boot.Config.RequiredDomain()
	if err != nil {
		return err
	}
	if note, ok := seedRegistryMirrorNote(s.boot.Docker.RegistryMirrors(ctx), domain); ok {
		pc.Log("  " + note)
	}
	return nil
}

var (
	seedMirrorScheme = regexp.MustCompile(`^[a-z]+://`)
	seedMirrorRest   = regexp.MustCompile(`[:/].*$`)
)

// seedRegistryMirrorNote is what the preflight says about the daemon's mirrors: the one line when
// one of them names mirror.qits.<domain>, in any spelling docker answers, and nothing otherwise.
// Pure, so it is provable without a daemon.
func seedRegistryMirrorNote(mirrors []string, domain string) (string, bool) {
	mirror := api.EdgeHost("mirror", domain)
	for _, raw := range mirrors {
		entry := strings.TrimSpace(raw)
		host := seedMirrorRest.ReplaceAllString(seedMirrorScheme.ReplaceAllString(entry, ""), "")
		if host == mirror {
			return "registry-mirrors names " + entry + ", which gives no cache: dockerd sends no " +
				"credential to a mirror and " + mirror + " answers nothing without one, so every " +
				"Docker Hub pull goes upstream anyway. The entry can be removed from " +
				"/etc/docker/daemon.json", true
		}
	}
	return "", false
}

// seedEnsureSwarm: THE ONE SWARM STATE THIS PROGRAM REPAIRS IS inactive, AND IT REPAIRS IT HERE.
// Every network it makes is an overlay and every service the platform will run is a swarm service,
// so a daemon that is not a swarm manager cannot carry this platform at all.
//
// inactive is a machine that is in nobody's swarm: `docker swarm init` makes it a single-node one,
// which is what this host is. Every other state is somebody else's answer — pending is a join in
// flight, locked is a swarm that needs its unlock key, and active without the control plane is a
// WORKER, which takes its orders from a manager elsewhere. This phase names the state and stops.
// Initialising over any of them would tear a machine out of a cluster it belongs to.
//
// It answers what the run summary prints.
func seedEnsureSwarm(ctx context.Context, d *platform.Docker, out func(string)) (string, error) {
	swarm := d.Swarm(ctx)
	if swarm.Ready() {
		return "active", nil
	}
	if !swarm.Inactive() {
		return "", errors.New(seedSwarmRefusal(swarm))
	}
	init := d.InitSwarm(ctx, out)
	if !init.OK() {
		return "", errors.New(seedInitRefusal(init))
	}
	// Read back rather than trusted: the exit code says the command ran, and what this phase
	// owes every phase after it is a daemon that answers `active` to the next question.
	after := d.Swarm(ctx)
	if !after.Ready() {
		return "", errors.New("docker swarm init succeeded and the daemon still says " +
			seedDescribe(after) + " — nothing here can make a swarm of that")
	}
	return "active (initialised by this run)", nil
}

func seedSwarmRefusal(swarm platform.DockerSwarm) string {
	var fix string
	switch swarm.State {
	case "active":
		fix = "This node is a WORKER: it runs tasks a manager gives it and creates nothing of its " +
			"own. Bootstrap on a manager of this swarm, or promote it"
	case "pending":
		fix = "A join is in flight. Let it finish, or `docker swarm leave --force`, then rerun"
	case "locked":
		fix = "The swarm is locked. `docker swarm unlock` with its key, then rerun"
	default:
		fix = "Either put this daemon in a swarm, or take it out of the one it half is: " +
			"`docker swarm leave --force`, then rerun"
	}
	return "this docker daemon is " + seedDescribe(swarm) + ", and the platform needs a swarm " +
		"MANAGER: every network it creates is an overlay and every service it runs is a swarm " +
		"service. " + fix + ". Nothing was changed — a machine in somebody else's swarm is not a " +
		"bootstrap's to re-initialise"
}

// seedInitRefusal: A HOST WITH SEVERAL INTERFACES IS TOLD TO CHOOSE, AND IT IS TOLD BY A PERSON.
// Docker answers "could not choose an IP address to advertise" and stops. This program cannot
// answer it either — it runs as a container, so the routes it can read are docker's own and the
// address it would derive is the bridge's, not the one another node reaches this machine at. So
// the failure carries the exact command instead of a guess.
func seedInitRefusal(init proc.ProcessResult) string {
	if strings.Contains(init.Out(), "could not choose an IP address to advertise") {
		return "docker swarm init could not choose an address to advertise, because this host has " +
			"more than one. Run it once by hand with the address this machine is reached at — " +
			"`docker swarm init --advertise-addr <ip> --task-history-limit " + platform.TaskHistoryLimit +
			"` — and rerun the bootstrap. This run cannot " +
			"pick it: it is a container, and the routes it sees are docker's rather than the host's"
	}
	return "docker swarm init failed (exit " + strconv.Itoa(init.ExitCode) + "): " + init.TailText(3)
}

func seedDescribe(swarm platform.DockerSwarm) string {
	if swarm.Ready() || swarm.State != "active" {
		return swarm.State
	}
	return swarm.State + " but not a manager"
}

// joinNetwork is the phase "network": THE RUN JOINS qits-net AND qits-private, AND EVERY ADDRESS
// AFTER THIS LINE DEPENDS ON IT. This CLI is a container now, and every address it dials — the
// artifacts store, the edge, the idp, postgres — is a wire alias that resolves for members of a
// platform network and for nobody else. A run that skipped this would not fail here; it would fail
// in the first phase that polls something, as a timeout with a name that does not resolve.
//
// FIRST, so nothing is dialled before it, and it ensures both networks exist rather than assuming
// a platform stands: on a bootstrap from nothing this is what creates qits-net, as the attachable
// overlay every member of the platform joins — see platform.Docker.EnsureNetwork — and
// PrivateNetwork, as the encrypted attachable overlay the deployer would have made — see
// platform.Docker.EnsurePrivateNetwork. Attaching is measured to take effect at once — the embedded
// DNS answers on the next lookup, with no restart of this process.
//
// WHY BOTH (qits-2811): nearly every application the seed deploys is `exposure: private`, and the
// deployer puts a private service on qits-private ALONE. From the first seed deploy on,
// <env>-qits-idp — and then every alias after it — answers only there, so a run on qits-net alone
// loses its platform one seed deploy at a time. qits-net stays, because the public edge and the
// database are on it and nowhere else.
//
// Already attached is success, the same way an existing network is adopted rather than refused:
// the launcher may have started this container with --network qits-net, a rerun finds it on both,
// and a second connect would be an error about a state this phase wanted anyway.
func (s *seedPhases) joinNetwork() engine.Phase {
	return engine.Phase{ID: "network", Title: "join " + Network + " and " + PrivateNetwork,
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := s.boot
			if err := b.Docker.EnsureNetwork(ctx, Network, pc.Log); err != nil {
				return err
			}
			if err := b.Docker.EnsurePrivateNetwork(ctx, PrivateNetwork, pc.Log); err != nil {
				return err
			}
			self := b.Docker.SelfName()
			if self == "" || !b.Docker.ContainerExists(ctx, self) {
				return errors.New("this run cannot find its own container: /etc/hostname says '" + self +
					"' and the daemon knows no container by that name, so it cannot join " + Network +
					" and cannot reach one single address of the platform. It runs as a container — " +
					"the image is docker/Dockerfile.bootstrap — with the host's docker socket " +
					"mounted. A custom --hostname breaks this lookup; let docker set it")
			}
			on := b.Docker.NetworksOf(ctx, self)
			for _, network := range []string{Network, PrivateNetwork} {
				if err := s.join(ctx, pc, self, on, network); err != nil {
					return err
				}
			}
			pc.Note("on " + Network + " and " + PrivateNetwork)
			return nil
		}}
}

// join is one network of joinNetwork: already on it is success, and so is a connect docker
// refuses because the endpoint is already there — a race with the launcher or a second run.
func (s *seedPhases) join(ctx context.Context, pc engine.PhaseContext, self string, on []string, network string) error {
	if seedContains(on, network) {
		pc.Log("  " + self + " is already on " + network)
		return nil
	}
	joined := s.boot.Docker.NetworkConnect(ctx, network, self, pc.Log)
	if !joined.OK() && !strings.Contains(joined.Out(), "already exists") {
		if err := Must(joined, "joining "+network+" failed"); err != nil {
			return err
		}
	}
	pc.Log("  " + self + " joined " + network)
	return nil
}

// fetchClone is Boot.Fetch over a clone: platform.Git.Clone answers an error of its own when it
// cannot put the clone in place, which the Java threw from the supplier as an
// UncheckedIOException. It stops the fetch at once, untried again, and is what the phase fails
// with.
func (s *seedPhases) fetchClone(ctx context.Context, pc engine.PhaseContext, what, from, hint, to string) error {
	return s.boot.Fetch(ctx, pc, what, from, hint, func(ctx context.Context) (proc.ProcessResult, error) {
		return s.boot.Git.Clone(ctx, from, to, pc.Log)
	})
}

// wrapper is the phase "wrapper": THE WRAPPER REPOSITORY ITSELF, WHEN THIS MACHINE HAS NONE.
//
// A bare machine is the case this exists for: there is no wrapper checkout to run from, and no
// platform git host to clone one from either, because this run is what creates that host. So the
// wrapper comes from the org anonymously — the same place sources gets a component whose checkout
// is missing — into the working directory, which leaves the operator holding a real checkout they
// can rerun from.
//
// THE SUBMODULES ARE DELIBERATELY NOT INITIALISED, AND ADDING --recurse-submodules HERE WOULD BE A
// MISTAKE. sources clones every platform repository from the org whenever the wrapper has no
// checkout of it, so a BARE wrapper is already a complete answer; initialising the submodules would
// clone the whole platform a second time, into a tree no phase reads, and a cold start pays for it
// in the tens of minutes. What the run needs from the wrapper is the DIRECTORY: the generated
// compose file, .qits-bootstrap.env and the .qits-bootstrap workspace all live in it.
//
// A wrapper that IS a checkout is left exactly as it is — not refreshed, not fast-forwarded. In the
// ordinary case it is the operator's own working copy, and the sha it stands on is their decision
// rather than this program's.
func (s *seedPhases) wrapper() engine.Phase {
	return engine.Phase{ID: "wrapper", Title: "the wrapper repository",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := s.boot
			wrapper := b.State.WrapperDir
			if b.Git.IsCheckout(wrapper) {
				return engine.Skip("already checked out at " + wrapper)
			}
			// Preflight refused anything standing in this path, so what is left is an absent
			// directory or an empty one — and `git clone` takes both.
			from := b.Config.OrgURL + "/" + config.WrapperRepo + ".git"
			pc.Status("cloning " + config.WrapperRepo + " from " + from)
			if err := s.fetchClone(ctx, pc, "clone of "+config.WrapperRepo, from, "a cold start has "+
				"nowhere else to get the wrapper from. Clone it by hand and rerun, or point "+
				"QITS_WRAPPER_DIR (--wrapper-dir) at a checkout", wrapper); err != nil {
				return err
			}
			pc.Log(fmt.Sprintf("  %-26s %s  (%s)", config.WrapperRepo, b.Git.ShortHead(ctx, wrapper), from))
			pc.Log("  submodules left uninitialised: the sources phase clones each repository from " +
				b.Config.OrgURL + " anyway")
			pc.Note("cloned " + b.Git.ShortHead(ctx, wrapper))
			return nil
		}}
}

// sources is the phase "sources". BOTH SILENCES HERE ARE GONE. This phase decides which sha the
// whole platform is built from, and both of its old fallbacks answered a broken input with a
// working-looking run:
//
//   - A wrapper path that was not a checkout fell through to GitHub. A rename — or a LAYOUT CHANGE,
//     which is the same defect for all 48 repositories at once — that outran model.RepoPath then
//     deployed the org's last push instead of the work in the checkout, and said so in one line
//     among thousands. Two things answer that now. The path is read from the wrapper's own
//     .gitmodules rather than derived from the name, so a reorganised wrapper is followed rather
//     than missed; and seedLocalSourceRefusal stops the boot when a DECLARED module's directory
//     holds no checkout while its siblings do.
//
//     AN EMPTY DIRECTORY IS STILL ABSENT WHEN THE WHOLE WRAPPER IS, and that is not a softening of
//     the rule: git puts one at every gitlink whose submodule is not checked out, so the wrapper
//     the cold start clones has one per repository and every one of them is meant to come from the
//     org. It is the wrapper with SOME submodules checked out where a missing one is a defect,
//     which is the line the refusal draws.
//
//   - A refresh that failed logged "using what is checked out" and built the stale copy. A
//     non-fast-forward is the ordinary cause and the ordinary cause is a rebase, so the stale copy
//     is a commit that no longer exists anywhere.
//
// THIS PHASE ALSO DECIDES WHICH COMMIT OF EACH SOURCE THE BOOT MEANS, and that is the second half
// of the same job: fetching the history and standing on the wrong part of it are one mistake. In a
// restore — the default — a checkout whose output carries VERSION IDENTITY is left detached at its
// newest release tag, which is the very commit the deploy phase will move the deploy ref to.
// --ship-mains leaves everything on main, as this program always did.
//
// VERSION IDENTITY IS THE SCOPE, AND IT IS NARROWER THAN "SEEDED". A deployable and a replay each
// have a last release the platform can state and consumers pin; every other pushed repository —
// the SPA seed sources — is rebuilt from source every boot and pinned by nobody, so its tags go
// stale unnoticed and main is its only meaningful identity. Measured: qits-oci's newest tag was
// three days behind main and predated the passwd-backed build user its step images grew when steps
// stopped running as root, so the seed maven-base built from it could not launch a step declaring
// `user: build` — phase 65 of the first scoped-boot run.
//
// ONE IDENTITY PER BOOT, AND IT IS NOT A TIDINESS ARGUMENT. The seed containers are scaffolding,
// but they are scaffolding that TOUCHES THE PLATFORM'S DATA: a seed built from main applies main's
// Flyway migrations, and the released successor the train deploys minutes later refuses to start
// against a schema ahead of it — "Detected applied migration not resolved locally". Measured on the
// first restore-default boot: qits-ci's main carried V3 and its release tag stopped at V2, the seed
// applied V3, and the deployed ci crash-looped until it was unpicked by hand. Seed and successor
// must agree about the version, so they are built from one commit.
//
// A repository in scope with no release tag stays on main too, and says so. The warning for that
// case belongs to the deploy phase, where the consequence is: unreleased code being DEPLOYED. Here
// it is a log line, so a boot whose sources are simply young is not a boot that exits nonzero for
// it.
func (s *seedPhases) sources() engine.Phase {
	return engine.Phase{ID: "sources", Title: "clone or refresh the platform's sources",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := s.boot
			restored := 0
			if b.Config.ShipMains {
				// Said once, here, because this is the phase the flag used to change. A boot that
				// honoured it would build seeds from main and deploy the last release beside them,
				// which is the Flyway mismatch the restore exists to prevent.
				pc.Warn("--ship-mains (QITS_SHIP_MAINS) changes nothing on this platform and is " +
					"ignored: a deployment is qits/<app>:<version> and an unreleased main has no " +
					"version. Every checkout is stood at its newest release, seed images included. " +
					"Cut a release request to deploy your commit")
			}
			// Asked once: a wrapper whose submodules are all uninitialised is the cold start, and
			// every repository of it legitimately comes from the org.
			initialised := b.State.WrapperInitialised(b.Git.IsCheckout)
			// The read-only repositories too: their tags are where the pacts and the binary pin
			// the seed images resolve are cut from — see model.ReadOnlyRepos.
			sourceRepos := b.State.SourceRepos()
			for _, name := range sourceRepos {
				repo := model.Repo(name)
				localSrc := b.State.WrapperCheckout(name)
				occupied := false
				if _, err := os.Stat(localSrc); err == nil {
					empty, err := seedIsEmptyDirectory(localSrc)
					if err != nil {
						return err
					}
					occupied = !empty
				}
				if refusal := seedLocalSourceRefusal(repo, localSrc, b.State.WrapperPath(name),
					b.State.WrapperDeclares(name), initialised, b.Git.IsCheckout(localSrc), occupied); refusal != "" {
					return errors.New(refusal)
				}
				from := b.Config.OrgURL + "/" + repo + ".git"
				if b.Git.IsCheckout(localSrc) {
					from = localSrc
				}
				target := b.State.RepoDir(name)
				if b.Git.IsCheckout(target) {
					if b.Git.IsDetached(ctx, target) {
						// A previous restoring boot left this tree at a release tag, and a pull
						// there does NOT fail — measured: it fast-forwards the detached HEAD and
						// leaves refs/heads/main exactly where it was. The trunk would then go
						// stale run after run while every "main's head" read in the boot — the
						// replay wait's sha, the deploy fallback, the quiet push — answered from
						// it. Reattaching first is what refreshes the branch, and the identity
						// below is re-decided from it every run.
						pc.Status("putting " + repo + " back on main")
						if err := Must(b.Git.CheckoutBranch(ctx, target, "main", pc.Log),
							repo+" is detached and will not go back onto main — delete "+target+" and rerun"); err != nil {
							return err
						}
					}
					pc.Status("refreshing " + repo)
					if err := b.Fetch(ctx, pc, "refresh of "+repo, from, target+" cannot fast-forward to "+
						from+", so this run would build a commit that is no longer anywhere. Delete "+
						"that directory and rerun", func(ctx context.Context) (proc.ProcessResult, error) {
						return b.Git.PullFastForward(ctx, target, pc.Log), nil
					}); err != nil {
						return seedNodesSourceError(name, err)
					}
				} else {
					pc.Status("cloning " + repo + " from " + from)
					if err := s.fetchClone(ctx, pc, "clone of "+repo, from, target+" cannot be written", target); err != nil {
						return seedNodesSourceError(name, err)
					}
				}
				pc.Log(fmt.Sprintf("  %-26s %s  (%s)", repo, b.Git.ShortHead(ctx, target), from))
			}
			if err := s.furtherWrappers(ctx, pc); err != nil {
				return err
			}
			// WHICH CHECKOUTS CARRY VERSION IDENTITY is a fact the declarations state (qits-3), so
			// it is read off them here, at main, with every checkout on main — before any of them
			// is stood at a tag, which is what the answer decides. A cycle stops the boot here.
			pc.Status("reading what the checkouts declare")
			atMain, err := b.EstateAt(ctx, "main")
			if err != nil {
				return err
			}
			for _, name := range sourceRepos {
				repo := model.Repo(name)
				target := b.State.RepoDir(name)
				identity := seedBootIdentity(name, atMain, b.Git.TagsNewestFirst(ctx, target, "main"))
				if identity != "" {
					pc.Status("standing " + repo + " at " + identity)
					if err := Must(b.Git.CheckoutDetached(ctx, target, identity, pc.Log),
						repo+" will not stand at "+identity+" — the tag is reachable from main but "+
							"cannot be checked out, so this run cannot build the release it is restoring"); err != nil {
						return err
					}
					restored++
					pc.Log(fmt.Sprintf("  %-26s %s  (%s)", repo, b.Git.ShortHead(ctx, target), identity))
				}
			}
			// Asked here, before anything is built: a runner nobody builds would otherwise stop the
			// boot an hour later.
			runner, err := seedSystemRunnerVersion(b)
			if err != nil {
				return err
			}
			pc.Log("  qits-system pins the runner " + seedImage(SeedSystemRunnerImage, runner))
			if err := s.checkMirrorNodePins(ctx, pc, sourceRepos); err != nil {
				return err
			}
			// The same for the workspace side: a base that carries the retired Java qits, or a pinned
			// release that is not there.
			if _, err := s.workspaceImages(ctx); err != nil {
				return err
			}
			names, err := b.SourceNames(ctx)
			if err != nil {
				return err
			}
			pc.Log("  the platform's Go modules are " + names.GoModulePrefix + "/<repository>")
			pc.Note(strconv.Itoa(len(sourceRepos)) + " repositories, " + strconv.Itoa(restored) +
				" at their release")
			return nil
		}}
}

// furtherWrappers clones or refreshes the real wrappers of the further projects, for project-files
// (qits-5916): here, because a wrapper that cannot be read should stop the run before anything is built.
func (s *seedPhases) furtherWrappers(ctx context.Context, pc engine.PhaseContext) error {
	b := s.boot
	for _, project := range model.FurtherProjects {
		repo, target := project.Wrapper(), b.furtherWrapperDir(project)
		from := b.Config.OrgURL + "/" + repo + ".git"
		if local := filepath.Join(b.State.WrapperDir, "services", repo); b.Git.IsCheckout(local) {
			from = local // where the checkouts of its repositories are looked for too
		}
		pc.Status("reading " + repo + " from " + from)
		hint := target + " cannot be written or brought up to date. Delete that directory and rerun"
		var err error
		if b.Git.IsCheckout(target) {
			err = b.Fetch(ctx, pc, "refresh of "+repo, from, hint, func(ctx context.Context) (proc.ProcessResult, error) {
				return b.Git.PullFastForward(ctx, target, pc.Log), nil
			})
		} else {
			err = s.fetchClone(ctx, pc, "clone of "+repo, from, hint, target)
		}
		if err != nil {
			return fmt.Errorf("%w\n%s says how the names of the project %s are made. It has to be readable without "+
				"a login in the same place as the other repositories (QITS_ORG_URL)", err, repo, project.Slug)
		}
		pc.Log(fmt.Sprintf("  %-26s %s  (%s)", repo, b.Git.ShortHead(ctx, target), from))
	}
	return nil
}

// seedNodesSourceError is why a run without this repository cannot go on, for those of other projects
// that nodes-control is made of (qits-5767). The wrapper does not name them, so nothing else would
// say what they are for.
func seedNodesSourceError(name string, err error) error {
	if !seedContains(model.FurtherRepositories(), name) && name != "public-ingress-golib" {
		return err
	}
	return fmt.Errorf("%w\n%s is not in the wrapper, and no platform works without it: nodes-control is built "+
		"from it, and every deployment goes through nodes-control. It has to be readable without a login "+
		"in the same place as the other repositories (QITS_ORG_URL). Put a copy there, then run the "+
		"bootstrap again", err, model.Repo(name))
}

// seedLocalSourceRefusal is WHY THIS REPOSITORY'S CHECKOUT IN THE WRAPPER CANNOT BE USED — or "",
// which means it can be, or that there honestly is none. The one place the org-URL fallback is
// allowed to be silent, and the reason it is a function of its own is that getting it wrong is
// invisible: a bootstrap that clones from GitHub instead of from the operator's checkout runs green
// and deploys last week's platform.
//
// Three answers, and the middle one is the layout flip's:
//   - Something that is not a checkout is STANDING in the directory — the old rule, unchanged.
//   - The wrapper DECLARES this repository, its directory holds no checkout, and its siblings do.
//     That is a half-initialised wrapper, and the org fallback would build the org's last push
//     while the work sits one submodule away. It stops the boot and names the fix.
//   - Nothing there, and either the wrapper does not declare it or the wrapper has no submodule
//     checked out at all. The second is the COLD START: the run clones the wrapper without its
//     submodules on purpose — sources clones every repository from the org anyway — so an empty
//     directory per gitlink is the expected state and hides nothing.
//
// declared: the wrapper's .gitmodules names this repository; initialised: at least one of the
// wrapper's submodules is checked out; occupied: the directory exists and holds something.
func seedLocalSourceRefusal(repo, localSrc, wrapperPath string, declared, initialised, checkout,
	occupied bool) string {
	if checkout {
		return ""
	}
	if occupied {
		return localSrc + " is not a git checkout and is not empty, so " + repo + " has no source " +
			"and something else is standing in its place. Either the submodule is half-initialised, " +
			"or the wrapper's .gitmodules and this directory disagree about where " + repo + " sits."
	}
	if declared && initialised {
		return "the wrapper declares " + repo + " at " + wrapperPath + " and that directory holds no " +
			"checkout, while its siblings do. This run would build the org's last push of " + repo +
			" instead of the work in " + localSrc + ", and say so in one line among thousands. Run " +
			"`git submodule update --init " + wrapperPath + "` in the wrapper and rerun."
	}
	return ""
}

// seedBootIdentity is THE BOOT'S IDENTITY for one checkout: the release tag it stands at, or ""
// for "stay on main".
//
// The same answer the deploy phase asks for — model.NewestRelease over the version-sorted merged
// tags is the one place that decides which tag is a release — so the seed image and the successor
// that replaces it are the same code. Empty means main, and two different things answer empty: a
// repository that has never been released, and a repository whose output carries no version
// identity at all.
//
// --ship-mains IS NOT ONE OF THEM ANY MORE, AND IT MUST NEVER BE AGAIN. The flag used to answer
// empty here AND point the deploy ref at main, so seed and successor still agreed. There is no
// deploy ref: a deployment is qits/<app>:<version> and an unreleased main has no version, so the
// successor is the last release whatever this answers. A seed built from main beside it is the
// exact failure the restore was introduced to end — the seed applies main's Flyway migrations and
// the released successor refuses to start against a schema ahead of it. So the flag no longer
// reaches this function, and the sources phase says so out loud when a run sets it.
//
// THAT LAST ONE IS THE SCOPE, AND IT WAS LEARNED THE HARD WAY. Only a deployable or a release
// publisher has a "last release" the platform can state — see estate.Estate.CarriesVersionIdentity.
// The step-image sources and the SPA seed sources are rebuilt from source every boot and pinned by
// nobody, so their tags are stale by construction: qits-oci's newest tag predated the build user
// its step images grew, and a maven-base built from it could not launch a step that declares
// `user: build`.
func seedBootIdentity(name string, e *estate.Estate, tagsNewestFirst []string) string {
	if e.CarriesVersionIdentity(name) {
		return model.NewestRelease(tagsNewestFirst)
	}
	return ""
}

// recordedState is the phase "recorded-state": what a previous bootstrap generated and this one
// must not change. Read before anything needs it, so a full rerun keeps the secrets it issued last
// time.
func (s *seedPhases) recordedState() engine.Phase {
	return engine.Phase{ID: "recorded-state", Title: "read the recorded run state",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := s.boot
			state := platform.NewBootstrapState(filepath.Join(b.State.WrapperDir, platform.BootstrapStateFileName))
			if err := state.Read(); err != nil {
				return err
			}
			// ONE identity key, and it is the bootstrap's own. The seed services' secrets are read
			// back from qits-deployments' registry by the idp-clients phase, because that is where
			// they live from the moment the idp issues them.
			bootstrapClient := model.BootstrapClientID(b.Config.EnvName)
			if secret, ok := state.BootstrapSecret(bootstrapClient); ok {
				b.State.BootstrapClientID = bootstrapClient
				b.State.BootstrapSecret = secret
			}
			// WHICH STORAGE ID EACH REPOSITORY'S BARE IS UNDER, read here for the reason every other
			// recorded value is: a rerun that decided this afresh would address a bare it had not
			// created and leave the platform's whole history in the one it had.
			for _, name := range b.State.PlatformRepos() {
				repo := model.Repo(name)
				if id, ok := state.RepositoryID(repo); ok {
					b.State.RepositoryIDs[repo] = id
				}
			}
			if !state.Exists() {
				// A given postgres password is how a person carries on after losing the file (qits-5130),
				// so the run cannot know that this is a first boot.
				note := "first boot"
				if _, given := b.Config.Lookup(platform.PgSuperuserPasswordProperty); given {
					note = "no state file"
					pc.Log("  no " + platform.BootstrapStateFileName + ", and the postgres password is given (" +
						platform.PgSuperuserPasswordVariable + ")")
				} else {
					pc.Log("  no " + platform.BootstrapStateFileName + " — this is a first boot")
				}
				// Said now rather than hours later, where target-localhost would find it (qits-4827).
				if tooSmall := platform.ReleaseRefusal(b.hostMemory()); tooSmall != "" {
					return errors.New(tooSmall)
				}
				name, err := pipelineRequireNewTargetName(pipelineWantedTargetName(ctx, b))
				if err != nil {
					return err
				}
				pc.Log("  this host's target will be named " + name)
				pc.Note(note)
				return nil
			}
			pc.Log("  " + state.File())
			secret := "yes"
			if b.State.BootstrapSecret == "" {
				secret = "none yet"
			}
			pc.Log("  recorded bootstrap client secret: " + secret)
			pc.Log("  recorded repository storage ids: " + strconv.Itoa(len(b.State.RepositoryIDs)) +
				" of " + strconv.Itoa(len(b.State.PlatformRepos())))
			if b.State.BootstrapSecret == "" {
				pc.Note("no bootstrap secret yet")
			} else {
				pc.Note("kept the bootstrap secret")
			}
			return nil
		}}
}

// skipBuildGate is the phase "seed-skipped": the skip-build path's marker. It used to require the
// recorded qits-ci-daemon digest, which the compose file needed; qits-ci left the seed
// (qits-4058), so nothing is required now.
func (s *seedPhases) skipBuildGate() engine.Phase {
	return engine.Phase{ID: "seed-skipped", Title: "seed builds skipped (QITS_SKIP_BUILD)",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			pc.Log("  reusing the images and binaries an earlier run built")
			pc.Note("builds skipped")
			return nil
		}}
}
