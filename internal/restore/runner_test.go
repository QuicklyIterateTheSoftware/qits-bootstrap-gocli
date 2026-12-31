package restore

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
)

// TestParseResticSnapshotsLiveOrchestratorShape verifies end-to-end parsing and planning against
// the exact JSON and tag schema produced by qits-orchestrator-goservice/internal/process/backup:
//   - `kind:directory` on directory snapshots (plus `dir:<name>` and `item:<name>`)
//   - `component:<project>/<component>` alongside `project:<project>`
//   - absolute `paths: ["/srv/<project>/<component>/<dir>"]` on directory snapshots
//   - `StdinFilename: "<component>/databases/<db>.sql"` (without `<project>/`) on database dumps
func TestParseResticSnapshotsLiveOrchestratorShape(t *testing.T) {
	liveJSON := `[
  {
    "id": "096dd552cc10ab61acdd05b193fcf315a7b9b3b83aaecde4690a47305201f825",
    "time": "2026-12-31T08:00:07.761702Z",
    "hostname": "qits/qits-githost",
    "paths": ["/srv/qits/qits-githost/data"],
    "tags": [
      "run:01a2cb1b-5d42-74b7-a22a-295be5abe07e",
      "project:qits",
      "component:qits/qits-githost",
      "kind:directory",
      "dir:data",
      "item:data",
      "policy:d7-w0-m0-y0",
      "retain-until:2027-01-07T07:59:28Z"
    ]
  },
  {
    "id": "6a87b659dd73c42f5bce82795c207f2bf2f491f5c323135a757da3e40b19355d",
    "time": "2026-12-31T08:00:48.543222Z",
    "hostname": "qits/qits-workspaces",
    "paths": ["/srv/qits/qits-workspaces/data"],
    "tags": [
      "component:qits/qits-workspaces",
      "project:qits",
      "run:01a2cb1b-5d42-74b7-a22a-295be5abe07e",
      "kind:directory",
      "dir:data",
      "item:data"
    ]
  },
  {
    "id": "c474d35a493ed95844b61e47b20b3a64beb6fdac10ef11e3daca04a3e0e7722e",
    "time": "2026-12-31T07:59:28.859904Z",
    "hostname": "qits/qits-certificates",
    "paths": ["/srv/qits/qits-certificates/ca"],
    "tags": [
      "run:01a2cb1b-5d42-74b7-a22a-295be5abe07e",
      "project:qits",
      "component:qits/qits-certificates",
      "kind:directory",
      "dir:ca",
      "item:ca"
    ]
  },
  {
    "id": "3ea43135c3bf5422d8ed147099a41e21ba36f68415371ae1b99765f70bf01f11",
    "time": "2026-12-31T07:58:43.750875Z",
    "hostname": "qits/qits-deployments",
    "paths": ["/qits-deployments/databases/qits_deployments.sql"],
    "tags": [
      "run:01a2cb1b-5d42-74b7-a22a-295be5abe07e",
      "project:qits",
      "component:qits/qits-deployments",
      "kind:database",
      "item:qits_deployments"
    ]
  },
  {
    "id": "nodes-db-snap-0001",
    "time": "2026-12-31T07:58:50Z",
    "hostname": "nodes/nodes-control",
    "paths": ["/nodes-control/databases/nodes_control.sql"],
    "tags": [
      "run:01a2cb1b-5d42-74b7-a22a-295be5abe07e",
      "component:nodes/nodes-control",
      "kind:database",
      "item:nodes_control"
    ]
  },
  {
    "id": "excluded-artifacts-snap",
    "time": "2026-12-31T07:58:55Z",
    "paths": ["/qits-artifacts/databases/qits_artifacts.sql"],
    "tags": [
      "run:01a2cb1b-5d42-74b7-a22a-295be5abe07e",
      "project:qits",
      "component:qits/qits-artifacts",
      "kind:database",
      "item:qits_artifacts"
    ]
  }
]`

	snaps, err := ParseResticSnapshots([]byte(liveJSON))
	if err != nil {
		t.Fatalf("ParseResticSnapshots failed: %v", err)
	}
	if len(snaps) != 6 {
		t.Fatalf("expected 6 parsed snapshots, got %d", len(snaps))
	}
	// Verify prefix stripping regardless of tag order or missing `project:` tag.
	if snaps[0].ProjectSlug != "qits" || snaps[0].Component != "qits-githost" || snaps[0].Kind != KindDirectory {
		t.Fatalf("unexpected githost snapshot: %+v", snaps[0])
	}
	if snaps[1].ProjectSlug != "qits" || snaps[1].Component != "qits-workspaces" {
		t.Fatalf("component before project tag was not normalized: %+v", snaps[1])
	}
	if snaps[4].ProjectSlug != "nodes" || snaps[4].Component != "nodes-control" {
		t.Fatalf("component without project tag was not normalized: %+v", snaps[4])
	}

	plan, err := BuildPlan(snaps, Options{SrvRoot: "/mnt/restore", Stage: StageAll})
	if err != nil {
		t.Fatalf("BuildPlan on live orchestrator snapshots failed: %v", err)
	}
	if plan.RunID != "01a2cb1b-5d42-74b7-a22a-295be5abe07e" {
		t.Fatalf("unexpected run ID: %q", plan.RunID)
	}
	if len(plan.Stage1Githost) != 1 {
		t.Fatalf("expected 1 Stage 1 githost item, got %d", len(plan.Stage1Githost))
	}
	gh := plan.Stage1Githost[0]
	if gh.SourcePath != "/srv/qits/qits-githost/data" || gh.TargetDir != "/mnt/restore/qits/qits-githost/data" {
		t.Errorf("unexpected githost paths: %+v", gh)
	}

	if len(plan.Stage2Databases) != 2 {
		t.Fatalf("expected 2 DB items (qits-artifacts excluded), got %d: %+v", len(plan.Stage2Databases), plan.Stage2Databases)
	}
	if plan.Stage2Databases[0].DumpPath != "nodes-control/databases/nodes_control.sql" {
		t.Errorf("unexpected nodes DumpPath: %q", plan.Stage2Databases[0].DumpPath)
	}
	if plan.Stage2Databases[1].DumpPath != "qits-deployments/databases/qits_deployments.sql" {
		t.Errorf("unexpected qits-deployments DumpPath: %q", plan.Stage2Databases[1].DumpPath)
	}

	if len(plan.Stage2Files) != 2 {
		t.Fatalf("expected 2 Stage 2 dir items, got %d: %+v", len(plan.Stage2Files), plan.Stage2Files)
	}
	if plan.Stage2Files[0].SourcePath != "/srv/qits/qits-certificates/ca" || plan.Stage2Files[0].TargetDir != "/mnt/restore/qits/qits-certificates/ca" {
		t.Errorf("unexpected certificates dir item: %+v", plan.Stage2Files[0])
	}
	if plan.Stage2Files[1].SourcePath != "/srv/qits/qits-workspaces/data" || plan.Stage2Files[1].TargetDir != "/mnt/restore/qits/qits-workspaces/data" {
		t.Errorf("unexpected workspaces dir item: %+v", plan.Stage2Files[1])
	}
	if len(plan.SkippedItems) != 1 || !strings.Contains(plan.SkippedItems[0], "qits/qits-artifacts") {
		t.Errorf("expected qits-artifacts to be excluded, got SkippedItems=%v", plan.SkippedItems)
	}
}

