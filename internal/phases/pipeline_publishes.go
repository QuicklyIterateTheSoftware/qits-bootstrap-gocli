package phases

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-integrations-golib/docker"
)

// --- the cold-start publishes -----------------------------------------------------------------

// pipelineStoreImage is one image the store has to answer for: its repository and its tag. Java:
// PipelinePhases.StoreImage. Comparable, so it keys a map and compares with ==.
type pipelineStoreImage struct {
	Repository string
	Tag        string
}

// reference is the image as the host daemon pushes it, under the registry host.
func (i pipelineStoreImage) reference(registryHost string) string {
	return registryHost + "/" + i.Repository + ":" + i.Tag
}

// pipelineStoreImages is the step images, release-tools and the target's runner image, in the order
// they are asked for and pushed. Java: storeImages(runnerVersion).
func pipelineStoreImages(runnerVersion string) []pipelineStoreImage {
	return pipelineStoreImagesWith(runnerVersion, nil)
}

// pipelineStoreImagesWith is the same, then the workspace-side images phase 1 built (qits-889) —
// the bases, the workspace images, the projects daemons and the agents, at their pinned versions.
// Java: storeImages(runnerVersion, workspace).
func pipelineStoreImagesWith(runnerVersion string, workspace []pipelineStoreImage) []pipelineStoreImage {
	images := []pipelineStoreImage{}
	for _, name := range SeedStepImages {
		images = append(images, pipelineStoreImage{"qits/build-images/" + name, "latest"})
	}
	// Every qits-release step runs in it (qits-4061).
	images = append(images, pipelineStoreImage{SeedReleaseToolsImage, "latest"})
	images = append(images, pipelineStoreImage{SeedSystemRunnerImage, runnerVersion})
	return append(images, workspace...)
}

