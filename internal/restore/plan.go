package restore

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	pgIdentRe   = regexp.MustCompile(`^[a-zA-Z0-9_]+$`)
	pathTokenRe = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
)

// DumpPath returns the virtual filename inside a restic database snapshot, matching
// qits-orchestrator's StdinFilename convention (<component>/databases/<database>.sql).
func DumpPath(component, database string) string {
	return filepath.ToSlash(filepath.Join(component, "databases", database+".sql"))
}

// BuildPlan selects a consistent run:<runId> from snapshots and partitions it into the owner-decided
// total-loss restore order:
//  1. qits-githost bare repositories (without GitHub)
//  2. PostgreSQL databases and /srv/<project>/<component>/<dir> directories (skipping qits-artifacts
//     and raw qits-database files)
func BuildPlan(snapshots []Snapshot, opts Options) (Plan, error) {
	srvRoot := strings.TrimSpace(opts.SrvRoot)
	if srvRoot == "" {
		srvRoot = "/srv"
	}
	stage := opts.Stage
	if stage == "" {
		stage = StageAll
	}

	if len(snapshots) == 0 {
		return Plan{}, fmt.Errorf("restic repository contains no snapshots")
	}

	normalized := make([]Snapshot, len(snapshots))
	for i, s := range snapshots {
		normalized[i] = normalizeSnapshot(s)
	}

	runID, selected, err := selectRun(normalized, strings.TrimSpace(opts.RunID))
	if err != nil {
		return Plan{}, err
	}

	plan := Plan{RunID: runID}

	// Keep only the newest snapshot per (project, component, kind, item) within the selected run.
	type itemKey struct {
		project, component, kind, item string
	}
	dedup := make(map[itemKey]Snapshot, len(selected))
	for _, s := range selected {
		item := s.ItemName
		if isDirectoryKind(s.Kind) && s.DirName != "" {
			item = s.DirName
		}
		key := itemKey{s.ProjectSlug, s.Component, canonicalKind(s.Kind), item}
		if prev, ok := dedup[key]; !ok || s.CreatedAt.After(prev.CreatedAt) {
			dedup[key] = s
		}
	}

	for _, s := range dedup {
		if s.ProjectSlug == "" || s.Component == "" {
			continue
		}
		if isExcludedComponent(s.Component) {
			plan.SkippedItems = append(plan.SkippedItems, fmt.Sprintf("%s/%s (%s:%s) — excluded from total-loss restore",
				s.ProjectSlug, s.Component, s.Kind, firstNonEmpty(s.DirName, s.ItemName)))
			continue
		}
		switch s.Kind {
		case KindDatabase:
			if !pgIdentRe.MatchString(s.ItemName) {
				return Plan{}, fmt.Errorf("snapshot %s has unsafe database identifier %q", s.ID, s.ItemName)
			}
			plan.Stage2Databases = append(plan.Stage2Databases, DBRestoreItem{
				SnapshotID:  s.ID,
				ProjectSlug: s.ProjectSlug,
				Component:   s.Component,
				Database:    s.ItemName,
				DumpPath:    DumpPath(s.Component, s.ItemName),
			})
		case KindDirectory, KindFiles:
			dirName := firstNonEmpty(s.DirName, s.ItemName, "data")
			if err := validatePathSegments(s.ProjectSlug, s.Component, dirName); err != nil {
				return Plan{}, fmt.Errorf("snapshot %s: %w", s.ID, err)
			}
			sourcePath, err := resolveSourcePath(s.Paths, s.ProjectSlug, s.Component, dirName)
			if err != nil {
				return Plan{}, fmt.Errorf("snapshot %s: %w", s.ID, err)
			}
			item := FileRestoreItem{
				SnapshotID:  s.ID,
				ProjectSlug: s.ProjectSlug,
				Component:   s.Component,
				DirName:     dirName,
				SourcePath:  sourcePath,
				TargetDir:   filepath.Join(srvRoot, s.ProjectSlug, s.Component, dirName),
			}
			if s.ProjectSlug == GithostProject && isGithostComponent(s.Component) {
				plan.Stage1Githost = append(plan.Stage1Githost, item)
			} else {
				plan.Stage2Files = append(plan.Stage2Files, item)
			}
		}
	}

	sort.Slice(plan.Stage1Githost, func(i, j int) bool {
		return plan.Stage1Githost[i].TargetDir < plan.Stage1Githost[j].TargetDir
	})
	sort.Slice(plan.Stage2Databases, func(i, j int) bool {
		a, b := plan.Stage2Databases[i], plan.Stage2Databases[j]
		if a.ProjectSlug != b.ProjectSlug {
			return a.ProjectSlug < b.ProjectSlug
		}
		if a.Component != b.Component {
			return a.Component < b.Component
		}
		return a.Database < b.Database
	})
	sort.Slice(plan.Stage2Files, func(i, j int) bool {
		return plan.Stage2Files[i].TargetDir < plan.Stage2Files[j].TargetDir
	})
	sort.Strings(plan.SkippedItems)

	if stage.Includes(StageGithost) && len(plan.Stage1Githost) == 0 {
		return Plan{}, fmt.Errorf("run %q has no qits-githost directory snapshot; total-loss restore requires restoring qits-githost bare repos from restic first (GitHub is not used as a backup)", runID)
	}

	return plan, nil
}