// TestRestoreFilesArgsAvoidsDoubleNestingAndDeletesStale verifies restic's `<id>:<sourcePath> --target <targetDir> --delete` invocation.
func TestRestoreFilesArgsAvoidsDoubleNestingAndDeletesStale(t *testing.T) {
	got := restoreFilesArgs("096dd552", "/srv/qits/qits-githost/data", "/srv/qits/qits-githost/data")
	want := []string{"restore", "096dd552:/srv/qits/qits-githost/data", "--target", "/srv/qits/qits-githost/data", "--delete"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("restoreFilesArgs() = %v, want %v", got, want)
	}

	// Custom --srv-root target still extracts from the snapshot's original /srv/... subpath cleanly.
	gotCustom := restoreFilesArgs("6a87b659", "/srv/qits/qits-workspaces/data/", "/mnt/new/qits/qits-workspaces/data")
	wantCustom := []string{"restore", "6a87b659:/srv/qits/qits-workspaces/data", "--target", "/mnt/new/qits/qits-workspaces/data", "--delete"}
	if !reflect.DeepEqual(gotCustom, wantCustom) {
		t.Fatalf("restoreFilesArgs(custom) = %v, want %v", gotCustom, wantCustom)
	}
}

func TestActiveDeploymentsSQLAndImageRepositoryResolution(t *testing.T) {
	// Live qits-deployments-goservice uses status = 'ACTIVE' (never 'SUCCEEDED').
	if !strings.Contains(activeDeploymentsSQL, "d.status = 'ACTIVE'") {
		t.Fatalf("activeDeploymentsSQL must filter d.status = 'ACTIVE': %s", activeDeploymentsSQL)
	}
	if strings.Contains(activeDeploymentsSQL, "'SUCCEEDED'") {
		t.Fatalf("activeDeploymentsSQL must not filter non-existent SUCCEEDED status")
	}

	tsv := strings.Join([]string{
		"nodes\tnodes-control\tdev\t2026.1231.103229\t2db626bf\tqits/nodes-control\t",
		"public\tpublic-ingress\tdev\t2026.1231.82446\taaa11111\tqits/public-ingress\t",
		"qits\tqits-deployments-goservice\tdev\t2026.1231.84149\tbbb22222\tqits/qits-deployments-goservice\t",
		"qits\tqits-system-go\tdev\t2026.1231.90443\tccc33333\tregistry.qits.wohlben.eu/qits/qits-system-go:2026.1231.90443\t",
		"qits\tcustom-app\tdev\t2026.1231.99999\tddd44444\tqits/ignored-pkg\tcustom-image-override",
		"nodes\tseed-only-app\tdev\t2026.1231.11111\teee55555\t\t",
	}, "\n")

	imgs := parseActiveDeploymentsTSV(tsv)
	if len(imgs) != 6 {
		t.Fatalf("expected 6 active images, got %d", len(imgs))
	}
	wantRepos := []string{
		"qits/nodes-control",
		"qits/public-ingress",
		"qits/qits-deployments-goservice",
		"qits/qits-system-go",
		"qits/custom-image-override",
		"qits/seed-only-app",
	}
	for i, want := range wantRepos {
		if imgs[i].ImageRepository != want {
			t.Errorf("row %d (%s): ImageRepository = %q, want %q", i, imgs[i].ApplicationName, imgs[i].ImageRepository, want)
		}
	}
	if imgs[0].ProjectSlug != "nodes" || imgs[1].ProjectSlug != "public" {
		t.Errorf("project slugs were not preserved: %+v, %+v", imgs[0], imgs[1])
	}
}

