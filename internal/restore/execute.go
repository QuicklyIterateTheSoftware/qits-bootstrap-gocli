package restore

import (
	"context"
	"fmt"
	"io"
	"sort"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
)

// Execute runs the owner-mandated three-stage total-loss restore flow.
//
// Stage 1: Restore qits-githost bare repositories directly from restic (no GitHub dependency) and
//
//	optionally verify them with git fsck --connectivity-only.
//
// Stage 2: Prepopulate PostgreSQL databases from uncompressed restic dumps (keeping NotBackedUp
//
//	tables schema-only) and restore /srv/<project>/<component>/<name> directories.
//
// Stage 3: Inspect restored qits-deployments state across all projects (qits, nodes, public, ...)
//
//	and identify active image versions/tags missing in the empty qits-artifacts registry so
//	they can be rebuilt and republished from the restored git repos without hitting 404s.
func Execute(ctx context.Context, opts Options, runner Runner, out io.Writer) (Result, error) {
	if err := opts.Validate(); err != nil {
		return Result{}, err
	}
	if runner == nil {
		runner = NewExecRunner(opts)
	}
	if out == nil {
		out = io.Discard
	}
	stage := opts.Stage
	if stage == "" {
		stage = StageAll
	}

	var result Result
	if stage.Includes(StageGithost) || stage.Includes(StageState) {
		snapshots, err := runner.ListSnapshots(ctx)
		if err != nil {
			return Result{}, err
		}
		plan, err := BuildPlan(snapshots, opts)
		if err != nil {
			return Result{}, err
		}
		result.Plan = plan
		fmt.Fprintf(out, "Selected backup run: %s\n", plan.RunID)
		for _, skipped := range plan.SkippedItems {
			fmt.Fprintf(out, "  skip: %s\n", skipped)
		}
	}

	// Stage 1: qits-githost bare repositories directly from restic.
	if stage.Includes(StageGithost) {
		fmt.Fprintf(out, "\n[Stage 1/3] Restore qits-githost bare repositories from restic (no GitHub)\n")
		for _, item := range result.Plan.Stage1Githost {
			fmt.Fprintf(out, "  %s -> %s (snapshot %s)\n", item.Component+"/"+item.DirName, item.TargetDir, shortID(item.SnapshotID))
			if opts.DryRun {
				continue
			}
			if err := runner.RestoreFiles(ctx, item.SnapshotID, item.SourcePath, item.TargetDir); err != nil {
				return result, fmt.Errorf("stage 1 (githost): %w", err)
			}
			result.RestoredDirs++
			if opts.VerifyGit {
				n, err := runner.VerifyBareRepos(ctx, item.TargetDir)
				if err != nil {
					return result, fmt.Errorf("stage 1 (verify git): %w", err)
				}
				result.VerifiedGitRepos += n
				fmt.Fprintf(out, "  verified %d bare git repositories in %s\n", n, item.TargetDir)
			}
		}
	}

	// Stage 2: Prepopulate PostgreSQL databases and /srv/<project>/<component>/<name> directories.
	if stage.Includes(StageState) {
		fmt.Fprintf(out, "\n[Stage 2/3] Prepopulate PostgreSQL databases and /srv directories from restic\n")
		for _, db := range result.Plan.Stage2Databases {
			fmt.Fprintf(out, "  db %s/%s -> %s (snapshot %s, %s)\n",
				db.ProjectSlug, db.Component, db.Database, shortID(db.SnapshotID), db.DumpPath)
			if opts.DryRun {
				continue
			}
			if err := runner.EnsureDatabase(ctx, opts.PostgresDSN, db.Database); err != nil {
				return result, fmt.Errorf("stage 2 (ensure db %s): %w", db.Database, err)
			}
			if err := runner.RestoreDatabase(ctx, db.SnapshotID, db.DumpPath, opts.PostgresDSN, db.Database); err != nil {
				return result, fmt.Errorf("stage 2 (restore db %s): %w", db.Database, err)
			}
			result.RestoredDBs++
		}
		for _, dir := range result.Plan.Stage2Files {
			fmt.Fprintf(out, "  dir %s/%s/%s -> %s (snapshot %s)\n",
				dir.ProjectSlug, dir.Component, dir.DirName, dir.TargetDir, shortID(dir.SnapshotID))
			if opts.DryRun {
				continue
			}
			if err := runner.RestoreFiles(ctx, dir.SnapshotID, dir.SourcePath, dir.TargetDir); err != nil {
				return result, fmt.Errorf("stage 2 (restore dir %s): %w", dir.TargetDir, err)
			}
			result.RestoredDirs++
		}
	}

	// Stage 3: Reconcile active images across all projects against restored qits-deployments state.
	if stage.Includes(StageReconcile) {
		fmt.Fprintf(out, "\n[Stage 3/3] Reconcile active images across all projects against restored state\n")
		if opts.DryRun && opts.PostgresDSN == "" {
			fmt.Fprintf(out, "  dry-run: skipping live qits_deployments query (no --postgres-dsn provided)\n")
			return result, nil
		}
		active, err := runner.QueryActiveDeployments(ctx, opts.PostgresDSN)
		if err != nil {
			return result, fmt.Errorf("stage 3 (query deployments): %w", err)
		}
		sort.Slice(active, func(i, j int) bool {
			if active[i].ProjectSlug != active[j].ProjectSlug {
				return active[i].ProjectSlug < active[j].ProjectSlug
			}
			if active[i].ApplicationName != active[j].ApplicationName {
				return active[i].ApplicationName < active[j].ApplicationName
			}
			return active[i].EnvironmentName < active[j].EnvironmentName
		})
		for i := range active {
			if opts.RegistryURL != "" {
				present, err := runner.HasRegistryImage(ctx, opts.RegistryURL, active[i].ImageRepository, active[i].ImageTag)
				if err != nil {
					return result, fmt.Errorf("stage 3 (check registry %s:%s): %w", active[i].ImageRepository, active[i].ImageTag, err)
				}
				active[i].Present = present
			}
			status := "REBUILD/REPUBLISH"
			if active[i].Present {
				status = "PRESENT"
			} else {
				result.MissingImages = append(result.MissingImages, active[i])
			}
			fmt.Fprintf(out, "  [%s] %s/%s (%s) version=%s commit=%s -> %s:%s\n",
				status, active[i].ProjectSlug, active[i].ApplicationName, active[i].EnvironmentName,
				active[i].Version, shortID(active[i].CommitSHA), active[i].ImageRepository, active[i].ImageTag)
		}
		result.ActiveImages = active
	}

	return result, nil
}

