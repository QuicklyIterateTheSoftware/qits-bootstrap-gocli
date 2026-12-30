package restore

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Runner is the seam between the restore flow and restic, psql, git, and the registry HTTP API.
type Runner interface {
	ListSnapshots(ctx context.Context) ([]Snapshot, error)
	RestoreFiles(ctx context.Context, snapshotID, targetDir string) error
	VerifyBareRepos(ctx context.Context, githostDir string) (int, error)
	EnsureDatabase(ctx context.Context, dsn, dbName string) error
	RestoreDatabase(ctx context.Context, snapshotID, dumpPath, dsn, dbName string) error
	QueryActiveDeployments(ctx context.Context, deploymentsDSN string) ([]ActiveImage, error)
	HasRegistryImage(ctx context.Context, registryURL, imageRepo, imageTag string) (bool, error)
}

// ExecRunner invokes restic, psql, git, and net/http on the host or inside a restore container.
type ExecRunner struct {
	Repository   string
	Password     string
	PasswordFile string
	Timeout      time.Duration
	HTTPClient   *http.Client
}

// NewExecRunner constructs an ExecRunner from Options.
func NewExecRunner(opts Options) *ExecRunner {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Minute
	}
	return &ExecRunner{
		Repository:   opts.Repository,
		Password:     opts.Password,
		PasswordFile: opts.PasswordFile,
		Timeout:      timeout,
		HTTPClient:   &http.Client{Timeout: 15 * time.Second},
	}
}

func (r *ExecRunner) resticEnv() []string {
	env := os.Environ()
	if r.Repository != "" {
		env = append(env, "RESTIC_REPOSITORY="+r.Repository)
	}
	if r.Password != "" {
		env = append(env, "RESTIC_PASSWORD="+r.Password)
	}
	if r.PasswordFile != "" {
		env = append(env, "RESTIC_PASSWORD_FILE="+r.PasswordFile)
	}
	return env
}

func (r *ExecRunner) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if r.Timeout <= 0 {
		return context.WithTimeout(ctx, 30*time.Minute)
	}
	return context.WithTimeout(ctx, r.Timeout)
}

type resticSnapshotJSON struct {
	ID    string    `json:"id"`
	Time  time.Time `json:"time"`
	Tags  []string  `json:"tags"`
	Paths []string  `json:"paths"`
}

