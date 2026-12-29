package phases

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-integrations-golib/docker"
)

// THE PROGRAM OF THE NODES' AGENT, FROM THE BUILD OF nodes-control (qits-5767). Both come from one
// Dockerfile and one tree, so both carry the same build mark: nodes-control offers only the agent
// with its own mark, and an agent with another one would be replaced right after the join.

// seedAgentFile is one file of the agent's release: the name it is published under in the store's
// daemon area (nodes-control-goservice's .config/qits/release.yml) and its path in the target
// `binary` of the Dockerfile.
type seedAgentFile struct{ name, path string }

// seedAgentFiles is IN THE ORDER THEY ARE PUBLISHED: the join script names the two programs above
// it, so the newest script never names one that is not there.
var seedAgentFiles = []seedAgentFile{
	{"nodes-agent-linux-amd64", "/amd64/out/nodes-agent"},
	{"nodes-agent-linux-arm64", "/arm64/out/nodes-agent"},
	{"nodes-join", "/join/out/nodes-join"},
}

// agentFile is where a file of the agent of one version is kept between its build and its uses.
func (s *seedPhases) agentFile(version, name string) string {
	return filepath.Join(s.boot.State.WrapperDir, ".qits-bootstrap", "nodes-agent", version, name)
}

// nodesControlVersion is nodes-control's newest release, "" while it has none.
func (s *seedPhases) nodesControlVersion(ctx context.Context) string {
	return strings.TrimSpace(model.NewestRelease(
		s.boot.Git.TagsNewestFirst(ctx, s.boot.State.RepoDir(model.NodesControl), "main")))
}

// nodesAgent builds the agent's files from the Dockerfile that has just built nodes-control's seed
// image, out of the same tree, and copies them out. The files of a version are always the same, so
// those that are here already stay.
func (s *seedPhases) nodesAgent(ctx context.Context, pc engine.PhaseContext, repo, dockerfile string) error {
	b := s.boot
	version := s.nodesControlVersion(ctx)
	held := true
	for _, file := range seedAgentFiles {
		held = held && seedRegularFile(s.agentFile(version, file.name))
	}
	if held {
		pc.Log("  the nodes' agent " + version + " — " + filepath.Dir(s.agentFile(version, "x")) + ": held")
		return nil
	}
	origin := model.Repo(model.NodesControl) + "/" + model.DockerfilePath(model.NodesControl)
	if _, err := platform.SeedRequireStage(dockerfile, origin, "binary"); err != nil {
		return err
	}
	pc.Status("building the nodes' agent " + version)
	tag := seedImage("qits-seed/nodes-agent", version)
	if err := Must(b.Docker.BuildSeedImage(ctx, tag, dockerfile, repo, []string{"QITS_VERSION=" + version},
		seedVolumeContexts(), nil, "", "binary", pc.Log), "the build of the nodes' agent "+version+" failed"); err != nil {
		return err
	}
	// FROM scratch with the files in it, like the qits binary's: created, never started.
	argv, err := platform.DockerHostRunArgv(docker.HostRunCreatedSpec(tag).Args(seedAgentFiles[0].path).Build())
	if err != nil {
		return err
	}
	created := b.Docker.Run(ctx, proc.CmdOf(argv), pc.Log)
	if err := Must(created, "creating a container of "+tag+" failed"); err != nil {
		return err
	}
	if len(created.Captured) == 0 {
		return errors.New("creating a container of " + tag + " printed no container id")
	}
	cid := strings.TrimSpace(created.Captured[len(created.Captured)-1])
	defer b.Docker.RemoveContainer(context.WithoutCancel(ctx), cid, nil)
	for _, file := range seedAgentFiles {
		out := s.agentFile(version, file.name)
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		// Under its name only once it is whole: a rerun takes what is there.
		if err := Must(b.Docker.CopyOut(ctx, cid, file.path, out+".part", 5*time.Minute, pc.Log),
			"copying "+file.name+" out failed"); err != nil {
			return err
		}
		if err := os.Rename(out+".part", out); err != nil {
			return err
		}
	}
	return nil
}
