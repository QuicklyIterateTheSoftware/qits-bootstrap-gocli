package phases

import (
	"context"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// deployLogStreamPrefix marks a line as the deployer's rather than the boot's.
const deployLogStreamPrefix = "  pd| "

// deployLogStreamDocker is the slice of platform.Docker the stream reads.
type deployLogStreamDocker interface {
	RunningNames(ctx context.Context) []string
	LogsSince(ctx context.Context, container, since string) []string
}

// deployLogStream is THE DEPLOYER'S OWN ACCOUNT OF A DEPLOYMENT, read out loud while a phase waits
// for it. Java: phases.DeployLogStream.
//
// The build half of a wait already talks (ci|); the deploy half was silent between "run green"
// and "row ACTIVE", which on a slow image pull or a health gate is minutes of nothing. The deployer
// says what it is doing in its log — `Registered qits-observability in environment prod`,
// `Deployed qits-observability@<sha> into prod (<container>)` — so this relays those lines, the
// same way the ci relay reads the run.
//
// THE SOURCE IS docker logs, NOT AN EVENT FEED. The bus is in the seed since 2026-08-10, so it does
// answer by the time the deploy waits run — but what this relay wants is the deployer's own account
// of one application, which is a log line and not an event, and the docker socket is the one thing
// the whole program cannot run without. Timestamps come from docker (--timestamps), so "what is new
// since the last poll" is a since-filter rather than a diff, and the deployer is found fresh on
// every read because a self-update hand-off renames its container mid-boot.
//
// NEVER FAILS A PHASE. A deployer that is mid-cutover, a log read that errors, a stamp that does
// not parse — all mean this poll has nothing to relay, and the wait goes on exactly as it did
// before this existed.
type deployLogStream struct {
	docker           deployLogStreamDocker
	pc               engine.PhaseContext
	application      string
	deployerAlias    string
	deployerPdPrefix string
	// since is the boundary: only lines stamped after it are new. Starts at the wait, so an old
	// boot's lines stay out.
	since time.Time
}

func newDeployLogStream(docker deployLogStreamDocker, pc engine.PhaseContext, application, deployerAlias,
	deployerPdPrefix string) *deployLogStream {
	return &deployLogStream{docker: docker, pc: pc, application: application, deployerAlias: deployerAlias,
		deployerPdPrefix: deployerPdPrefix, since: time.Now()}
}

// follow relays what the deployer has said about this application since the last call.
func (s *deployLogStream) follow(ctx context.Context) {
	deployer, ok := s.deployerContainer(ctx)
	if !ok {
		return
	}
	// A read that fails answers no lines (platform.Docker.LogsSince), which is this poll having
	// nothing to relay.
	raw := s.docker.LogsSince(ctx, deployer, s.since.UTC().Format(time.RFC3339Nano))
	for _, line := range deployLogStreamFresh(raw, s.since, s.application) {
		s.pc.Log(deployLogStreamPrefix + line)
	}
	s.since = deployLogStreamLastStamp(raw, s.since)
}

// deployerContainer is the deployer's container, found on every poll: the seed compose service
// carries the wire alias, and the self-update hand-off replaces it with a qits-pd-… one of its own.
func (s *deployLogStream) deployerContainer(ctx context.Context) (string, bool) {
	for _, name := range s.docker.RunningNames(ctx) {
		if name == s.deployerAlias || strings.HasPrefix(name, s.deployerPdPrefix) {
			return name, true
		}
	}
	return "", false
}

// deployLogStreamFresh is the lines about this application that are stamped after since, without
// their stamps.
//
// docker logs --since includes lines AT the given moment, so the boundary is compared again here,
// on parsed stamps. The application filter is what keeps another service's telemetry noise out of
// a wait that is only about this one; whatever the deployer says about the deployment names the
// application, and lines it cannot recognise stay in the deployer's own log.
func deployLogStreamFresh(stamped []string, since time.Time, application string) []string {
	var out []string
	for _, line := range stamped {
		stamp, ok := deployLogStreamStamp(line)
		if !ok || !stamp.After(since) {
			continue
		}
		text := line[strings.Index(line, " ")+1:]
		if strings.Contains(text, application) {
			out = append(out, proc.Clean(text))
		}
	}
	return out
}

// deployLogStreamLastStamp is the newest stamp in the read, filtered or not, so noise is never
// read twice.
func deployLogStreamLastStamp(stamped []string, since time.Time) time.Time {
	last := since
	for _, line := range stamped {
		if stamp, ok := deployLogStreamStamp(line); ok && stamp.After(last) {
			last = stamp
		}
	}
	return last
}

// deployLogStreamStamp is the docker timestamp leading a log line, or false when the line carries
// none it can read.
func deployLogStreamStamp(line string) (time.Time, bool) {
	space := strings.Index(line, " ")
	if space <= 0 {
		return time.Time{}, false
	}
	stamp, err := time.Parse(time.RFC3339Nano, line[:space])
	if err != nil {
		return time.Time{}, false
	}
	return stamp, true
}