// Phases wraps the three-stage restore flow as engine.Phase items so it integrates cleanly with
// qits-bootstrap's phase engine and progress display.
func Phases(opts Options, runner Runner) []engine.Phase {
	stage := opts.Stage
	if stage == "" {
		stage = StageAll
	}
	if runner == nil {
		runner = NewExecRunner(opts)
	}
	var plan Plan
	var phases []engine.Phase

	if stage.Includes(StageGithost) || stage.Includes(StageState) {
		phases = append(phases, engine.Phase{
			ID:    "restore-plan",
			Title: "inspect restic snapshots and plan total-loss restore",
			Action: func(ctx context.Context, pc engine.PhaseContext) error {
				snaps, err := runner.ListSnapshots(ctx)
				if err != nil {
					return err
				}
				p, err := BuildPlan(snaps, opts)
				if err != nil {
					return err
				}
				plan = p
				pc.Note(fmt.Sprintf("run %s: %d githost, %d db, %d dir",
					plan.RunID, len(plan.Stage1Githost), len(plan.Stage2Databases), len(plan.Stage2Files)))
				return nil
			},
		})
	}
	if stage.Includes(StageGithost) {
		phases = append(phases, engine.Phase{
			ID:    "restore-githost",
			Title: "restore qits-githost bare repositories from restic",
			Action: func(ctx context.Context, pc engine.PhaseContext) error {
				for _, item := range plan.Stage1Githost {
					pc.Log(fmt.Sprintf("  %s -> %s (%s)", item.Component+"/"+item.DirName, item.TargetDir, shortID(item.SnapshotID)))
					if opts.DryRun {
						continue
					}
					if err := runner.RestoreFiles(ctx, item.SnapshotID, item.SourcePath, item.TargetDir); err != nil {
						return err
					}
					if opts.VerifyGit {
						n, err := runner.VerifyBareRepos(ctx, item.TargetDir)
						if err != nil {
							return err
						}
						pc.Note(fmt.Sprintf("verified %d bare repos", n))
					}
				}
				return nil
			},
		})
	}
	if stage.Includes(StageState) {
		phases = append(phases, engine.Phase{
			ID:    "restore-databases",
			Title: "prepopulate PostgreSQL databases from restic dumps",
			Action: func(ctx context.Context, pc engine.PhaseContext) error {
				for _, db := range plan.Stage2Databases {
					pc.Log(fmt.Sprintf("  %s/%s -> %s (%s)", db.ProjectSlug, db.Component, db.Database, shortID(db.SnapshotID)))
					if opts.DryRun {
						continue
					}
					if err := runner.EnsureDatabase(ctx, opts.PostgresDSN, db.Database); err != nil {
						return err
					}
					if err := runner.RestoreDatabase(ctx, db.SnapshotID, db.DumpPath, opts.PostgresDSN, db.Database); err != nil {
						return err
					}
				}
				pc.Note(fmt.Sprintf("%d databases", len(plan.Stage2Databases)))
				return nil
			},
		})
		phases = append(phases, engine.Phase{
			ID:    "restore-files",
			Title: "restore /srv/<project>/<component>/<name> directories from restic",
			Action: func(ctx context.Context, pc engine.PhaseContext) error {
				for _, dir := range plan.Stage2Files {
					pc.Log(fmt.Sprintf("  %s/%s/%s -> %s (%s)", dir.ProjectSlug, dir.Component, dir.DirName, dir.TargetDir, shortID(dir.SnapshotID)))
					if opts.DryRun {
						continue
					}
					if err := runner.RestoreFiles(ctx, dir.SnapshotID, dir.SourcePath, dir.TargetDir); err != nil {
						return err
					}
				}
				pc.Note(fmt.Sprintf("%d directories", len(plan.Stage2Files)))
				return nil
			},
		})
	}
	if stage.Includes(StageReconcile) {
		phases = append(phases, engine.Phase{
			ID:    "restore-reconcile-images",
			Title: "reconcile active images across all projects against restored deployments",
			Action: func(ctx context.Context, pc engine.PhaseContext) error {
				if opts.DryRun && opts.PostgresDSN == "" {
					pc.Note("dry-run (no postgres DSN)")
					return nil
				}
				active, err := runner.QueryActiveDeployments(ctx, opts.PostgresDSN)
				if err != nil {
					return err
				}
				missing := 0
				for _, img := range active {
					present := false
					if opts.RegistryURL != "" {
						var err error
						present, err = runner.HasRegistryImage(ctx, opts.RegistryURL, img.ImageRepository, img.ImageTag)
						if err != nil {
							return err
						}
					}
					if !present {
						missing++
						pc.Log(fmt.Sprintf("  rebuild %s:%s (project %s, env %s, commit %s)",
							img.ImageRepository, img.ImageTag, img.ProjectSlug, img.EnvironmentName, shortID(img.CommitSHA)))
					}
				}
				pc.Note(fmt.Sprintf("%d active, %d to rebuild/republish", len(active), missing))
				return nil
			},
		})
	}
	return phases
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
