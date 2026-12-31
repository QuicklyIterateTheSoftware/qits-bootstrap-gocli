package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/restore"
)

// restoreCommand implements `qits-bootstrap restore`: the three-stage total-loss disaster recovery
// command (epic qits-6000).
//
//  1. Restore qits-githost bare repositories directly from restic (never relying on GitHub).
//  2. Prepopulate PostgreSQL databases from uncompressed restic dumps (keeping NotBackedUp tables
//     schema-only) and restore /srv/<project>/<component>/<name> directories.
//  3. Reconcile active images across all projects (qits, nodes, public, ...) against the restored
//     qits-deployments and qits-release databases so nothing hits 404 in the empty qits-artifacts.
func restoreCommand() command {
	return command{
		name: "restore",
		description: "Restore the platform on an empty machine from restic in the three-stage total-loss order " +
			"(githost -> Postgres & /srv -> active image reconciliation).",
		options: []option{
			{names: []string{"--restic-repository"}, label: "<repo>", description: "Restic repository URL or path (RESTIC_REPOSITORY)."},
			{names: []string{"--restic-password-file"}, label: "<path>", description: "File holding the restic password (RESTIC_PASSWORD_FILE; or set RESTIC_PASSWORD)."},
			{names: []string{"--run-id"}, label: "<runId>", description: "Specific backup run:<runId> to restore. Defaults to the newest complete run."},
			{names: []string{"--srv-root"}, label: "<dir>", description: "Host root directory for component files. Default: /srv."},
			{names: []string{"--postgres-dsn"}, label: "<dsn>", description: "Superuser PostgreSQL DSN used to prepopulate databases and inspect restored deployments (QITS_RESTORE_POSTGRES_DSN)."},
			{names: []string{"--registry-url"}, label: "<url>", description: "Optional qits-artifacts registry URL to check which active image tags are missing (404)."},
			{names: []string{"--registry-token"}, label: "<token>", description: "Optional bearer token for --registry-url (QITS_RESTORE_REGISTRY_TOKEN or QITS_TOKEN; falls back to Docker config.json)."},
			{names: []string{"--registry-username"}, label: "<user>", description: "Optional Basic auth username/client ID for --registry-url (QITS_RESTORE_REGISTRY_USERNAME)."},
			{names: []string{"--registry-password"}, label: "<pass>", description: "Optional Basic auth password/client secret for --registry-url (QITS_RESTORE_REGISTRY_PASSWORD)."},
			{names: []string{"--stage"}, label: "<stage>", description: "Which stage to run: all (default), githost, state, or reconcile."},
			{names: []string{"--verify-git"}, description: "Verify restored qits-githost bare repositories with git fsck --connectivity-only (default true)."},
			{names: []string{"--dry-run"}, description: "Print the three-stage restore plan without writing files or modifying databases."},
		},
		define: func(fs *flag.FlagSet) func(context.Context, []string, io.Writer, io.Writer) int {
			repo := fs.String("restic-repository", "", "")
			passwordFile := fs.String("restic-password-file", "", "")
			runID := fs.String("run-id", "", "")
			srvRoot := fs.String("srv-root", "/srv", "")
			postgresDSN := fs.String("postgres-dsn", "", "")
			registryURL := fs.String("registry-url", "", "")
			registryToken := fs.String("registry-token", "", "")
			registryUsername := fs.String("registry-username", "", "")
			registryPassword := fs.String("registry-password", "", "")
			stageRaw := fs.String("stage", string(restore.StageAll), "")
			verifyGit := fs.Bool("verify-git", true, "")
			dryRun := fs.Bool("dry-run", false, "")
			return func(ctx context.Context, _ []string, stdout, stderr io.Writer) int {
				stage, err := restore.ParseStage(*stageRaw)
				if err != nil {
					fmt.Fprintln(stderr, err.Error())
					return 2
				}
				opts := restore.Options{
					Repository:       firstNonEmpty(*repo, os.Getenv("RESTIC_REPOSITORY"), os.Getenv("QITS_BACKUP_REPOSITORY")),
					Password:         os.Getenv("RESTIC_PASSWORD"),
					PasswordFile:     firstNonEmpty(*passwordFile, os.Getenv("RESTIC_PASSWORD_FILE")),
					RunID:            strings.TrimSpace(*runID),
					SrvRoot:          strings.TrimSpace(*srvRoot),
					PostgresDSN:      firstNonEmpty(*postgresDSN, os.Getenv("QITS_RESTORE_POSTGRES_DSN")),
					RegistryURL:      strings.TrimSpace(*registryURL),
					RegistryToken:    firstNonEmpty(*registryToken, os.Getenv("QITS_RESTORE_REGISTRY_TOKEN"), os.Getenv("QITS_TOKEN")),
					RegistryUsername: firstNonEmpty(*registryUsername, os.Getenv("QITS_RESTORE_REGISTRY_USERNAME")),
					RegistryPassword: firstNonEmpty(*registryPassword, os.Getenv("QITS_RESTORE_REGISTRY_PASSWORD")),
					Stage:            stage,
					VerifyGit:        *verifyGit,
					DryRun:           *dryRun,
				}
				if err := opts.Validate(); err != nil {
					fmt.Fprintln(stderr, err.Error())
					return 2
				}
				return runRestore(ctx, opts, stdout, stderr)
			}
		},
	}
}

func runRestore(ctx context.Context, opts restore.Options, stdout, stderr io.Writer) int {
	res, err := restore.Execute(ctx, opts, nil, stdout)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	fmt.Fprintf(stdout, "\nRestore summary: run=%s, verified_git_repos=%d, restored_dbs=%d, restored_dirs=%d, active_images=%d, missing_images=%d\n",
		res.Plan.RunID, res.VerifiedGitRepos, res.RestoredDBs, res.RestoredDirs, len(res.ActiveImages), len(res.MissingImages))
	return 0
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
