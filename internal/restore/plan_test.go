package restore

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBuildPlanOrdersThreeStagesAndExcludesArtifactsAndRawDB(t *testing.T) {
	t0 := time.Date(2026, 12, 30, 2, 0, 0, 0, time.UTC)
	snaps := []Snapshot{
		// Older run should be ignored when newer complete run exists.
		{ID: "old-gh", CreatedAt: t0.Add(-24 * time.Hour), RunID: "run-old", ProjectSlug: "qits", Component: "qits/qits-githost", Kind: KindDirectory, DirName: "data", Paths: []string{"/srv/qits/qits-githost/data"}},
		{ID: "old-db", CreatedAt: t0.Add(-24 * time.Hour), RunID: "run-old", ProjectSlug: "qits", Component: "qits/qits-deployments", Kind: KindDatabase, ItemName: "qits_deployments"},

		// Newer run with githost, multiple DBs across projects, directories (using both canonical
		// kind:directory and legacy kind:files), and excluded components — including live
		// `<project>/<component>` tags as emitted by qits-orchestrator-goservice.
		{ID: "snap-gh", CreatedAt: t0.Add(1 * time.Minute), RunID: "run-new", ProjectSlug: "qits", Component: "qits/qits-githost", Kind: KindDirectory, DirName: "data", ItemName: "data", Paths: []string{"/srv/qits/qits-githost/data"}},
		{ID: "snap-db-dep", CreatedAt: t0, RunID: "run-new", ProjectSlug: "qits", Component: "qits/qits-deployments", Kind: KindDatabase, ItemName: "qits_deployments"},
		{ID: "snap-db-rel", CreatedAt: t0, RunID: "run-new", ProjectSlug: "qits", Component: "qits-release", Kind: KindDatabase, ItemName: "qits_release"},
		{ID: "snap-db-nodes", CreatedAt: t0, RunID: "run-new", ProjectSlug: "nodes", Component: "nodes/nodes-control", Kind: KindDatabase, ItemName: "qits_nodes_control"},
		{ID: "snap-dir-ws", CreatedAt: t0.Add(2 * time.Minute), RunID: "run-new", ProjectSlug: "qits", Component: "qits/qits-workspaces", Kind: KindDirectory, DirName: "data", ItemName: "data", Paths: []string{"/srv/qits/qits-workspaces/data"}},
		{ID: "snap-dir-pub", CreatedAt: t0.Add(2 * time.Minute), RunID: "run-new", ProjectSlug: "public", Component: "public-media", Kind: KindFiles, DirName: "pictures"},
		// Excluded components must never be restored even if legacy snapshots exist.
		{ID: "snap-art-db", CreatedAt: t0, RunID: "run-new", ProjectSlug: "qits", Component: "qits/qits-artifacts", Kind: KindDatabase, ItemName: "qits_artifacts_goservice"},
		{ID: "snap-pg-raw", CreatedAt: t0, RunID: "run-new", ProjectSlug: "qits", Component: "qits/qits-database", Kind: KindDirectory, DirName: "data", Paths: []string{"/srv/qits/qits-database/data"}},
	}

	plan, err := BuildPlan(snaps, Options{SrvRoot: "/srv", Stage: StageAll})
	if err != nil {
		t.Fatalf("BuildPlan failed: %v", err)
	}
	if plan.RunID != "run-new" {
		t.Fatalf("expected run-new, got %q", plan.RunID)
	}

	// Stage 1: qits-githost only.
	if len(plan.Stage1Githost) != 1 {
		t.Fatalf("expected 1 githost item, got %d", len(plan.Stage1Githost))
	}
	wantGH := filepath.Join("/srv", "qits", "qits-githost", "data")
	if plan.Stage1Githost[0].TargetDir != wantGH || plan.Stage1Githost[0].SourcePath != "/srv/qits/qits-githost/data" || plan.Stage1Githost[0].SnapshotID != "snap-gh" {
		t.Errorf("unexpected stage 1 githost item: %+v", plan.Stage1Githost[0])
	}

	// Stage 2 DBs: nodes + qits, excluding qits-artifacts.
	if len(plan.Stage2Databases) != 3 {
		t.Fatalf("expected 3 DB items, got %d: %+v", len(plan.Stage2Databases), plan.Stage2Databases)
	}
	if plan.Stage2Databases[0].ProjectSlug != "nodes" || plan.Stage2Databases[0].Database != "qits_nodes_control" {
		t.Errorf("unexpected first DB: %+v", plan.Stage2Databases[0])
	}
	if plan.Stage2Databases[1].DumpPath != "qits-deployments/databases/qits_deployments.sql" {
		t.Errorf("unexpected dump path: %q", plan.Stage2Databases[1].DumpPath)
	}

	// Stage 2 Files: public + qits-workspaces (not githost, not qits-database).
	if len(plan.Stage2Files) != 2 {
		t.Fatalf("expected 2 file items, got %d: %+v", len(plan.Stage2Files), plan.Stage2Files)
	}
	if plan.Stage2Files[0].TargetDir != filepath.Join("/srv", "public", "public-media", "pictures") || plan.Stage2Files[0].SourcePath != "/srv/public/public-media/pictures" {
		t.Errorf("unexpected first file dir: %+v", plan.Stage2Files[0])
	}
	if plan.Stage2Files[1].TargetDir != filepath.Join("/srv", "qits", "qits-workspaces", "data") || plan.Stage2Files[1].SourcePath != "/srv/qits/qits-workspaces/data" {
		t.Errorf("unexpected second file dir: %+v", plan.Stage2Files[1])
	}

	// Excluded items reported.
	if len(plan.SkippedItems) != 2 {
		t.Errorf("expected 2 skipped items, got %d: %v", len(plan.SkippedItems), plan.SkippedItems)
	}
}