// ListSnapshots reads all snapshots from the configured restic repository and parses qits tags.
func (r *ExecRunner) ListSnapshots(ctx context.Context) ([]Snapshot, error) {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	cmd := exec.CommandContext(ctx, "restic", "snapshots", "--json")
	cmd.Env = r.resticEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("restic snapshots: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	var raw []resticSnapshotJSON
	if err := json.Unmarshal(stdout.Bytes(), &raw); err != nil {
		return nil, fmt.Errorf("decode restic snapshots: %w", err)
	}
	out := make([]Snapshot, 0, len(raw))
	for _, s := range raw {
		rec := Snapshot{
			ID:        s.ID,
			CreatedAt: s.Time.UTC(),
			Paths:     s.Paths,
		}
		for _, tag := range s.Tags {
			switch {
			case strings.HasPrefix(tag, "run:"):
				rec.RunID = strings.TrimPrefix(tag, "run:")
			case strings.HasPrefix(tag, "project:"):
				rec.ProjectSlug = strings.TrimPrefix(tag, "project:")
			case strings.HasPrefix(tag, "component:"):
				rec.Component = strings.TrimPrefix(tag, "component:")
			case strings.HasPrefix(tag, "kind:"):
				rec.Kind = strings.TrimPrefix(tag, "kind:")
			case strings.HasPrefix(tag, "item:"):
				rec.ItemName = strings.TrimPrefix(tag, "item:")
			case strings.HasPrefix(tag, "dir:"):
				rec.DirName = strings.TrimPrefix(tag, "dir:")
			}
		}
		out = append(out, rec)
	}
	return out, nil
}

// RestoreFiles restores a restic file snapshot into targetDir.
func (r *ExecRunner) RestoreFiles(ctx context.Context, snapshotID, targetDir string) error {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fmt.Errorf("create target directory %s: %w", targetDir, err)
	}
	cmd := exec.CommandContext(ctx, "restic", "restore", snapshotID, "--target", targetDir)
	cmd.Env = r.resticEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("restic restore %s -> %s: %w (%s)", snapshotID, targetDir, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// VerifyBareRepos finds bare git repositories under githostDir and verifies each with
// `git fsck --connectivity-only`.
func (r *ExecRunner) VerifyBareRepos(ctx context.Context, githostDir string) (int, error) {
	var repos []string
	err := filepath.WalkDir(githostDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() && strings.HasSuffix(d.Name(), ".git") {
			repos = append(repos, path)
			return filepath.SkipDir
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("walk restored githost directory %s: %w", githostDir, err)
	}

	for _, repo := range repos {
		cmd := exec.CommandContext(ctx, "git", "-C", repo, "fsck", "--connectivity-only")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return 0, fmt.Errorf("git fsck %s: %w (%s)", repo, err, strings.TrimSpace(stderr.String()))
		}
	}
	return len(repos), nil
}

// EnsureDatabase creates dbName on the PostgreSQL server if it does not already exist.
func (r *ExecRunner) EnsureDatabase(ctx context.Context, dsn, dbName string) error {
	if !pgIdentRe.MatchString(dbName) {
		return fmt.Errorf("unsafe database identifier %q", dbName)
	}
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	checkSQL := fmt.Sprintf("SELECT 1 FROM pg_database WHERE datname = '%s'", dbName)
	checkCmd := exec.CommandContext(ctx, "psql", "-t", "-A", "-v", "ON_ERROR_STOP=1", dsn, "-c", checkSQL)
	var stdout, stderr bytes.Buffer
	checkCmd.Stdout = &stdout
	checkCmd.Stderr = &stderr
	if err := checkCmd.Run(); err != nil {
		return fmt.Errorf("check database %s: %w (%s)", dbName, err, strings.TrimSpace(stderr.String()))
	}
	if strings.TrimSpace(stdout.String()) == "1" {
		return nil
	}

	createCmd := exec.CommandContext(ctx, "psql", "-v", "ON_ERROR_STOP=1", dsn, "-c", fmt.Sprintf("CREATE DATABASE %s", dbName))
	stderr.Reset()
	createCmd.Stderr = &stderr
	if err := createCmd.Run(); err != nil {
		return fmt.Errorf("create database %s: %w (%s)", dbName, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// RestoreDatabase streams an uncompressed SQL dump from restic directly into psql.
func (r *ExecRunner) RestoreDatabase(ctx context.Context, snapshotID, dumpPath, dsn, dbName string) error {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	targetDSN, err := replaceDSNDatabase(dsn, dbName)
	if err != nil {
		return fmt.Errorf("build database DSN for %s: %w", dbName, err)
	}

	dumpCmd := exec.CommandContext(ctx, "restic", "dump", snapshotID, dumpPath)
	dumpCmd.Env = r.resticEnv()
	var dumpStderr bytes.Buffer
	dumpCmd.Stderr = &dumpStderr

	psqlCmd := exec.CommandContext(ctx, "psql", "-v", "ON_ERROR_STOP=1", targetDSN)
	var psqlStderr bytes.Buffer
	psqlCmd.Stderr = &psqlStderr

	pr, pw := io.Pipe()
	dumpCmd.Stdout = pw
	psqlCmd.Stdin = pr

	if err := psqlCmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return fmt.Errorf("start psql for %s: %w", dbName, err)
	}
	if err := dumpCmd.Start(); err != nil {
		_ = pw.Close()
		_ = pr.Close()
		_ = psqlCmd.Wait()
		return fmt.Errorf("start restic dump %s: %w", snapshotID, err)
	}

	dumpErr := dumpCmd.Wait()
	_ = pw.Close()
	psqlErr := psqlCmd.Wait()
	_ = pr.Close()

	if dumpErr != nil {
		return fmt.Errorf("restic dump %s (%s): %w (%s)", snapshotID, dumpPath, dumpErr, strings.TrimSpace(dumpStderr.String()))
	}
	if psqlErr != nil {
		return fmt.Errorf("psql restore %s: %w (%s)", dbName, psqlErr, strings.TrimSpace(psqlStderr.String()))
	}
	return nil
}

// QueryActiveDeployments reads the newest succeeded deployment per (application_name, environment)
// from the restored qits_deployments database across all projects.
func (r *ExecRunner) QueryActiveDeployments(ctx context.Context, deploymentsDSN string) ([]ActiveImage, error) {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	dsn, err := replaceDSNDatabase(deploymentsDSN, "qits_deployments")
	if err != nil {
		return nil, err
	}

	const sqlQuery = `
SELECT DISTINCT ON (d.application_name, COALESCE(e.name, ''))
    COALESCE(NULLIF(split_part(d.application_name, '-', 1), ''), 'qits') AS project_guess,
    d.application_name,
    COALESCE(e.name, ''),
    COALESCE(d.version, ''),
    COALESCE(d.commit_sha, '')
FROM pd_deployment d
LEFT JOIN pd_environment e ON e.id = d.environment_id
WHERE d.status = 'SUCCEEDED'
  AND COALESCE(d.version, '') <> ''
ORDER BY d.application_name, COALESCE(e.name, ''), d.created_at DESC;`

	cmd := exec.CommandContext(ctx, "psql", "-t", "-A", "-F", "\t", "-v", "ON_ERROR_STOP=1", dsn, "-c", sqlQuery)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("query restored qits_deployments: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}

	var out []ActiveImage
	for _, line := range strings.Split(strings.TrimSpace(stdout.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) < 5 {
			continue
		}
		project, app, envName, version, sha := cols[0], cols[1], cols[2], cols[3], cols[4]
		out = append(out, ActiveImage{
			ProjectSlug:     project,
			ApplicationName: app,
			EnvironmentName: envName,
			Version:         version,
			CommitSHA:       sha,
			ImageRepository: project + "/" + app,
			ImageTag:        version,
		})
	}
	return out, nil
}

// HasRegistryImage checks whether imageRepo:imageTag exists in qits-artifacts via OCI Registry v2 HEAD.
func (r *ExecRunner) HasRegistryImage(ctx context.Context, registryURL, imageRepo, imageTag string) (bool, error) {
	if strings.TrimSpace(registryURL) == "" {
		return false, nil
	}
	client := r.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	url := strings.TrimRight(registryURL, "/") + "/v2/" + strings.TrimLeft(imageRepo, "/") + "/manifests/" + imageTag
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Accept", "application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json")
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	default:
		return false, fmt.Errorf("registry HEAD %s returned %d", url, resp.StatusCode)
	}
}

func replaceDSNDatabase(dsn, dbName string) (string, error) {
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		idx := strings.Index(dsn, "?")
		base, query := dsn, ""
		if idx >= 0 {
			base, query = dsn[:idx], dsn[idx:]
		}
		slash := strings.LastIndex(base, "/")
		if slash < len("postgres://") {
			return "", fmt.Errorf("malformed postgres URI")
		}
		return base[:slash+1] + dbName + query, nil
	}
	parts := strings.Fields(dsn)
	replaced := false
	for i, p := range parts {
		if strings.HasPrefix(p, "dbname=") {
			parts[i] = "dbname=" + dbName
			replaced = true
		}
	}
	if !replaced {
		parts = append(parts, "dbname="+dbName)
	}
	return strings.Join(parts, " "), nil
}
