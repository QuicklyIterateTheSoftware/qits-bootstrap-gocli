package restore

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
)

// Runner is the seam between the restore flow and restic, psql, git, and the registry HTTP API.
type Runner interface {
	ListSnapshots(ctx context.Context) ([]Snapshot, error)
	RestoreFiles(ctx context.Context, snapshotID, sourcePath, targetDir string) error
	VerifyBareRepos(ctx context.Context, githostDir string) (int, error)
	EnsureDatabase(ctx context.Context, dsn, dbName string) error
	RestoreDatabase(ctx context.Context, snapshotID, dumpPath, dsn, dbName string) error
	QueryActiveDeployments(ctx context.Context, deploymentsDSN string) ([]ActiveImage, error)
	HasRegistryImage(ctx context.Context, registryURL, imageRepo, imageTag string) (bool, error)
}

// ExecRunner invokes restic, psql, git, and net/http on the host or inside a restore container.
type ExecRunner struct {
	Repository       string
	Password         string
	PasswordFile     string
	RegistryToken    string
	RegistryUsername string
	RegistryPassword string
	DockerConfigPath string
	Timeout          time.Duration
	HTTPClient       *http.Client
}

// NewExecRunner constructs an ExecRunner from Options.
func NewExecRunner(opts Options) *ExecRunner {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Minute
	}
	return &ExecRunner{
		Repository:       opts.Repository,
		Password:         opts.Password,
		PasswordFile:     opts.PasswordFile,
		RegistryToken:    opts.RegistryToken,
		RegistryUsername: opts.RegistryUsername,
		RegistryPassword: opts.RegistryPassword,
		Timeout:          timeout,
		HTTPClient:       &http.Client{Timeout: 15 * time.Second},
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
	return ParseResticSnapshots(stdout.Bytes())
}

// ParseResticSnapshots decodes `restic snapshots --json` output and extracts qits backup tags,
// matching the tag schema emitted by qits-orchestrator-goservice (`project:<project>`,
// `component:<project>/<component>`, `kind:database|directory`, `dir:<name>`, `item:<name>`).
func ParseResticSnapshots(rawJSON []byte) ([]Snapshot, error) {
	var raw []resticSnapshotJSON
	if err := json.Unmarshal(rawJSON, &raw); err != nil {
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
		out = append(out, normalizeSnapshot(rec))
	}
	return out, nil
}

// restoreFilesArgs builds the restic CLI arguments for restoring sourcePath from snapshotID
// directly into targetDir without double-nesting the backed-up absolute path, and pruning stale
// files with --delete.
func restoreFilesArgs(snapshotID, sourcePath, targetDir string) []string {
	spec := snapshotID
	if clean := strings.TrimSpace(sourcePath); clean != "" {
		clean = filepath.ToSlash(filepath.Clean(clean))
		if clean != "." && clean != "/" {
			spec = snapshotID + ":" + clean
		}
	}
	return []string{"restore", spec, "--target", targetDir, "--delete"}
}

