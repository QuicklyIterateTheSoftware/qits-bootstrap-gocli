package phases

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

func nodeSetupBoot(t *testing.T, hostName string, http *apitest.Canned) (*Boot, string) {
	t.Helper()
	temp := t.TempDir()
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		if len(argv) >= 2 && argv[0] == "docker" && argv[1] == "info" {
			return proctest.OK(hostName)
		}
		return proctest.OK()
	})
	b := testBoot(t, map[string]string{
		"QITS_DOMAIN":             "qits-dev.eu",
		"QITS_PUBLIC_IP":          "203.0.113.7",
		"QITS_POLL_INTERVAL":      "1ms",
		"QITS_EDGE_READY_TIMEOUT": "2s",
	}, runner, http)
	b.State.WrapperDir = temp
	b.State.BootstrapClientID, b.State.BootstrapSecret = "prod-qits-bootstrap", "boot"
	b.hostMemory = func() int64 { return 16 << 30 }
	bootTestMints(http, b.Config.IdpDialURL(), 20)
	return b, filepath.Join(temp, platform.BootstrapStateFileName)
}

func TestNodeLocalhostColdCreateAndWarmAdopt(t *testing.T) {
	ctx := context.Background()
	http := apitest.New().
		Answer("GET http://prod-nodes-control:8080/nodes/api/nodes", 200, `[]`).
		Answer("POST http://prod-nodes-control:8080/nodes/api/nodes", 201,
			`{"id":"00000000-0000-4000-8000-000000000001","target":"buildbox","name":"buildbox"}`)
	b, stateFile := nodeSetupBoot(t, "BuildBox.example.org", http)

	if err := newPipelinePhases(b).localhostNode().Action(ctx, &recorder{}); err != nil {
		t.Fatal(err)
	}
	if b.State.TargetID != "00000000-0000-4000-8000-000000000001" || b.State.TargetName != "buildbox" {
		t.Fatalf("state = %q / %q", b.State.TargetID, b.State.TargetName)
	}
	raw, err := os.ReadFile(stateFile)
	if err != nil || !strings.Contains(string(raw), "LOCALHOST_TARGET_ID=00000000-0000-4000-8000-000000000001") {
		t.Fatalf("state file %q (%v)", raw, err)
	}

	// Warm rerun: recorded id matches an existing node, so POST /api/nodes is not called.
	http2 := apitest.New().
		Answer("GET http://prod-nodes-control:8080/nodes/api/nodes", 200,
			`[{"id":"00000000-0000-4000-8000-000000000001","target":"renamed-box","name":"renamed-box","joinedAt":"2026-01-01T00:00:00Z","lastContactAt":"2026-01-01T00:00:00Z"}]`)
	b2, stateFile2 := nodeSetupBoot(t, "other-host", http2)
	if err := os.WriteFile(stateFile2, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := newPipelinePhases(b2).localhostNode().Action(ctx, &recorder{}); err != nil {
		t.Fatal(err)
	}
	if b2.State.TargetID != "00000000-0000-4000-8000-000000000001" || b2.State.TargetName != "renamed-box" {
		t.Fatalf("warm state = %q / %q", b2.State.TargetID, b2.State.TargetName)
	}
	if slices.Contains(http2.Calls, "POST http://prod-nodes-control:8080/nodes/api/nodes") {
		t.Errorf("warm rerun called CreateNode: %v", http2.Calls)
	}
}

func TestNodeLocalhostCrashWindowAdoptsUnusedNode(t *testing.T) {
	ctx := context.Background()
	http := apitest.New().
		Answer("GET http://prod-nodes-control:8080/nodes/api/nodes", 200,
			`[{"id":"00000000-0000-4000-8000-000000000009","target":"buildbox","name":"buildbox","joinedAt":null,"lastContactAt":null}]`)
	b, stateFile := nodeSetupBoot(t, "buildbox", http)

	if err := newPipelinePhases(b).localhostNode().Action(ctx, &recorder{}); err != nil {
		t.Fatal(err)
	}
	if b.State.TargetID != "00000000-0000-4000-8000-000000000009" {
		t.Fatalf("TargetID = %q", b.State.TargetID)
	}
	raw, err := os.ReadFile(stateFile)
	if err != nil || !strings.Contains(string(raw), "LOCALHOST_TARGET_ID=00000000-0000-4000-8000-000000000009") {
		t.Fatalf("state file %q (%v)", raw, err)
	}
}

func TestNodeLocalhostRefusesTooSmallHostOrInvalidName(t *testing.T) {
	ctx := context.Background()
	http := apitest.New().Answer("GET http://prod-nodes-control:8080/nodes/api/nodes", 200, `[]`)
	b, _ := nodeSetupBoot(t, "buildbox", http)
	b.hostMemory = func() int64 { return 8 << 30 }
	if err := newPipelinePhases(b).localhostNode().Action(ctx, &recorder{}); err == nil || !strings.Contains(err.Error(), "too small") {
		t.Fatalf("small host: %v", err)
	}

	b2, _ := nodeSetupBoot(t, "bad_host", http)
	if err := newPipelinePhases(b2).localhostNode().Action(ctx, &recorder{}); err == nil || !strings.Contains(err.Error(), "QITS_TARGET_NAME") {
		t.Fatalf("bad name: %v", err)
	}
}

func TestNodeMirrorSwitchesToAgentAndWaitsUntilServing(t *testing.T) {
	ctx := context.Background()
	const id = "00000000-0000-4000-8000-000000000001"
	const url = "http://prod-nodes-control:8080/nodes/api/nodes/" + id + "/mirror"
	polls := 0
	http := apitest.New().
		AnswerWith("GET "+url, func() api.Response {
			polls++
			switch polls {
			case 1:
				return api.Response{Status: 200, Body: `{"manager":"runner","reported":{"manager":"runner","state":"serves","serves":{"git":true,"packages":true,"images":true}}}`}
			case 2:
				return api.Response{Status: 200, Body: `{"manager":"agent","reported":{"manager":"agent","state":"starting","serves":{"git":true,"packages":false,"images":false}}}`}
			default:
				return api.Response{Status: 200, Body: `{"manager":"agent","reported":{"manager":"agent","state":"serves","serves":{"git":true,"packages":true,"images":true}}}`}
			}
		}).
		Answer("PUT "+url, 200, `{"manager":"agent"}`)
	b, _ := nodeSetupBoot(t, "buildbox", http)
	b.State.TargetID, b.State.TargetName = id, "buildbox"

	if err := newPipelinePhases(b).nodeMirror().Action(ctx, &recorder{}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(http.Calls, "PUT "+url) {
		t.Errorf("did not switch mirror to agent: %v", http.Calls)
	}
	if polls < 3 {
		t.Errorf("polls = %d, want >= 3", polls)
	}
}

func TestNodeAllotmentsConfiguresMissingAndPreservesExisting(t *testing.T) {
	ctx := context.Background()
	const id = "00000000-0000-4000-8000-000000000001"
	const listURL = "GET http://prod-nodes-control:8080/nodes/api/allotments?node=" + id
	http := apitest.New().
		Answer(listURL, 200, `[{"service":"prod-qits-release","percent":70}]`).
		Answer("PUT http://prod-nodes-control:8080/nodes/api/nodes/"+id+"/allotments/prod-qits-deployments-goservice", 200, `{}`).
		Answer("PUT http://prod-nodes-control:8080/nodes/api/nodes/"+id+"/allotments/prod-qits-workspaces-goservice", 200, `{}`)
	b, _ := nodeSetupBoot(t, "buildbox", http)
	b.State.TargetID, b.State.TargetName = id, "buildbox"

	if err := newPipelinePhases(b).nodeAllotments().Action(ctx, &recorder{}); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(http.Calls, "PUT http://prod-nodes-control:8080/nodes/api/nodes/"+id+"/allotments/prod-qits-release") {
		t.Errorf("overwrote existing release allotment: %v", http.Calls)
	}
	if !slices.Contains(http.Calls, "PUT http://prod-nodes-control:8080/nodes/api/nodes/"+id+"/allotments/prod-qits-deployments-goservice") ||
		!slices.Contains(http.Calls, "PUT http://prod-nodes-control:8080/nodes/api/nodes/"+id+"/allotments/prod-qits-workspaces-goservice") {
		t.Errorf("did not set missing allotments: %v", http.Calls)
	}

	// Warm rerun when all 3 exist: skips and makes no PUTs.
	http2 := apitest.New().Answer(listURL, 200,
		`[{"service":"prod-qits-release","percent":70},{"service":"prod-qits-deployments-goservice","percent":30},{"service":"prod-qits-workspaces-goservice","percent":20}]`)
	b2, _ := nodeSetupBoot(t, "buildbox", http2)
	b2.State.TargetID, b2.State.TargetName = id, "buildbox"
	if _, skipped := engine.IsSkip(newPipelinePhases(b2).nodeAllotments().Action(ctx, &recorder{})); !skipped {
		t.Fatal("warm rerun with all allotments present did not skip")
	}
}

func TestPlacementNodesSetsWhenEmptyAndPreservesUserList(t *testing.T) {
	ctx := context.Background()
	const url = "http://prod-qits-release:8080/release/api/placement-nodes"
	puts := 0
	http := apitest.New().
		Answer("GET "+url, 200, `{"nodes":[]}`).
		AnswerWith("PUT "+url, func() api.Response {
			puts++
			if puts == 1 {
				return api.Response{Status: 503, Body: `{"code":"NODES_UNAVAILABLE"}`}
			}
			return api.Response{Status: 200, Body: `{"nodes":[{"name":"buildbox","position":1}]}`}
		})
	b, _ := nodeSetupBoot(t, "buildbox", http)
	b.State.TargetID, b.State.TargetName = "00000000-0000-4000-8000-000000000001", "buildbox"

	if err := newPipelinePhases(b).placementNodes().Action(ctx, &recorder{}); err != nil {
		t.Fatal(err)
	}
	if puts != 2 {
		t.Errorf("puts = %d, want 2 (1 retry after 503)", puts)
	}

	// Warm rerun: user already configured placement nodes -> untouched, skips.
	http2 := apitest.New().Answer("GET "+url, 200, `{"nodes":[{"name":"other-node","position":1}]}`)
	b2, _ := nodeSetupBoot(t, "buildbox", http2)
	b2.State.TargetID, b2.State.TargetName = "00000000-0000-4000-8000-000000000001", "buildbox"
	if _, skipped := engine.IsSkip(newPipelinePhases(b2).placementNodes().Action(ctx, &recorder{})); !skipped {
		t.Fatal("warm rerun with non-empty placement nodes did not skip")
	}
	if slices.Contains(http2.Calls, "PUT "+url) {
		t.Errorf("warm rerun overwrote user placement nodes: %v", http2.Calls)
	}
}
