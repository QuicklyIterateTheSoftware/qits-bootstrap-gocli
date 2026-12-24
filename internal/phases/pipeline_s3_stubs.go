//go:build pipeline_s3 && !port_pipeline

package phases

// STAND-INS FOR THE PipelinePhases NAMES SLICE 3 CALLS IN OTHER SLICES (2: the train, 4: the
// public identity), named and typed by the slice rules so the lead deletes this file at the join.
// The ones the slice-3 tests run through are faithful ports of the Java.

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/estate"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// pushMain is slice 2's PipelinePhases.pushMain.
func (p *pipelinePhases) pushMain(ctx context.Context, pc engine.PhaseContext, name, src string) error {
	b := p.boot
	repo := model.Repo(name)
	pc.Status("pushing " + repo + " to main")
	bearer, err := b.GithostToken(ctx)
	if err != nil {
		return err
	}
	first, err := b.Git.Push(ctx, src, b.GitURL(name), []string{"qits.token=" + b.Config.PushToken},
		"main:refs/heads/main", b.Config.PushToken, bearer, pc.Log)
	if err != nil {
		return err
	}
	if pipelineBehind(first) {
		pc.Log("  " + repo + "'s main on the git host is ahead of this checkout — a release " +
			"merged into it; left as it is")
		return nil
	}
	if !first.OK() {
		_, err := b.Push(ctx, pc, repo+" to main", src, b.GitURL(name),
			[]string{"qits.token=" + b.Config.PushToken}, "main:refs/heads/main")
		return err
	}
	return nil
}

// pipelineBehind is slice 2's PipelinePhases.behind.
func pipelineBehind(push proc.ProcessResult) bool {
	if push.OK() {
		return false
	}
	for _, line := range push.Tail {
		if strings.Contains(line, "[rejected]") &&
			(strings.Contains(line, "fetch first") || strings.Contains(line, "non-fast-forward")) {
			return true
		}
	}
	return false
}

// pipelineNewerRelease is slice 2's PipelinePhases.newerRelease.
func pipelineNewerRelease(live, seed string) bool {
	return estate.ReleaseVersion.MatchString(live) && pipelineCompareRelease(live, seed) > 0
}

// pipelineCompareRelease is slice 2's PipelinePhases.compareRelease.
func pipelineCompareRelease(a, b string) int {
	left, right := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(left), len(right)); i++ {
		var l, r int64
		var err error
		if i < len(left) {
			if l, err = strconv.ParseInt(left[i], 10, 64); err != nil {
				return strings.Compare(a, b)
			}
		}
		if i < len(right) {
			if r, err = strconv.ParseInt(right[i], 10, 64); err != nil {
				return strings.Compare(a, b)
			}
		}
		if l != r {
			if l < r {
				return -1
			}
			return 1
		}
	}
	return 0
}

// release is slice 2's PipelinePhases.release phase (only its id here).
func (p *pipelinePhases) release(name string) engine.Phase {
	return engine.Phase{ID: "release-" + name, Title: "stub",
		Action: func(context.Context, engine.PhaseContext) error { return nil }}
}

// deploy is slice 2's PipelinePhases.deploy phase (only its id here).
func (p *pipelinePhases) deploy(name, application string) engine.Phase {
	return engine.Phase{ID: "deploy-" + name, Title: "stub",
		Action: func(context.Context, engine.PhaseContext) error { return nil }}
}

// projectSlugs is slice 4's PipelinePhases.projectSlugs(): a courtesy read that never ends the run.
func (p *pipelinePhases) projectSlugs(ctx context.Context) []string {
	listing, err := p.boot.Projects.Projects(ctx)
	if err != nil {
		return []string{}
	}
	return pipelineProjectSlugs(listing)
}

// pipelineProjectSlugs is slice 4's PipelinePhases.projectSlugs(listing).
func pipelineProjectSlugs(listing api.Response) []string {
	slugs := []string{}
	if !listing.OK() {
		return slugs
	}
	for _, entry := range api.Parse(listing.Body).Path("entries").Elements() {
		slug := api.Text(entry.Path("project"), "slug")
		if strings.TrimSpace(slug) != "" && !slices.Contains(slugs, slug) {
			slugs = append(slugs, slug)
		}
	}
	return slugs
}