// RestoreFiles restores a restic directory snapshot subpath into targetDir without double-nesting
// the backed-up absolute path and removes stale files via --delete.
func (r *ExecRunner) RestoreFiles(ctx context.Context, snapshotID, sourcePath, targetDir string) error {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fmt.Errorf("create target directory %s: %w", targetDir, err)
	}
	args := restoreFilesArgs(snapshotID, sourcePath, targetDir)
	cmd := exec.CommandContext(ctx, "restic", args...)
	cmd.Env = r.resticEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("restic %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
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

const activeDeploymentsSQL = `
SELECT DISTINCT ON (d.application_name, COALESCE(e.name, ''))
    COALESCE(
        proj.slug,
        NULLIF(split_part(d.application_name, '-', 1), ''),
        'qits'
    ) AS project_slug,
    d.application_name,
    COALESCE(e.name, '') AS environment_name,
    COALESCE(d.version, '') AS version,
    COALESCE(d.commit_sha, '') AS commit_sha,
    COALESCE(req.package_name, '') AS package_name,
    COALESCE(ps.spec->>'Image', '') AS spec_image
FROM pd_deployment d
LEFT JOIN pd_environment e ON e.id = d.environment_id
LEFT JOIN pd_prepared_spec ps ON ps.deployment_id = d.id
LEFT JOIN LATERAL (
    SELECT r.package_name, r.project_id
    FROM pd_deployment_request r
    WHERE r.deployment_id = d.id
       OR (r.application_name = d.application_name
           AND r.environment_id IS NOT DISTINCT FROM d.environment_id
           AND r.version = d.version)
    ORDER BY (r.deployment_id = d.id) DESC, r.seq DESC
    LIMIT 1
) req ON true
LEFT JOIN LATERAL (
    SELECT p.slug
    FROM pd_project p
    WHERE p.project_id = req.project_id OR p.slug = lower(req.project_id)
    ORDER BY p.present DESC, p.occurred_at DESC
    LIMIT 1
) proj ON req.project_id IS NOT NULL
WHERE d.status = 'ACTIVE'
  AND COALESCE(d.version, '') <> ''
ORDER BY d.application_name, COALESCE(e.name, ''), d.seq DESC;`

// QueryActiveDeployments reads the newest ACTIVE deployment per (application_name, environment)
// from the restored qits_deployments database across all projects, resolving each deployment's
// real project slug and OCI image repository from pd_deployment_request / pd_prepared_spec.
func (r *ExecRunner) QueryActiveDeployments(ctx context.Context, deploymentsDSN string) ([]ActiveImage, error) {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	dsn, err := replaceDSNDatabase(deploymentsDSN, "qits_deployments")
	if err != nil {
		return nil, err
	}

	cmd := exec.CommandContext(ctx, "psql", "-t", "-A", "-F", "\t", "-v", "ON_ERROR_STOP=1", dsn, "-c", activeDeploymentsSQL)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("query restored qits_deployments: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}

	return parseActiveDeploymentsTSV(stdout.String()), nil
}

func parseActiveDeploymentsTSV(raw string) []ActiveImage {
	var out []ActiveImage
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) < 5 {
			continue
		}
		project, app, envName, version, sha := cols[0], cols[1], cols[2], cols[3], cols[4]
		var pkgName, specImage string
		if len(cols) >= 6 {
			pkgName = cols[5]
		}
		if len(cols) >= 7 {
			specImage = cols[6]
		}
		out = append(out, ActiveImage{
			ProjectSlug:     project,
			ApplicationName: app,
			EnvironmentName: envName,
			Version:         version,
			CommitSHA:       sha,
			ImageRepository: resolveImageRepository(specImage, pkgName, app),
			ImageTag:        version,
		})
	}
	return out
}

// resolveImageRepository resolves the OCI Distribution `/v2/<repository>/<image>` path for an
// active deployment, matching qits-deployments-goservice's pull coordinate:
//  1. Explicit `image:` override in `deployments.yml` (`pd_prepared_spec.spec->>'Image'`), prefixed
//     with DefaultImageRepository ("qits/") when no repository prefix is present.
//  2. `pd_deployment_request.package_name` (from `.config/qits/release.yml`, e.g.
//     `qits/nodes-control`, `qits/public-ingress`, `qits/qits-deployments-goservice`), stripping
//     any optional registry host or tag/digest.
//  3. DefaultImageRepository + "/" + applicationName (`qits/<app>`), because all projects publish
//     into qits-artifacts' hosted `qits` OCI repository.
func resolveImageRepository(specImage, packageName, applicationName string) string {
	if norm := normalizeImageRepoRef(specImage); norm != "" {
		return norm
	}
	if norm := normalizeImageRepoRef(packageName); norm != "" {
		return norm
	}
	return DefaultImageRepository + "/" + strings.TrimLeft(strings.TrimSpace(applicationName), "/")
}