func TestBuildPlanRefusesMissingGithostInStage1(t *testing.T) {
	snaps := []Snapshot{
		{ID: "db1", CreatedAt: time.Now(), RunID: "run-1", ProjectSlug: "qits", Component: "qits-deployments", Kind: KindDatabase, ItemName: "qits_deployments"},
	}
	_, err := BuildPlan(snaps, Options{Stage: StageAll})
	if err == nil || !strings.Contains(err.Error(), "qits-githost") {
		t.Fatalf("expected missing qits-githost error, got %v", err)
	}
	// State-only stage does not require githost snapshot.
	plan, err := BuildPlan(snaps, Options{Stage: StageState})
	if err != nil {
		t.Fatalf("StageState should succeed without githost: %v", err)
	}
	if len(plan.Stage2Databases) != 1 {
		t.Fatalf("expected 1 db, got %d", len(plan.Stage2Databases))
	}
}

func TestBuildPlanRefusesUnsafeIdentifiersAndPaths(t *testing.T) {
	badDB := []Snapshot{
		{ID: "gh", CreatedAt: time.Now(), RunID: "r1", ProjectSlug: "qits", Component: "qits-githost", Kind: KindFiles, DirName: "data"},
		{ID: "db", CreatedAt: time.Now(), RunID: "r1", ProjectSlug: "qits", Component: "qits-release", Kind: KindDatabase, ItemName: "qits; DROP DATABASE x"},
	}
	if _, err := BuildPlan(badDB, Options{Stage: StageAll}); err == nil {
		t.Error("expected unsafe database identifier refusal")
	}

	badDir := []Snapshot{
		{ID: "gh", CreatedAt: time.Now(), RunID: "r1", ProjectSlug: "qits", Component: "qits-githost", Kind: KindDirectory, DirName: "data"},
		{ID: "dir", CreatedAt: time.Now(), RunID: "r1", ProjectSlug: "qits", Component: "qits-workspaces", Kind: KindDirectory, DirName: "../etc"},
	}
	if _, err := BuildPlan(badDir, Options{Stage: StageAll}); err == nil {
		t.Error("expected unsafe path segment refusal")
	}

	badSource := []Snapshot{
		{ID: "gh", CreatedAt: time.Now(), RunID: "r1", ProjectSlug: "qits", Component: "qits-githost", Kind: KindDirectory, DirName: "data", Paths: []string{"/srv/qits/../../etc"}},
	}
	if _, err := BuildPlan(badSource, Options{Stage: StageAll}); err == nil {
		t.Error("expected unsafe snapshot source path refusal")
	}
}

func TestParseStageAndOptionsValidation(t *testing.T) {
	if _, err := ParseStage("bogus"); err == nil {
		t.Error("expected error for bogus stage")
	}
	if err := (Options{Stage: StageAll}).Validate(); err == nil {
		t.Error("expected error when repository is missing")
	}
	if err := (Options{Stage: StageAll, Repository: "/tmp/repo"}).Validate(); err == nil {
		t.Error("expected error when password is missing")
	}
	if err := (Options{Stage: StageAll, Repository: "/tmp/repo", PasswordFile: "/tmp/pw", DryRun: true}).Validate(); err != nil {
		t.Errorf("dry-run without postgres DSN should be valid, got: %v", err)
	}
	if err := (Options{Stage: StageState, Repository: "/tmp/repo", PasswordFile: "/tmp/pw", DryRun: false}).Validate(); err == nil {
		t.Error("non-dry-run state stage without postgres DSN should be refused")
	}
}
