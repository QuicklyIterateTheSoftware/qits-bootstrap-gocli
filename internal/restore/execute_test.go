package restore

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

type fakeRunner struct {
	snapshots  []Snapshot
	active     []ActiveImage
	inRegistry map[string]bool
	calls      []string
}

func (f *fakeRunner) ListSnapshots(context.Context) ([]Snapshot, error) {
	f.calls = append(f.calls, "list-snapshots")
	return f.snapshots, nil
}

func (f *fakeRunner) RestoreFiles(_ context.Context, snapshotID, sourcePath, targetDir string) error {
	f.calls = append(f.calls, "restore-files:"+snapshotID+":"+sourcePath+"->"+targetDir)
	return nil
}

func (f *fakeRunner) VerifyBareRepos(_ context.Context, githostDir string) (int, error) {
	f.calls = append(f.calls, "verify-git:"+githostDir)
	return 12, nil
}

func (f *fakeRunner) EnsureDatabase(_ context.Context, _, dbName string) error {
	f.calls = append(f.calls, "ensure-db:"+dbName)
	return nil
}

func (f *fakeRunner) RestoreDatabase(_ context.Context, snapshotID, dumpPath, _, dbName string) error {
	f.calls = append(f.calls, "restore-db:"+snapshotID+":"+dumpPath+":"+dbName)
	return nil
}

func (f *fakeRunner) QueryActiveDeployments(_ context.Context, _ string) ([]ActiveImage, error) {
	f.calls = append(f.calls, "query-deployments")
	return f.active, nil
}

func (f *fakeRunner) HasRegistryImage(_ context.Context, _, imageRepo, imageTag string) (bool, error) {
	key := imageRepo + ":" + imageTag
	f.calls = append(f.calls, "check-registry:"+key)
	return f.inRegistry[key], nil
}

func TestExecuteEnforcesExactThreeStageOrderAcrossAllProjects(t *testing.T) {
	now := time.Date(2026, 12, 30, 2, 10, 0, 0, time.UTC)
	runner := &fakeRunner{
		snapshots: []Snapshot{
			{ID: "snap-gh-0001", CreatedAt: now, RunID: "run-42", ProjectSlug: "qits", Component: "qits/qits-githost", Kind: KindDirectory, DirName: "data", ItemName: "data", Paths: []string{"/srv/qits/qits-githost/data"}},
			{ID: "snap-db-0002", CreatedAt: now, RunID: "run-42", ProjectSlug: "qits", Component: "qits/qits-deployments", Kind: KindDatabase, ItemName: "qits_deployments"},
			{ID: "snap-dir-003", CreatedAt: now, RunID: "run-42", ProjectSlug: "qits", Component: "qits/qits-workspaces", Kind: KindDirectory, DirName: "data", ItemName: "data", Paths: []string{"/srv/qits/qits-workspaces/data"}},
		},
		active: []ActiveImage{
			{ProjectSlug: "qits", ApplicationName: "qits-deployments-goservice", EnvironmentName: "dev", Version: "2026.1230.120000", CommitSHA: "aaa1111111", ImageRepository: "qits/qits-deployments-goservice", ImageTag: "2026.1230.120000"},
			{ProjectSlug: "nodes", ApplicationName: "nodes-control", EnvironmentName: "dev", Version: "2026.1230.110000", CommitSHA: "bbb2222222", ImageRepository: "qits/nodes-control", ImageTag: "2026.1230.110000"},
			{ProjectSlug: "public", ApplicationName: "public-ingress", EnvironmentName: "dev", Version: "2026.1230.100000", CommitSHA: "ccc3333333", ImageRepository: "qits/public-ingress", ImageTag: "2026.1230.100000"},
		},
		inRegistry: map[string]bool{
			"qits/qits-deployments-goservice:2026.1230.120000": true,
		},
	}

	var out bytes.Buffer
	res, err := Execute(context.Background(), Options{
		Repository:   "sftp:ws-proof:/srv/qits/orchestrator/backup",
		PasswordFile: "/tmp/restic.pw",
		SrvRoot:      "/srv",
		PostgresDSN:  "postgres://postgres:pw@localhost:5432/postgres",
		RegistryURL:  "https://registry.qits.example.eu",
		Stage:        StageAll,
		VerifyGit:    true,
	}, runner, &out)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	wantOrder := []string{
		"list-snapshots",
		"restore-files:snap-gh-0001:/srv/qits/qits-githost/data->/srv/qits/qits-githost/data",
		"verify-git:/srv/qits/qits-githost/data",
		"ensure-db:qits_deployments",
		"restore-db:snap-db-0002:qits-deployments/databases/qits_deployments.sql:qits_deployments",
		"restore-files:snap-dir-003:/srv/qits/qits-workspaces/data->/srv/qits/qits-workspaces/data",
		"query-deployments",
		"check-registry:qits/nodes-control:2026.1230.110000",
		"check-registry:qits/public-ingress:2026.1230.100000",
		"check-registry:qits/qits-deployments-goservice:2026.1230.120000",
	}
	if strings.Join(runner.calls, "\n") != strings.Join(wantOrder, "\n") {
		t.Fatalf("unexpected call order:\ngot:\n%s\nwant:\n%s", strings.Join(runner.calls, "\n"), strings.Join(wantOrder, "\n"))
	}

	if res.VerifiedGitRepos != 12 || res.RestoredDBs != 1 || res.RestoredDirs != 2 {
		t.Errorf("unexpected counts: %+v", res)
	}
	if len(res.ActiveImages) != 3 || len(res.MissingImages) != 2 {
		t.Errorf("expected 3 active and 2 missing images, got %d active / %d missing", len(res.ActiveImages), len(res.MissingImages))
	}
}

func TestExecuteDryRunMakesNoMutations(t *testing.T) {
	now := time.Now().UTC()
	runner := &fakeRunner{
		snapshots: []Snapshot{
			{ID: "snap-gh", CreatedAt: now, RunID: "run-99", ProjectSlug: "qits", Component: "qits/qits-githost", Kind: KindDirectory, DirName: "data", Paths: []string{"/srv/qits/qits-githost/data"}},
			{ID: "snap-db", CreatedAt: now, RunID: "run-99", ProjectSlug: "qits", Component: "qits/qits-release", Kind: KindDatabase, ItemName: "qits_release"},
		},
	}
	var out bytes.Buffer
	res, err := Execute(context.Background(), Options{
		Repository:   "/tmp/backup",
		PasswordFile: "/tmp/pw",
		Stage:        StageAll,
		DryRun:       true,
	}, runner, &out)
	if err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	if len(runner.calls) != 1 || runner.calls[0] != "list-snapshots" {
		t.Fatalf("dry-run should only list snapshots, got calls: %v", runner.calls)
	}
	if res.RestoredDBs != 0 || res.RestoredDirs != 0 {
		t.Errorf("dry-run should restore 0 items, got %+v", res)
	}
}

func TestPhasesBuildsExpectedPhaseIDs(t *testing.T) {
	phases := Phases(Options{Stage: StageAll}, &fakeRunner{})
	var ids []string
	for _, p := range phases {
		ids = append(ids, p.ID)
	}
	want := "restore-plan,restore-githost,restore-databases,restore-files,restore-reconcile-images"
	if strings.Join(ids, ",") != want {
		t.Errorf("got phase IDs %q, want %q", strings.Join(ids, ","), want)
	}
}