func normalizeImageRepoRef(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if idx := strings.Index(s, "@"); idx >= 0 {
		s = s[:idx]
	}
	// Strip optional leading registry hostname (first segment containing '.' or ':' or "localhost").
	if slash := strings.IndexByte(s, '/'); slash > 0 {
		first := s[:slash]
		if strings.ContainsAny(first, ".:") || first == "localhost" {
			s = s[slash+1:]
		}
	}
	// Strip optional :tag on the final segment.
	if colon := strings.LastIndexByte(s, ':'); colon >= 0 && colon > strings.LastIndexByte(s, '/') {
		s = s[:colon]
	}
	s = strings.Trim(s, "/")
	if s == "" {
		return ""
	}
	if !strings.Contains(s, "/") {
		return DefaultImageRepository + "/" + s
	}
	return s
}

// HasRegistryImage checks whether imageRepo:imageTag exists in qits-artifacts via OCI Registry v2
// HEAD, authenticating with Bearer/Basic credentials (and supporting Docker Registry v2 Bearer
// realm token exchange on HTTP 401 challenges).
func (r *ExecRunner) HasRegistryImage(ctx context.Context, registryURL, imageRepo, imageTag string) (bool, error) {
	if strings.TrimSpace(registryURL) == "" {
		return false, nil
	}
	client := r.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	manifestURL := strings.TrimRight(registryURL, "/") + "/v2/" + strings.TrimLeft(imageRepo, "/") + "/manifests/" + imageTag
	authHeader := r.registryAuthHeader(registryURL)

	req, err := http.NewRequestWithContext(ctx, http.MethodHead, manifestURL, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Accept", api.ManifestTypes)
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		if tokenURL, ok := buildBearerTokenURL(resp.Header.Get("WWW-Authenticate"), imageRepo); ok &&
			!strings.HasPrefix(strings.ToLower(authHeader), "bearer ") {
			tokReq, err := http.NewRequestWithContext(ctx, http.MethodGet, tokenURL, nil)
			if err != nil {
				return false, err
			}
			if authHeader != "" {
				tokReq.Header.Set("Authorization", authHeader)
			}
			tokResp, err := client.Do(tokReq)
			if err != nil {
				return false, err
			}
			tokBody, readErr := io.ReadAll(io.LimitReader(tokResp.Body, 1<<20))
			tokResp.Body.Close()
			if readErr == nil && tokResp.StatusCode == http.StatusOK {
				var parsed struct {
					Token       string `json:"token"`
					AccessToken string `json:"access_token"`
				}
				if json.Unmarshal(tokBody, &parsed) == nil {
					bearer := firstNonEmpty(parsed.Token, parsed.AccessToken)
					if bearer != "" {
						retryReq, err := http.NewRequestWithContext(ctx, http.MethodHead, manifestURL, nil)
						if err != nil {
							return false, err
						}
						retryReq.Header.Set("Accept", api.ManifestTypes)
						retryReq.Header.Set("Authorization", "Bearer "+bearer)
						retryResp, err := client.Do(retryReq)
						if err != nil {
							return false, err
						}
						_, _ = io.Copy(io.Discard, retryResp.Body)
						retryResp.Body.Close()
						resp = retryResp
					}
				}
			}
		}
	}

	switch resp.StatusCode {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return false, fmt.Errorf("registry HEAD %s returned %d (provide --registry-token / QITS_TOKEN, --registry-username/--registry-password, or sign in with docker login)", manifestURL, resp.StatusCode)
	default:
		return false, fmt.Errorf("registry HEAD %s returned %d", manifestURL, resp.StatusCode)
	}
}

func (r *ExecRunner) registryAuthHeader(registryURL string) string {
	if tok := strings.TrimSpace(r.RegistryToken); tok != "" {
		lower := strings.ToLower(tok)
		if strings.HasPrefix(lower, "bearer ") || strings.HasPrefix(lower, "basic ") {
			return tok
		}
		return "Bearer " + tok
	}
	if strings.TrimSpace(r.RegistryUsername) != "" || strings.TrimSpace(r.RegistryPassword) != "" {
		creds := base64.StdEncoding.EncodeToString([]byte(r.RegistryUsername + ":" + r.RegistryPassword))
		return "Basic " + creds
	}
	return r.dockerConfigAuthHeader(registryURL)
}

