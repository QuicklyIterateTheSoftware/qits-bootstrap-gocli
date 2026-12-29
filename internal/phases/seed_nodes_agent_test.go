package phases

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// THE NODES' AGENT, built beside nodes-control and published (qits-5767).

const seedAgentRelease = "2026.1229.10101"

func seedAgentBoot(t *testing.T, http api.Requester) (*Boot, *proctest.Scripted) {
	t.Helper()
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		line := strings.Join(argv, " ")
		switch {
		case strings.Contains(line, " tag --list"):
			return proctest.OK(seedAgentRelease)
		case strings.HasPrefix(line, "docker create"):
			return proctest.OK("the-container")
		case strings.HasPrefix(line, "docker cp"):
			if err := os.WriteFile(argv[len(argv)-1], []byte("a program"), 0o755); err != nil {
				t.Error(err)
			}
		}
		return proctest.OK()
	})
	b := testBoot(t, map[string]string{"QITS_MACHINE_AUTH": "0"}, runner, http)
	b.State.WrapperDir, b.State.SrcDir = t.TempDir(), t.TempDir()
	return b, runner
}

func TestSeedTheNodesAgentIsBuiltFromTheTreeOfNodesControlOnce(t *testing.T) {
	b, runner := seedAgentBoot(t, nil)
	const dockerfile = "FROM a AS build\nFROM scratch AS binary\n"
	s := newSeedPhases(b)

	if err := s.nodesAgent(context.Background(), &recorder{}, "/tree", dockerfile); err != nil {
		t.Fatal(err)
	}
	lines := runner.Lines()
	build := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, " build ") })
	if build < 0 || !strings.Contains(lines[build], "QITS_VERSION="+seedAgentRelease) ||
		!strings.Contains(lines[build], "target=binary") || !strings.Contains(lines[build], "-v /tree:/ctx:ro") {
		t.Errorf("built with %q", lines)
	}
	for _, file := range seedAgentFiles {
		if !seedRegularFile(s.agentFile(seedAgentRelease, file.name)) {
			t.Errorf("no %s", file.name)
		}
	}
	if !slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, "docker rm") && strings.HasSuffix(l, "the-container") }) {
		t.Errorf("the container stays: %q", lines)
	}
	for _, line := range lines {
		// A copy that breaks off must not look like the file.
		if strings.HasPrefix(line, "docker cp") && !strings.HasSuffix(line, ".part") {
			t.Errorf("%s", line)
		}
	}
	// Again: they are here. One missing, as after a broken-off copy: all are made again.
	if err := s.nodesAgent(context.Background(), &recorder{}, "/tree", dockerfile); err != nil {
		t.Fatal(err)
	}
	count := func() int {
		return len(slices.DeleteFunc(runner.Lines(), func(l string) bool { return !strings.Contains(l, " build ") }))
	}
	if count() != 1 {
		t.Errorf("built %d times", count())
	}
	if err := os.Remove(s.agentFile(seedAgentRelease, "nodes-join")); err != nil {
		t.Fatal(err)
	}
	if err := s.nodesAgent(context.Background(), &recorder{}, "/tree", dockerfile); err != nil || count() != 2 {
		t.Errorf("%v, built %d times", err, count())
	}
	// A Dockerfile without the target is named before Docker is asked.
	other, asked := seedAgentBoot(t, nil)
	if err := newSeedPhases(other).nodesAgent(context.Background(), &recorder{}, "/tree", "FROM a AS build\n"); err == nil ||
		!strings.Contains(err.Error(), "binary") || slices.ContainsFunc(asked.Lines(), func(l string) bool { return strings.HasPrefix(l, "docker") }) {
		t.Errorf("without the target: %v", err)
	}
}

func TestPipelineTheNodesAgentIsPublishedItsJoinScriptLastAndNeverTwice(t *testing.T) {
	http := pipelineCommissioning(apitest.New())
	b, _ := seedAgentBoot(t, http)
	b.State.BootstrapClientID, b.State.BootstrapSecret = "prod-qits-bootstrap", "boot"
	base := b.Artifacts.Base() + "/daemons/"
	held := map[string]bool{"nodes-agent-linux-amd64": true}
	for _, file := range seedAgentFiles {
		url := base + file.name + "/" + seedAgentRelease
		http.AnswerWith("HEAD "+url, func() api.Response {
			if held[file.name] {
				return api.Response{Status: 200}
			}
			return api.Response{Status: 404}
		})
		http.AnswerWith("PUT "+url, func() api.Response { held[file.name] = true; return api.Response{Status: 201} })
	}
	p := newPipelinePhases(b)
	if n, err := p.publishNodesAgent(context.Background(), &recorder{}); err == nil || n != 0 ||
		!strings.Contains(err.Error(), "rerun without QITS_SKIP_BUILD") {
		t.Errorf("nothing on disk: %d, %v", n, err)
	}
	for _, file := range seedAgentFiles {
		seedImgWrite(t, newSeedPhases(b).agentFile(seedAgentRelease, file.name), "a program")
	}
	http.Calls = nil
	if n, err := p.publishNodesAgent(context.Background(), &recorder{}); err != nil || n != 2 {
		t.Errorf("published %d, %v", n, err)
	}
	var puts []string
	for _, call := range http.Calls {
		if strings.HasPrefix(call, "PUT ") {
			puts = append(puts, call)
		}
	}
	if want := []string{"PUT " + base + "nodes-agent-linux-arm64/" + seedAgentRelease,
		"PUT " + base + "nodes-join/" + seedAgentRelease}; !slices.Equal(puts, want) {
		t.Errorf("put %q", puts)
	}
	if n, err := p.publishNodesAgent(context.Background(), &recorder{}); err != nil || n != 0 {
		t.Errorf("a rerun published %d, %v", n, err)
	}
}
