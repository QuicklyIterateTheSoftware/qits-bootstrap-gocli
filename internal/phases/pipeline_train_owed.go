//go:build port_pipeline || pipeline_s2

package phases

// --- the train: what a release owes its consumers, and main's push ---------------------------

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/estate"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/graph"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// PipelineBumped is the ecosystems whose releases qits-maintenance tracks for a consumer's bump.
var PipelineBumped = map[graph.Ecosystem]bool{graph.Maven: true, graph.NPM: true,
	graph.Docker: true, graph.Go: true}

// pipelineNewerRelease is whether live is a release version newer than seed.
func pipelineNewerRelease(live, seed string) bool {
	return live != "" && estate.ReleaseVersion.MatchString(live) &&
		pipelineCompareRelease(live, seed) > 0
}

// recordRelease records what a released repository publishes at version, for the consumers after
// it. A publish: if-changed artifact is left out: a release that did not change it does not publish
// it.
func (p *pipelinePhases) recordRelease(ctx context.Context, name, version string) error {
	if strings.TrimSpace(version) == "" {
		return nil
	}
	e, err := p.boot.Estate(ctx)
	if err != nil {
		return err
	}
	for _, coordinate := range pipelineAskable(e.Publishes(name), e.PublishedIfChanged(name)) {
		if PipelineBumped[coordinate.Ecosystem] {
			p.released[coordinate] = version
		}
	}
	return nil
}

// pipelineAskable is the packages a release version must hold: its declared ones less the
// conditional ones, in the declared order.
func pipelineAskable(published, ifChanged []graph.Coordinate) []graph.Coordinate {
	askable := []graph.Coordinate{}
	for _, coordinate := range published {
		if !slices.Contains(ifChanged, coordinate) && !slices.Contains(askable, coordinate) {
			askable = append(askable, coordinate)
		}
	}
	return askable
}

// pipelineOwing is one entry of what a consumer owes: a coordinate and the version its producer
// released (Java: an entry of the Map<Coordinate, String> owed answers, in its order).
type pipelineOwing struct {
	Coordinate graph.Coordinate
	Version    string
}

// pipelineOwed is WHAT A CONSUMER OWES: each of its pins at a release version whose producer
// released in this train, with the version it released. A pin that is not at a release version (a
// snapshot, an npm semver) is not bumped to one, so it owes nothing here.
func pipelineOwed(pins []graph.Pin, released map[graph.Coordinate]string) []pipelineOwing {
	owed := []pipelineOwing{}
	for _, pin := range pins {
		version, ok := released[pin.Coordinate]
		if ok && pin.Version != "" && estate.ReleaseVersion.MatchString(pin.Version) {
			at := slices.IndexFunc(owed, func(o pipelineOwing) bool { return o.Coordinate == pin.Coordinate })
			if at >= 0 {
				owed[at].Version = version
			} else {
				owed = append(owed, pipelineOwing{Coordinate: pin.Coordinate, Version: version})
			}
		}
	}
	return owed
}

// awaitMaintenance WAITS UNTIL qits-maintenance KNOWS EVERY VERSION THE CONSUMER OWES — before its
// request opens, so the request's pre-run bump moves the pins to them (qits-4064).
//
// The signal is GET /maintenance/api/repositories/<name>: each pin there carries latest, the newest
// release qits-maintenance knows of what it names. Maintenance moves latest only once the
// producer's release request is FINALIZED and its SoftwareRelease has come in, and the bump it owes
// is computed from that same value. So when every owed pin's latest has reached the version
// released here, the owed bump is known. A 404 is a repository maintenance has not scanned yet; the
// main push above asks for that scan.
func (p *pipelinePhases) awaitMaintenance(ctx context.Context, pc engine.PhaseContext, name string) error {
	b := p.boot
	e, err := b.Estate(ctx)
	if err != nil {
		return err
	}
	owed := pipelineOwed(e.Consumes(name), p.released)
	if len(owed) == 0 {
		return nil
	}
	repo := model.Repo(name)
	pc.Log("  " + repo + " owes " + pipelineDescribe(owed) + " — waiting for qits-maintenance")
	_, err = engine.Await(ctx, pc, "qits-maintenance to know what "+repo+" owes",
		b.Config.MaintenanceTimeout, b.Config.PollInterval, func(ctx context.Context) (engine.Poll[bool], error) {
			answer, err := b.Maintenance.Repository(ctx, repo)
			if err != nil {
				return engine.Poll[bool]{}, err
			}
			if answer.Status == 404 {
				return engine.PollPending[bool](repo + " is not scanned yet"), nil
			}
			if !answer.OK() {
				return engine.PollPending[bool]("qits-maintenance answered " + answer.Describe()), nil
			}
			missing := pipelineMaintenanceMissing(api.Parse(answer.Body), owed)
			if len(missing) == 0 {
				return engine.PollDone(true, "known"), nil
			}
			return engine.PollPending[bool]("not known yet: " + strings.Join(missing, ", ")), nil
		})
	var timeout *engine.TimeoutError
	if errors.As(err, &timeout) {
		return errors.New("qits-maintenance did not learn what " + repo + " owes in " +
			strconv.FormatInt(int64(b.Config.MaintenanceTimeout.Seconds()), 10) +
			"s (QITS_MAINTENANCE_TIMEOUT), so its request would not carry the bump. " + timeout.Error())
	}
	return err
}

