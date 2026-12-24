//go:build port_pipeline || pipeline_s3

package phases

import (
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// The two sentences these phases read machine output by. The phases that shell docker and git are
// not unit-tested, but "is this container serving" and "did this push move anything" are pure
// functions — and each of them decided a boot wrongly once. Java: PipelinePhasesTest.
func TestPipelineServing(t *testing.T) {
	for _, c := range []struct {
		name, status string
		want         bool
	}{
		{"healthyServes", "Up 3 minutes (healthy)", true},
		{"startingDoesNotServeYet", "Up 6 seconds (health: starting)", false},
		{"unhealthyDoesNotServe", "Up 2 minutes (unhealthy)", false},
		// The one that reported qits-idp live while the deployer was failing it.
		{"restartingDoesNotServe", "Restarting (1) 4 seconds ago", false},
		// No healthcheck, no verdict: being up is the whole test.
		{"upWithoutAHealthcheckServes", "Up 11 seconds", true},
		{"anythingNotUpDoesNotServe", "Exited (137) 2 seconds ago", false},
		{"anythingNotUpDoesNotServe", "Created", false},
		{"anythingNotUpDoesNotServe", "Dead", false},
	} {
		if got := pipelineServing(c.status); got != c.want {
			t.Errorf("%s: serving(%q) = %v, want %v", c.name, c.status, got, c.want)
		}
	}
}

func pipelineTestEnvPush(lines ...string) proc.ProcessResult {
	return proc.ProcessResult{ExitCode: 0, Captured: lines, Tail: lines}
}

func TestPipelineUpToDate(t *testing.T) {
	for _, c := range []struct {
		name string
		push proc.ProcessResult
		want bool
	}{
		// git's own spelling — hyphens. The one the tenth proving run found unmatched.
		{"gitsHyphenatedSpellingIsUpToDate", pipelineTestEnvPush("Everything up-to-date"), true},
		{"theSpacedSpellingIsUpToDateToo", pipelineTestEnvPush("everything up to date"), true},
		// A push that moved a ref announced something, and both callers act on that.
		{"aPushThatMovedARefIsNotUpToDate", pipelineTestEnvPush(
			"To http://prod-qits-githost:8080/git/qits-eventstream",
			" * [new tag]   2026.812.101500 -> 2026.812.101500"), false},
		// git says it LAST, so a push whose captured head is full is read from the tail.
		{"theTailIsReadAsWellAsTheHead", proc.ProcessResult{ExitCode: 0,
			Captured: []string{"counting objects"}, Tail: []string{"Everything up-to-date"},
			Truncated: true}, true},
	} {
		if got := pipelineUpToDate(c.push); got != c.want {
			t.Errorf("%s: upToDate = %v, want %v", c.name, got, c.want)
		}
	}
}

// --- what a deployment row says ----------------------------------------------------------------
//
// The wait itself needs a deployer, a ci and a docker, so what is tested is the sentence it reads
// a row by: ACTIVE ends the wait as a success, every terminal word ends it as a warning, and
// anything else keeps it going. The outcome's SHAPE is the warning — the wait notes an outcome
// starting with ACTIVE and warns about the rest — so these assertions read it that way.
func TestPipelineDeploymentVerdict(t *testing.T) {
	for _, c := range []struct {
		name, status, container, detail, want string
	}{
		{"anActiveRowEndsTheWaitWithItsContainer", "ACTIVE", "qits-pd-qits-ci-f325ef80", "",
			"ACTIVE qits-pd-qits-ci-f325ef80"},
		{"aFailedRowEndsTheWaitAsAWarning", "FAILED", "", "the container never got healthy",
			"DEPLOY FAILED: the container never got healthy"},
		// The deployer's refined words, and the reason this list leads rather than follows: a
		// status this program does not know reads as "still working" and costs the wait its whole
		// timeout. A rolled-back deployment left the SERVICE serving, but not this commit — same
		// warning.
		{"theRefinedTerminalWordsEndTheWaitTheSameWay", "ROLLED_BACK", "", "restored the predecessor",
			"DEPLOY ROLLED_BACK: restored the predecessor"},
		{"theRefinedTerminalWordsEndTheWaitTheSameWay", "SUPERSEDED", "", "a newer deployment took over",
			"DEPLOY SUPERSEDED: a newer deployment took over"},
		{"theRefinedTerminalWordsEndTheWaitTheSameWay", "GONE", "", "no container answers for this row",
			"DEPLOY GONE: no container answers for this row"},
		// A terminal row with nothing to say still says something.
		{"aTerminalRowWithoutADetailStillReads", "IMAGE_MISSING", "", "", "DEPLOY IMAGE_MISSING: no detail"},
		// Everything the deployer is still working on keeps the wait waiting.
		{"anUnfinishedRowIsNoVerdict", "PENDING", "", "", ""},
		{"anUnfinishedRowIsNoVerdict", "DEPLOYING", "", "", ""},
		{"anUnfinishedRowIsNoVerdict", "", "", "", ""},
	} {
		got := pipelineDeploymentVerdict(c.status, c.container, c.detail)
		if got != c.want {
			t.Errorf("%s: verdict(%q) = %q, want %q", c.name, c.status, got, c.want)
		}
		if c.status != "ACTIVE" && strings.HasPrefix(got, "ACTIVE") {
			t.Errorf("%s: %q starts with ACTIVE", c.name, got)
		}
	}
}

// --- an environment may not be called after a project -----------------------------------------

// An environment name and a project slug no longer collide in the ROUTING, and the refusal stands
// anyway. The edge reads a host positionally — <app>[.<env>].<project>.<domain> — so neither name
// can take the other's place. What is left is a pair of names no person can tell apart, and this
// is the one moment either of them can still be changed.
func TestPipelineAnEnvironmentNamedAfterAProjectIsRefusedAndTheMessageSaysWhy(t *testing.T) {
	refusal, ok := pipelineEnvironmentNameRefusal("acme", []string{"qits", "acme"})
	if !ok {
		t.Fatal("no refusal")
	}
	for _, want := range []string{"acme", "ci.acme.acme.<domain>", "--platform-env"} {
		if !strings.Contains(refusal, want) {
			t.Errorf("refusal lacks %q: %s", want, refusal)
		}
	}
}

// Case is not a difference: a DNS label is compared lowercase wherever it is read.
func TestPipelineTheComparisonIsNotCaseSensitive(t *testing.T) {
	if _, ok := pipelineEnvironmentNameRefusal(" Acme ", []string{"acme"}); !ok {
		t.Error("no refusal")
	}
}

// Every other name passes, including one that merely contains a slug.
func TestPipelineANameNoProjectHoldsIsFine(t *testing.T) {
	for _, c := range []struct {
		wanted string
		slugs  []string
	}{
		{"prod", []string{"qits", "acme"}},
		{"acme-staging", []string{"acme"}},
		// No project list is no refusal: the check is evidence, not a gate.
		{"acme", nil},
	} {
		if refusal, ok := pipelineEnvironmentNameRefusal(c.wanted, c.slugs); ok {
			t.Errorf("%s refused: %s", c.wanted, refusal)
		}
	}
}

func pipelineTestEnvStatus(names string, temporary, staging bool, until string) string {
	return `{"serial":"ab12","names":[` + names + `],"notBefore":"2026-01-01T00:00:00Z",` +
		`"notAfter":"` + until + `","staging":` + pipelineTestEnvBool(staging) + `,"mode":"writer",` +
		`"holders":[],"temporary":` + pipelineTestEnvBool(temporary) + `,"ownSets":[]}`
}

func pipelineTestEnvBool(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// Java: CertificateReadyTest.whatACertificateLacksIsNamed.
func TestPipelineWhatACertificateLacksIsNamed(t *testing.T) {
	names := []string{"qits-dev.eu", "*.qits.qits-dev.eu"}
	now, _ := time.Parse(time.RFC3339, "2026-12-23T00:00:00Z")
	both := `"qits-dev.eu","*.qits.qits-dev.eu"`
	for _, c := range []struct {
		status string
		check  func(string) bool
		want   string
	}{
		{pipelineTestEnvStatus(both, false, false, "2027-01-23T00:00:00Z"),
			func(s string) bool { return s == "" }, "nothing"},
		{pipelineTestEnvStatus(both, false, false, "2026-12-23T12:00:00Z"),
			func(s string) bool { return strings.Contains(s, "ends at 2026-12-23T12:00:00Z") }, "ends at"},
		{pipelineTestEnvStatus(`"qits-dev.eu"`, false, false, "2027-01-23T00:00:00Z"),
			func(s string) bool { return strings.HasSuffix(s, "does not name *.qits.qits-dev.eu") }, "does not name"},
		{pipelineTestEnvStatus(both, false, true, "2027-01-23T00:00:00Z"),
			func(s string) bool { return strings.Contains(s, "staging") }, "staging"},
		// What the service answers before it holds any.
		{`{"serial":null,"names":null,"notAfter":null,"staging":null,"temporary":null}`,
			func(s string) bool { return strings.Contains(s, "no Let's Encrypt certificate") }, "none"},
	} {
		got, err := pipelineCertificateLacks(pipelineJSON(c.status), names, now)
		if err != nil || !c.check(got) {
			t.Errorf("%s: got %q, %v", c.want, got, err)
		}
	}
}