func (r *ExecRunner) dockerConfigAuthHeader(registryURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(registryURL))
	if err != nil || parsed.Host == "" {
		return ""
	}
	host := strings.ToLower(parsed.Host)

	cfgPath := strings.TrimSpace(r.DockerConfigPath)
	if cfgPath == "" {
		if dir := strings.TrimSpace(os.Getenv("DOCKER_CONFIG")); dir != "" {
			cfgPath = filepath.Join(dir, "config.json")
		} else if home, err := os.UserHomeDir(); err == nil && home != "" {
			cfgPath = filepath.Join(home, ".docker", "config.json")
		}
	}
	if cfgPath == "" {
		return ""
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return ""
	}
	var cfg struct {
		Auths map[string]struct {
			Auth          string `json:"auth"`
			Username      string `json:"username"`
			Password      string `json:"password"`
			IdentityToken string `json:"identitytoken"`
		} `json:"auths"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return ""
	}
	for k, entry := range cfg.Auths {
		normKey := strings.TrimSpace(k)
		normKey = strings.TrimPrefix(normKey, "https://")
		normKey = strings.TrimPrefix(normKey, "http://")
		normKey = strings.TrimRight(normKey, "/")
		if strings.ToLower(normKey) != host {
			continue
		}
		if a := strings.TrimSpace(entry.Auth); a != "" {
			return "Basic " + a
		}
		if tok := strings.TrimSpace(entry.IdentityToken); tok != "" {
			return "Bearer " + tok
		}
		if entry.Username != "" || entry.Password != "" {
			return "Basic " + base64.StdEncoding.EncodeToString([]byte(entry.Username+":"+entry.Password))
		}
	}
	return ""
}

// buildBearerTokenURL parses a Docker Registry v2 `WWW-Authenticate: Bearer realm="...",...`
// challenge and constructs the token request URL.
func buildBearerTokenURL(header, imageRepo string) (string, bool) {
	trimmed := strings.TrimSpace(header)
	if len(trimmed) < len("Bearer ") || !strings.EqualFold(trimmed[:len("Bearer ")], "Bearer ") {
		return "", false
	}
	params := map[string]string{}
	rest := trimmed[len("Bearer "):]
	for len(rest) > 0 {
		rest = strings.TrimLeft(rest, " \t,")
		if rest == "" {
			break
		}
		eq := strings.IndexByte(rest, '=')
		if eq <= 0 {
			break
		}
		key := strings.ToLower(strings.TrimSpace(rest[:eq]))
		rest = rest[eq+1:]
		var val string
		if strings.HasPrefix(rest, `"`) {
			rest = rest[1:]
			end := strings.IndexByte(rest, '"')
			if end < 0 {
				break
			}
			val = rest[:end]
			rest = rest[end+1:]
		} else {
			end := strings.IndexByte(rest, ',')
			if end < 0 {
				val = strings.TrimSpace(rest)
				rest = ""
			} else {
				val = strings.TrimSpace(rest[:end])
				rest = rest[end+1:]
			}
		}
		params[key] = val
	}
	realm := strings.TrimSpace(params["realm"])
	if realm == "" {
		return "", false
	}
	u, err := url.Parse(realm)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", false
	}
	q := u.Query()
	if svc := strings.TrimSpace(params["service"]); svc != "" {
		q.Set("service", svc)
	}
	if scope := strings.TrimSpace(params["scope"]); scope != "" {
		q.Set("scope", scope)
	} else if repo := strings.TrimLeft(strings.TrimSpace(imageRepo), "/"); repo != "" {
		q.Set("scope", "repository:"+repo+":pull")
	}
	u.RawQuery = q.Encode()
	return u.String(), true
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
