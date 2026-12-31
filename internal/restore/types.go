// Package restore implements the three-stage total-loss disaster recovery flow for qits (qits-6000):
//
//  1. Restore qits-githost bare repositories directly from restic onto /srv/qits/qits-githost/<dir>
//     (never relying on GitHub as the backup).
//  2. Prepopulate PostgreSQL databases from uncompressed restic SQL dumps (keeping NotBackedUp
//     tables schema-only) and restore /srv/<project>/<component>/<name> directories from the
//     matching run:<runId> restic snapshots.
//  3. Discover active deployed images across all projects (qits, nodes, public, ...) from the
//     restored qits-deployments / qits-release state and reconcile image tags/versions against the
//     empty qits-artifacts registry so every active image is rebuilt and republished from the
//     restored git repositories without hitting 404s.
package restore

import (
	"fmt"
	"strings"
	"time"
)

// Stage selects which portion of the three-stage total-loss restore to execute.
type Stage string

const (
	StageAll       Stage = "all"
	StageGithost   Stage = "githost"
	StageState     Stage = "state"
	StageReconcile Stage = "reconcile"
)

// ParseStage validates a --stage flag value.
func ParseStage(raw string) (Stage, error) {
	switch Stage(strings.ToLower(strings.TrimSpace(raw))) {
	case "", StageAll:
		return StageAll, nil
	case StageGithost:
		return StageGithost, nil
	case StageState:
		return StageState, nil
	case StageReconcile:
		return StageReconcile, nil
	default:
		return "", fmt.Errorf("unknown restore stage %q (want all, githost, state, or reconcile)", raw)
	}
}

// Includes reports whether s runs the given single stage.
func (s Stage) Includes(target Stage) bool {
	return s == StageAll || s == target
}

// Snapshot kinds matching qits-orchestrator-goservice/internal/process/backup.
const (
	KindDatabase  = "database"
	KindDirectory = "directory"
	// KindFiles is kept as a legacy alias for KindDirectory.
	KindFiles = "files"

	GithostProject   = "qits"
	GithostComponent = "qits-githost"

	ArtifactsComponent = "qits-artifacts"
	DatabaseComponent  = "qits-database"

	// DefaultImageRepository is qits-artifacts' hosted OCI repository prefix
	// (matching qits-deployments-goservice's QITS_ARTIFACTS_IMAGE_REPOSITORY default).
	DefaultImageRepository = "qits"
)

// Options configures a total-loss restore invocation.
type Options struct {
	Repository       string
	Password         string
	PasswordFile     string
	RunID            string
	SrvRoot          string
	PostgresDSN      string
	RegistryURL      string
	RegistryToken    string
	RegistryUsername string
	RegistryPassword string
	Stage            Stage
	VerifyGit        bool
	DryRun           bool
	Timeout          time.Duration
}

// Validate checks that the required inputs for the requested stage are present.
func (o Options) Validate() error {
	stage := o.Stage
	if stage == "" {
		stage = StageAll
	}
	if _, err := ParseStage(string(stage)); err != nil {
		return err
	}
	if stage.Includes(StageGithost) || stage.Includes(StageState) {
		if strings.TrimSpace(o.Repository) == "" {
			return fmt.Errorf("restic repository is required (set --restic-repository or RESTIC_REPOSITORY)")
		}
		if strings.TrimSpace(o.Password) == "" && strings.TrimSpace(o.PasswordFile) == "" {
			return fmt.Errorf("restic password is required (set --restic-password-file, RESTIC_PASSWORD_FILE, or RESTIC_PASSWORD)")
		}
	}
	if !o.DryRun && stage.Includes(StageState) && strings.TrimSpace(o.PostgresDSN) == "" {
		return fmt.Errorf("postgres DSN is required to restore databases (set --postgres-dsn or QITS_RESTORE_POSTGRES_DSN)")
	}
	if !o.DryRun && stage.Includes(StageReconcile) && strings.TrimSpace(o.PostgresDSN) == "" {
		return fmt.Errorf("postgres DSN is required to inspect restored deployments (set --postgres-dsn or QITS_RESTORE_POSTGRES_DSN)")
	}
	return nil
}

// Snapshot is one restic snapshot parsed with its qits backup tags.
type Snapshot struct {
	ID          string
	CreatedAt   time.Time
	RunID       string
	ProjectSlug string
	Component   string
	Kind        string
	ItemName    string
	DirName     string
	Paths       []string
}

// DBRestoreItem is one PostgreSQL database to restore in Stage 2.
type DBRestoreItem struct {
	SnapshotID  string
	ProjectSlug string
	Component   string
	Database    string
	DumpPath    string
}

// FileRestoreItem is one /srv/<project>/<component>/<dir> directory to restore.
type FileRestoreItem struct {
	SnapshotID  string
	ProjectSlug string
	Component   string
	DirName     string
	SourcePath  string
	TargetDir   string
}

// ActiveImage is an active deployed application discovered from the restored qits-deployments
// database that must be present in qits-artifacts before services start or reconcile.
type ActiveImage struct {
	ProjectSlug     string
	ApplicationName string
	EnvironmentName string
	Version         string
	CommitSHA       string
	ImageRepository string
	ImageTag        string
	Present         bool
}

// Plan is the deterministic three-stage total-loss restore plan.
type Plan struct {
	RunID           string
	Stage1Githost   []FileRestoreItem
	Stage2Databases []DBRestoreItem
	Stage2Files     []FileRestoreItem
	SkippedItems    []string
}

// Result summarizes what Execute performed or planned.
type Result struct {
	Plan             Plan
	VerifiedGitRepos int
	RestoredDBs      int
	RestoredDirs     int
	ActiveImages     []ActiveImage
	MissingImages    []ActiveImage
}