func selectRun(snapshots []Snapshot, requestedRunID string) (string, []Snapshot, error) {
	byRun := make(map[string][]Snapshot)
	latestTime := make(map[string]time.Time)
	hasGithost := make(map[string]bool)

	for _, s := range snapshots {
		if s.RunID == "" {
			continue
		}
		byRun[s.RunID] = append(byRun[s.RunID], s)
		if s.CreatedAt.After(latestTime[s.RunID]) {
			latestTime[s.RunID] = s.CreatedAt
		}
		if s.ProjectSlug == GithostProject && isGithostComponent(s.Component) && isDirectoryKind(s.Kind) {
			hasGithost[s.RunID] = true
		}
	}

	if requestedRunID != "" {
		snaps, ok := byRun[requestedRunID]
		if !ok || len(snaps) == 0 {
			return "", nil, fmt.Errorf("no restic snapshots found for run:%s", requestedRunID)
		}
		return requestedRunID, snaps, nil
	}

	if len(byRun) == 0 {
		return "", nil, fmt.Errorf("no restic snapshots carry a qits run:<runId> tag")
	}

	// Prefer the newest run that includes qits-githost; fall back to newest run overall.
	var bestID string
	var bestTime time.Time
	var bestHasGithost bool
	for id, t := range latestTime {
		gh := hasGithost[id]
		if bestID == "" ||
			(gh && !bestHasGithost) ||
			(gh == bestHasGithost && (t.After(bestTime) || (t.Equal(bestTime) && id > bestID))) {
			bestID = id
			bestTime = t
			bestHasGithost = gh
		}
	}
	return bestID, byRun[bestID], nil
}

func isDirectoryKind(kind string) bool {
	return kind == KindDirectory || kind == KindFiles
}

func canonicalKind(kind string) string {
	if isDirectoryKind(kind) {
		return KindDirectory
	}
	return kind
}

// normalizeSnapshot strips the leading "<project>/" prefix that qits-orchestrator writes on
// `component:<project>/<component>` tags, and normalizes legacy `kind:files` / bare `dir:` tags
// to the canonical `kind:directory`.
func normalizeSnapshot(s Snapshot) Snapshot {
	if slash := strings.IndexByte(s.Component, '/'); slash > 0 {
		prefix, rest := s.Component[:slash], s.Component[slash+1:]
		if s.ProjectSlug == "" {
			s.ProjectSlug = prefix
			s.Component = rest
		} else if prefix == s.ProjectSlug {
			s.Component = rest
		}
	}
	if s.Kind == "" && s.DirName != "" {
		s.Kind = KindDirectory
	}
	if isDirectoryKind(s.Kind) {
		s.Kind = KindDirectory
	}
	if s.ItemName == "" && s.DirName != "" {
		s.ItemName = s.DirName
	}
	return s
}

// resolveSourcePath determines the subpath inside a restic directory snapshot so
// `restic restore <id>:<sourcePath> --target <targetDir> --delete` extracts its contents directly
// into targetDir without double-nesting `/srv/<project>/<component>/<dir>`.
func resolveSourcePath(paths []string, project, component, dirName string) (string, error) {
	if len(paths) > 0 && strings.TrimSpace(paths[0]) != "" {
		raw := filepath.ToSlash(strings.TrimSpace(paths[0]))
		for _, seg := range strings.Split(raw, "/") {
			if seg == ".." {
				return "", fmt.Errorf("unsafe snapshot source path %q", paths[0])
			}
		}
		if !strings.HasPrefix(raw, "/") {
			return "", fmt.Errorf("snapshot source path %q must be absolute", paths[0])
		}
		clean := filepath.ToSlash(filepath.Clean(raw))
		if clean == "/" || clean == "." {
			return "", fmt.Errorf("snapshot source path %q cannot be root", paths[0])
		}
		return clean, nil
	}
	return "/srv/" + project + "/" + component + "/" + dirName, nil
}

func isGithostComponent(component string) bool {
	return component == GithostComponent || component == "qits-githost-goservice"
}

func isExcludedComponent(component string) bool {
	switch component {
	case ArtifactsComponent, "qits-artifacts-goservice",
		DatabaseComponent, "qits-database-oci":
		return true
	default:
		return false
	}
}

func validatePathSegments(parts ...string) error {
	for _, p := range parts {
		if p == "" || p == "." || p == ".." || !pathTokenRe.MatchString(p) {
			return fmt.Errorf("unsafe path segment %q", p)
		}
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