// imagesPublish is THE STEP IMAGES AND THE RUNNER IMAGE, PUSHED INTO THE STORE — because a run is
// refused until the store answers for them.
//
// A bootstrap builds qits/build-images/*:latest on the host daemon and tags them under the
// registry host, which used to be enough: a step's docker run found the image locally and pulled
// nothing. qits-release pins the image of each step by its digest in the store, so a store that
// has never seen the tag is a step that never starts. So the images go into the store here, before
// the first request is opened. The ones a qits-release step really runs in are
// qits/build-images/release-tools:latest and, below it, ci-slot:latest (qits-4061); the others
// ride along for the recipes that name them.
//
// THE TARGET'S RUNNER IMAGE RIDES WITH THEM FOR A DIFFERENT REASON: nothing pins it, but a runner
// told to upgrade pulls <registry>/<runner image>:<version>, and the version this boot built is
// the one a store of a fresh platform would otherwise not hold.
//
// SO DO THE WORKSPACE-SIDE IMAGES PHASE 1 BUILT (qits-889, qits-4214), and they are addressed the
// runner's way — qits/<image>:<release version>: qits/workspace at the versions qits-workspaces,
// qits-projects and qits-system pin, which a target on another host pulls; and what they are built
// on, qits/workspace-base, qits/build-images/node-browser-base and the CLI's
// qits/qits-platform-access-mcp-service, which phase 4's release builds of those images start FROM
// through the registry.
//
// PUSHED BY THE HOST'S DAEMON, THROUGH THE EDGE, to registry.qits.<domain> — the path a release
// step's own push takes, and the only registry name there is. That is why this phase sits after
// registry-ready, which proves that name serves its real certificate (a push before it is refused,
// pipelineRequireRegistryCertificate), and why a push leaves the local image knowing the digest
// the store will answer: the target finds the pinned reference on the host and pulls nothing.
//
// THE CREDENTIAL IS THE PUBLISHING ONE — the bootstrap-publish client this boot commissioned at
// the idp — as the client id and secret docker's token dance presents to the edge in HTTP Basic
// (the edge validates that pair at the idp and hands docker a bearer), in a config.json for
// registry.qits.<domain> in a directory of this phase's own — 0700, named with --config and gone
// before the phase ends. The daemon's own config is nobody's to write: a login there would outlive
// the boot and serve every docker user of the host.
//
// WHAT THE STORE ALREADY HOLDS IS LEFT ALONE, one image at a time. That is every rerun, and it is
// what keeps a re-bootstrap of a live platform from writing a seed build over a released :latest.
func (p *pipelinePhases) imagesPublish() engine.Phase {
	b := p.boot
	return engine.Phase{ID: "images-publish",
		Title: "push the step, runner and workspace images into the registry",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			if err := pipelineRequireRegistryCertificate(b); err != nil {
				return err
			}
			registryHost, err := b.RegistryHost()
			if err != nil {
				return err
			}
			seed := newSeedPhases(b)
			runnerVersion, err := seedSystemRunnerVersion(b)
			if err != nil {
				return err
			}
			workspace, err := seed.workspaceStoreImages(ctx)
			if err != nil {
				return err
			}
			images := pipelineStoreImagesWith(runnerVersion, workspace)
			// The platform works without it, so a warning: the release that pulls it fails.
			unprovided, err := seed.unprovidedImages(ctx)
			if err != nil {
				return err
			}
			for _, image := range unprovided {
				pc.Warn(image + " is an image this boot does not put into the store")
			}
			missing := []pipelineStoreImage{}
			for _, image := range images {
				held, err := b.Artifacts.ImagePublished(ctx, image.Repository, image.Tag)
				if err != nil {
					return err
				}
				state := "to push"
				if held {
					state = "held"
				}
				pc.Log("  " + image.Repository + ":" + image.Tag + " — " + state)
				if !held {
					missing = append(missing, image)
				}
			}
			if len(missing) == 0 {
				return engine.Skip("the registry holds all " + strconv.Itoa(len(images)) + " images")
			}
			for _, image := range missing {
				if !b.Docker.ImageExists(ctx, image.reference(registryHost)) {
					return errors.New(image.reference(registryHost) + " is neither " +
						"in the registry nor on this host — rerun without QITS_SKIP_BUILD")
				}
			}
			references := make([]string, 0, len(missing))
			for _, image := range missing {
				references = append(references, image.reference(registryHost))
			}
			if err := p.pushImages(ctx, pc, registryHost, references); err != nil {
				return err
			}
			pc.Note(strconv.Itoa(len(missing)) + " pushed")
			return nil
		}}
}

// pushImages is each reference pushed by the host's daemon with the publishing credential, in a
// config.json of a 0700 directory this call makes and removes — see imagesPublish, whose rules
// both pushing phases keep. Java: the private push(ctx, registryHost, references).
func (p *pipelinePhases) pushImages(ctx context.Context, pc engine.PhaseContext, registryHost string,
	references []string) (err error) {
	b := p.boot
	if err := pipelineRequireRegistryCertificate(b); err != nil {
		return err
	}
	pair, err := b.PublishPair(ctx, pc)
	if err != nil {
		return err
	}
	// MkdirTemp is 0700: the file it holds is a credential.
	config, err := os.MkdirTemp("", "qits-docker-push-")
	if err != nil {
		return err
	}
	defer func() {
		removeErr := os.Remove(filepath.Join(config, "config.json"))
		if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) && err == nil {
			err = removeErr
		}
		if removeErr := os.Remove(config); removeErr != nil && err == nil {
			err = removeErr
		}
	}()
	if err := os.WriteFile(filepath.Join(config, "config.json"), []byte(seedDockerConfigJSON(
		[]string{registryHost}, pair.ClientID, pair.Secret)), 0o600); err != nil {
		return err
	}
	for _, reference := range references {
		pc.Status("pushing " + reference)
		push, err := pipelinePushCommand(config, reference, pair)
		if err != nil {
			return err
		}
		if err := Must(b.Docker.Run(ctx, push, pc.Log), "the push of "+reference+" failed"); err != nil {
			return err
		}
	}
	return nil
}