// pipelineMaintenanceMissing is each owed pin whose latest in the maintenance answer is below the
// released version.
func pipelineMaintenanceMissing(repository api.Node, owed []pipelineOwing) []string {
	missing := []string{}
	for _, o := range owed {
		latest, ok := pipelineLatestOf(repository, o.Coordinate)
		if !ok || pipelineCompareRelease(latest, o.Version) < 0 {
			line := o.Coordinate.Name + " " + o.Version
			if ok {
				line += " (latest " + latest + ")"
			}
			missing = append(missing, line)
		}
	}
	return missing
}

// pipelineLatestOf is the latest maintenance lists for one coordinate, as a calver, or false. A Go
// pin is named by its module path there (qits.<domain>/<repository>) and versioned
// v0.YYYYMMDD.HHMMSS; both are mapped to the names this program reads.
func pipelineLatestOf(repository api.Node, coordinate graph.Coordinate) (string, bool) {
	ecosystem := strings.ToLower(coordinate.Ecosystem.String())
	for _, pin := range repository.Path("pins").Elements() {
		if !strings.EqualFold(ecosystem, api.Text(pin, "ecosystem")) {
			continue
		}
		name := api.Text(pin, "name")
		golang := coordinate.Ecosystem == graph.Go
		if golang && strings.Contains(name, "/") {
			name = model.DeclaredModuleName(name)
		}
		latest := api.Text(pin, "latest")
		if name == coordinate.Name && strings.TrimSpace(latest) != "" {
			if golang {
				return model.ReleaseOrSelf(latest), true
			}
			return latest, true
		}
	}
	return "", false
}

// pipelineCompareRelease is two release versions compared part by part as numbers; any other text
// as text.
func pipelineCompareRelease(a, b string) int {
	left := strings.Split(a, ".")
	right := strings.Split(b, ".")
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

func pipelineDescribe(owed []pipelineOwing) string {
	parts := make([]string, 0, len(owed))
	for _, o := range owed {
		parts = append(parts, o.Coordinate.Name+" "+o.Version)
	}
	return strings.Join(parts, ", ")
}

// pushMain is main, pushed as itself. A git host whose main is AHEAD of this checkout refuses the
// push as a non-fast-forward: a request of an earlier run merged its release into it. That main is
// left as it is.
func (p *pipelinePhases) pushMain(ctx context.Context, pc engine.PhaseContext, name, src string) error {
	b := p.boot
	repo := model.Repo(name)
	pc.Status("pushing " + repo + " to main")
	token, err := b.GithostToken(ctx)
	if err != nil {
		return err
	}
	first, err := b.Git.Push(ctx, src, b.GitURL(name), []string{"qits.token=" + b.Config.PushToken},
		"main:refs/heads/main", b.Config.PushToken, token, pc.Log)
	if err != nil {
		return err
	}
	if pipelineBehind(first) {
		pc.Log("  " + repo + "'s main on the git host is ahead of this checkout — a release " +
			"merged into it; left as it is")
		return nil
	}
	if !first.OK() {
		if _, err := b.Push(ctx, pc, repo+" to main", src, b.GitURL(name),
			[]string{"qits.token=" + b.Config.PushToken}, "main:refs/heads/main"); err != nil {
			return err
		}
	}
	return nil
}

// pipelineBehind is whether a push was refused because the remote branch has commits this one
// lacks.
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