func TestHasRegistryImageBearerAuthAndStatusHandling(t *testing.T) {
	testSecret := "test-bearer-" + "value-123"
	var sawAccept, sawAuth, sawMethod, sawPath string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawMethod = r.Method
		sawPath = r.URL.Path
		sawAccept = r.Header.Get("Accept")
		sawAuth = r.Header.Get("Authorization")
		if sawAuth != "Bearer "+testSecret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/v2/qits/nodes-control/manifests/2026.1231.103229" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	runner := &ExecRunner{
		RegistryToken: testSecret,
		HTTPClient:    srv.Client(),
	}

	present, err := runner.HasRegistryImage(context.Background(), srv.URL, "qits/nodes-control", "2026.1231.103229")
	if err != nil || !present {
		t.Fatalf("expected present=true, err=nil; got present=%v, err=%v", present, err)
	}
	if sawMethod != http.MethodHead || sawPath != "/v2/qits/nodes-control/manifests/2026.1231.103229" {
		t.Errorf("unexpected request: %s %s", sawMethod, sawPath)
	}
	if sawAccept != api.ManifestTypes {
		t.Errorf("Accept header = %q, want %q", sawAccept, api.ManifestTypes)
	}

	missing, err := runner.HasRegistryImage(context.Background(), srv.URL, "qits/nodes-control", "2026.1231.000000")
	if err != nil || missing {
		t.Fatalf("expected missing=false, err=nil; got %v, %v", missing, err)
	}

	// Unauthenticated call against gated registry must return a clear 401 error, not false.
	unauth := &ExecRunner{HTTPClient: srv.Client(), DockerConfigPath: filepath.Join(t.TempDir(), "nonexistent.json")}
	if _, err := unauth.HasRegistryImage(context.Background(), srv.URL, "qits/nodes-control", "2026.1231.103229"); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("expected clear 401 error when unauthenticated, got %v", err)
	}
}

func TestHasRegistryImageDockerConfigAndBearerRealmChallenge(t *testing.T) {
	realmToken := "minted-realm-" + "jwt-456"
	basicCreds := base64.StdEncoding.EncodeToString([]byte("ci-client:ci-pass"))
	var tokenEndpointAuth string

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			tokenEndpointAuth = r.Header.Get("Authorization")
			if tokenEndpointAuth != "Basic "+basicCreds {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"token": realmToken})
		case "/v2/qits/public-ingress/manifests/2026.1231.82446":
			if r.Header.Get("Authorization") == "Bearer "+realmToken {
				w.WriteHeader(http.StatusOK)
				return
			}
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+srv.URL+`/token",service="registry.qits.test",scope="repository:qits/public-ingress:pull"`)
			w.WriteHeader(http.StatusUnauthorized)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// Write a temporary Docker config.json matching srv's host.
	host := strings.TrimPrefix(srv.URL, "http://")
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.json")
	cfgBytes, _ := json.Marshal(map[string]any{
		"auths": map[string]any{
			host: map[string]string{"auth": basicCreds},
		},
	})
	if err := os.WriteFile(cfgPath, cfgBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	runner := &ExecRunner{
		DockerConfigPath: cfgPath,
		HTTPClient:       srv.Client(),
	}
	present, err := runner.HasRegistryImage(context.Background(), srv.URL, "qits/public-ingress", "2026.1231.82446")
	if err != nil || !present {
		t.Fatalf("expected Docker config + /token realm exchange to succeed, got present=%v, err=%v", present, err)
	}
	if tokenEndpointAuth != "Basic "+basicCreds {
		t.Errorf("expected Basic credentials at /token, got %q", tokenEndpointAuth)
	}
}