// pipelineRequireRegistryCertificate is THE HOLD EVERY PUSH PASSES THROUGH. No push is made until
// registry-ready has proved registry.qits.<domain> over a trusted certificate; a phase that got
// here without it — a plan reordered, a placeholder still served — stops rather than pushing.
func pipelineRequireRegistryCertificate(b *Boot) error {
	if !b.RegistryCertificateProven() {
		host, err := b.RegistryHost()
		if err != nil {
			return err
		}
		return errors.New("no push before " + host +
			" serves a certificate this host trusts: registry-ready has not passed, so " +
			"the edge holds only its placeholder (or nothing) for that name. The push " +
			"waits for the real certificate — rerun once registry-ready passes")
	}
	return nil
}

// pipelineSeedStoreImage is the seed image of one application as the deployer pulls it:
// qits/<application> at the release tag — qits-deployments' ImageRefs convention, which a release
// run meets by publishing exactly that, and which this phase meets by tagging the seed build so.
func pipelineSeedStoreImage(name, version string) pipelineStoreImage {
	return pipelineStoreImage{"qits/" + model.Application(name), version}
}

// seedImagesPublish is THE SEED IMAGES, INTO THE STORE AT THEIR REAL RELEASE TAG — so the deployer
// can put them live before the first build.
//
// A deployment is <registry>/qits/<application>:<version> and nothing else: the deployer derives
// the reference from the version it is handed, reads the spec at that tag, and pulls. The
// seed-deploy-* phases hand it each model.SeedDeployed application at its newest release, so that
// image has to be in the store under that tag — and on a cold platform the only build of it there
// is, is the seed's qits/<name>:latest, built from the tree the sources phase stood at that same
// tag.
//
// THE VERSION IS THE REAL ONE, never a stand-in. The deployer reads deployments.yml at
// refs/tags/<version>, and a tag that is not there deploys the defaults: no resources, no host
// labels.
//
// THE SEED CONTENT UNDER A RELEASED TAG IS TEMPORARY, AND THE TRAIN IS WHAT REPLACES IT. The
// train's release request of each of these repositories publishes and deploys a NEW version
// (qits-4061). See release.
//
// WHAT THE STORE ALREADY HOLDS IS LEFT ALONE, as imagesPublish leaves it: that is every rerun and
// every live platform, where the tag holds what a release run published, and writing a seed build
// over it would be writing a placeholder over a release.
//
// Inside the publish half of the boot, BEFORE daemon-publish: it presents the publishing
// credential, which is handed back straight after the last publish.
func (p *pipelinePhases) seedImagesPublish() engine.Phase {
	b := p.boot
	return engine.Phase{ID: "seed-images-publish",
		Title: "push the seed images into the registry at their release tag",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			if err := pipelineRequireRegistryCertificate(b); err != nil {
				return err
			}
			registryHost, err := b.RegistryHost()
			if err != nil {
				return err
			}
			type entry struct {
				name  string
				image pipelineStoreImage
			}
			missing := []entry{}
			held := 0
			for _, name := range model.SeedDeployed {
				version := model.NewestRelease(b.Git.TagsNewestFirst(ctx, b.State.RepoDir(name), "main"))
				if strings.TrimSpace(version) == "" {
					// The seed deploy says so and passes it by: there is no version to deploy.
					pc.Log("  " + model.Repo(name) + " has no release tag reachable from " +
						"main — nothing to push")
					continue
				}
				image := pipelineSeedStoreImage(name, version)
				// 404 AND NOTHING ELSE is "not there". Every other answer is a store that did not
				// say, and pushing on it would be pushing a seed build over whatever a release run
				// put under that tag — a placeholder written over a live platform's release.
				answer, err := b.Artifacts.Image(ctx, image.Repository, image.Tag)
				if err != nil {
					return err
				}
				if !answer.OK() && answer.Status != 404 {
					return errors.New("the registry did not say whether it holds " +
						image.Repository + ":" + image.Tag + " — " + answer.Describe() +
						". Nothing is pushed over a tag the store may hold; rerun")
				}
				inStore := answer.OK()
				state := "to push from qits/" + name + ":latest"
				if inStore {
					state = "held"
				}
				pc.Log("  " + image.Repository + ":" + image.Tag + " — " + state)
				if inStore {
					held++
				} else {
					missing = append(missing, entry{name, image})
				}
			}
			if len(missing) == 0 {
				return engine.Skip("the registry holds all " + strconv.Itoa(held) + " seed-deployed images")
			}
			for _, m := range missing {
				if !b.Docker.ImageExists(ctx, pipelineSeedImageTag(m.name)) {
					return errors.New(m.image.reference(registryHost) +
						" is not in the registry and " + pipelineSeedImageTag(m.name) + " is not on " +
						"this host — rerun without QITS_SKIP_BUILD")
				}
			}
			references := []string{}
			for _, m := range missing {
				reference := m.image.reference(registryHost)
				if err := Must(b.Docker.Tag(ctx, pipelineSeedImageTag(m.name), reference, pc.Log),
					"tagging "+pipelineSeedImageTag(m.name)+" as "+reference+" failed"); err != nil {
					return err
				}
				references = append(references, reference)
			}
			if err := p.pushImages(ctx, pc, registryHost, references); err != nil {
				return err
			}
			pc.Note(strconv.Itoa(len(references)) + " pushed, " + strconv.Itoa(held) + " held")
			return nil
		}}
}

// pipelineSeedImageTag is the seed build of one application, as SeedPhases.seedImage tags it.
func pipelineSeedImageTag(name string) string {
	return "qits/" + name + ":latest"
}

// pipelinePushCommand is one push. The credential is a file the command names and never an
// argument, so there is nothing on this line to hide — it is masked all the same, against the day
// docker quotes a config back in an error. A zero pair (Java: null) masks nothing.
func pipelinePushCommand(config, reference string, pair api.Pair) (*proc.Cmd, error) {
	argv, err := docker.Argv{Binary: platform.DockerBin}.Push(config, reference)
	if err != nil {
		return nil, err
	}
	push := proc.CmdOf(argv).WithTimeout(30 * time.Minute)
	if pair.Secret != "" {
		push.Mask(pair.Secret).Mask(seedDockerAuth(pair.ClientID, pair.Secret))
	}
	return push, nil
}

// PipelineQitsCliDaemon is the name the qits binary is published under in the store's daemon
// area. Java: PipelinePhases.QITS_CLI_DAEMON.
const PipelineQitsCliDaemon = "qits-platform-access-cli"

// daemonPublish is THE LAST PUBLISH OF THE BOOT: the qits binaries into the store's daemon area, and
// the nodes' agent beside them (qits-5767), which nodes-control offers to machines that join later.
// Like store-seed and the image pushes above it, it meets the stack's store, gated where the
// machine gate is on. It presents the publishing credential store-seed commissioned — the same
// commission, minted afresh — and the phase below hands that credential back. It published the
// qits-ci-daemon binary too until qits-ci left the seed (qits-4058).
func (p *pipelinePhases) daemonPublish() engine.Phase {
	return engine.Phase{ID: "daemon-publish", Title: "publish the qits binaries and the nodes' agent to the registry",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			cli, err := p.publishCliBinaries(ctx, pc)
			if err != nil {
				return err
			}
			agent, err := p.publishNodesAgent(ctx, pc)
			if err != nil {
				return err
			}
			if cli+agent == 0 {
				return engine.Skip("every qits binary and the nodes' agent are already published")
			}
			pc.Note(strconv.Itoa(cli) + " qits binaries, " + strconv.Itoa(agent) + " files of the nodes' agent")
			return nil
		}}
}

// publishCliBinaries is THE qits BINARIES phase 1 built for the workspace bases (qits-889), at
// artifacts/daemons/qits-platform-access-cli/<version>. A workstation installs from there. HEAD
// before PUT; a version the store holds is left alone. It answers how many were published.
func (p *pipelinePhases) publishCliBinaries(ctx context.Context, pc engine.PhaseContext) (int, error) {
	b := p.boot
	cli := 0
	seed := newSeedPhases(b)
	workspace, err := seed.workspaceImages(ctx)
	if err != nil {
		return 0, err
	}
	for _, version := range workspace.Cli {
		published, err := p.publishFile(ctx, pc, PipelineQitsCliDaemon, version, "the qits binary", seed.cliBinary(version))
		if err != nil {
			return cli, err
		}
		if published {
			cli++
		}
	}
	return cli, nil
}

// publishNodesAgent is the files of the nodes' agent at nodes-control's release version, on the same
// terms. It answers how many were published.
func (p *pipelinePhases) publishNodesAgent(ctx context.Context, pc engine.PhaseContext) (int, error) {
	seed := newSeedPhases(p.boot)
	version := seed.nodesControlVersion(ctx)
	if version == "" {
		pc.Log("  " + model.Repo(model.NodesControl) + " has no release tag reachable from main — no agent to publish")
		return 0, nil
	}
	count := 0
	for _, file := range seedAgentFiles {
		published, err := p.publishFile(ctx, pc, file.name, version, "the nodes' agent", seed.agentFile(version, file.name))
		if err != nil {
			return count, err
		}
		if published {
			count++
		}
	}
	return count, nil
}

// publishFile is one file at artifacts/daemons/<daemon>/<version>, unless the store holds it. It
// answers whether it was published.
func (p *pipelinePhases) publishFile(ctx context.Context, pc engine.PhaseContext, daemon, version, what, file string) (bool, error) {
	b := p.boot
	published, err := b.Artifacts.DaemonPublished(ctx, daemon, version)
	if err != nil {
		return false, err
	}
	if published {
		pc.Log("  " + daemon + " " + version + " already published")
		return false, nil
	}
	if info, err := os.Stat(file); err != nil || !info.Mode().IsRegular() {
		return false, errors.New(what + " " + version + " is neither on " +
			"disk (" + file + ") nor published — rerun without QITS_SKIP_BUILD")
	}
	authorization, err := b.PublishAuthorization(ctx, pc)
	if err != nil {
		return false, err
	}
	answer := b.Artifacts.PublishDaemon(ctx, daemon, version, file, authorization)
	if answer.Status != 201 {
		return false, errors.New(daemon + " " + version + " publish answered " + answer.Describe())
	}
	pc.Log("  published " + daemon + " " + version)
	return true, nil
}

// publishCredentialRelease is THE PUBLISH PHASE IS OVER, SO THE PUBLISHING IDENTITY GOES BACK.
//
// Only CI may publish to qits-artifacts (user ruling 2026-09-13). The bootstrap holds the one
// exception and holds it for minutes: it commissions itself a bootstrap-publish credential the
// first time it publishes and hands it back HERE, immediately after the daemon binary — the last
// publish this program makes. Everything below this phase is a push, a deployment or a read, and
// the store's own publishes from here on are release runs, which is the ruling's whole point.
//
// IT IS NOT THE ONLY PLACE THE CREDENTIAL IS HANDED BACK, AND MUST NOT BE. A publish that FAILED
// is exactly when a leaked publishing identity would be left standing, and a failed phase means
// this one never runs — so Boot.RunPhases calls the same idempotent hand-back whatever happens.
// This phase is what makes the lifetime short on a boot that is going well; the deferred hand-back
// is what makes it bounded on one that is not.
func (p *pipelinePhases) publishCredentialRelease() engine.Phase {
	b := p.boot
	return engine.Phase{ID: "publish-credential-release",
		Title: "hand the bootstrap's publishing credential back to the idp",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			outcome := b.ReleasePublishCredential(ctx)
			if outcome == "" {
				return engine.Skip("this run commissioned no publishing credential")
			}
			pc.Log("  " + outcome)
			pc.Note("handed back")
			return nil
		}}
}
