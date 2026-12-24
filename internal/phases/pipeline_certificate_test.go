//go:build port_pipeline || pipeline_s3

package phases

import (
	"context"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// CERTIFICATE-READY: NOTHING IS DEPLOYED BEFORE THE LET'S ENCRYPT CERTIFICATE IS HELD (qits-4836).
// The log lines are what qits-certificates-goservice prints, behind docker's prefix (the shared
// certificateOrdersOrdering / certificateOrdersFailedLine). Java: CertificateReadyTest.

const (
	pipelineTestEnvCertStatus = "GET http://prod-qits-certificates-goservice:8080" +
		"/certificates/api/public-certificate/status"
	pipelineTestEnvCertService = "qits_prod-qits-certificates-goservice"
)

var (
	pipelineTestEnvCertTemporary = pipelineTestEnvStatus(`"qits-dev.eu","*.qits-dev.eu","*.qits.qits-dev.eu"`,
		true, false, "2099-01-01T00:00:00Z")
	pipelineTestEnvCertHeld = pipelineTestEnvStatus(`"qits-dev.eu","*.qits-dev.eu","*.qits.qits-dev.eu"`,
		false, false, "2099-01-01T00:00:00Z")
)

// pipelineTestEnvCert is one CertificateReadyTest: what the service's log holds (a test adds to it
// when the phase restarts the service), and how often it was restarted.
type pipelineTestEnvCert struct {
	t        *testing.T
	log      []string
	restarts int
}

func (c *pipelineTestEnvCert) run(status func() string, onRestart func(),
	more map[string]string) (*proctest.Scripted, error) {
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		line := strings.Join(argv, " ")
		switch {
		case strings.HasPrefix(line, "docker service ls"):
			return proctest.OK(pipelineTestEnvCertService)
		case strings.HasPrefix(line, "docker service logs") && strings.HasSuffix(line, " "+pipelineTestEnvCertService):
			return proctest.OK(c.log...)
		case line == "docker service update --detach --force "+pipelineTestEnvCertService:
			c.restarts++
			onRestart()
		}
		return proctest.OK()
	})
	http := pipelineCommissioning(apitest.New()).AnswerWith(pipelineTestEnvCertStatus, func() api.Response {
		return api.Response{Status: 200, Body: status()}
	})
	env := map[string]string{"QITS_DOMAIN": "qits-dev.eu", "QITS_PUBLIC_IP": "203.0.113.7",
		"QITS_ACME_MODE": "production", "QITS_POLL_INTERVAL": "PT0.001S",
		"QITS_EDGE_READY_TIMEOUT": "PT0.3S"}
	for k, v := range more {
		env[k] = v
	}
	b := testBoot(c.t, env, runner, http)
	b.State.BootstrapClientID = "prod-qits-bootstrap"
	b.State.BootstrapSecret = "boot"
	if err := newPipelinePhases(b).certificateReady().Action(context.Background(), &recorder{}); err != nil {
		return runner, err
	}
	if got := http.Headers[pipelineTestEnvCertStatus]["Authorization"]; got != "Bearer publish-token" {
		c.t.Errorf("status asked with %q", got)
	}
	return runner, nil
}

func pipelineTestEnvErrorHas(t *testing.T, err error, wanted ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error, want %q", wanted)
	}
	for _, want := range wanted {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
}

// From an earlier run's volume: one question, and nothing asked of docker.
func TestPipelineACertificateHeldFromBeforePassesAtOnce(t *testing.T) {
	c := &pipelineTestEnvCert{t: t}
	runner, err := c.run(func() string { return pipelineTestEnvCertHeld }, func() {}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if lines := runner.Lines(); len(lines) != 0 {
		t.Errorf("docker asked: %v", lines)
	}
}

// The temporary certificate is waited through while the service's own order runs.
func TestPipelineARunningOrderIsWaitedForAndNeverRestarted(t *testing.T) {
	c := &pipelineTestEnvCert{t: t, log: []string{certificateOrdersOrdering(time.Now())}}
	polls := 0
	if _, err := c.run(func() string {
		polls++
		if polls < 5 {
			return pipelineTestEnvCertTemporary
		}
		return pipelineTestEnvCertHeld
	}, func() {}, nil); err != nil {
		t.Fatal(err)
	}
	if polls != 5 {
		t.Errorf("%d polls", polls)
	}

	_, err := c.run(func() string { return pipelineTestEnvCertTemporary }, func() {}, nil)
	pipelineTestEnvErrorHas(t, err, "last seen: no Let's Encrypt certificate is held yet; "+
		"ordering public certificate via ACME")
	if c.restarts != 0 {
		t.Errorf("%d restarts", c.restarts)
	}
}

// An order that failed before the phase: the service would order again in 12 h, so it restarts.
func TestPipelineAFailedOrderGetsANewOneByARestart(t *testing.T) {
	c := &pipelineTestEnvCert{t: t, log: []string{
		certificateOrdersOrdering(time.Now().Add(-900 * time.Second)),
		certificateOrdersFailedLine(time.Now().Add(-300*time.Second), certificateOrdersRateLimited)}}
	after := 0
	// The old failure is still in the log while the new order runs, and counts no more.
	if _, err := c.run(func() string {
		if c.restarts == 0 {
			return pipelineTestEnvCertTemporary
		}
		after++
		if after < 5 {
			return pipelineTestEnvCertTemporary
		}
		return pipelineTestEnvCertHeld
	}, func() {}, nil); err != nil {
		t.Fatal(err)
	}
	if c.restarts != 1 {
		t.Errorf("%d restarts", c.restarts)
	}
}

// Two new orders and no third, whatever the time left: then the service's own words.
func TestPipelineTheOrdersOfOneRunAreBoundedAndTheServicesWordsAreShown(t *testing.T) {
	failure := "acme: dns propagation timed out for _acme-challenge.qits-dev.eu: " +
		`context deadline exceeded ("127.0.0.1:53" refused)`
	c := &pipelineTestEnvCert{t: t, log: []string{
		certificateOrdersFailedLine(time.Now().Add(-300*time.Second), failure)}}
	_, err := c.run(func() string { return pipelineTestEnvCertTemporary },
		func() {
			c.log = append(c.log, certificateOrdersFailedLine(time.Now().Add(5*time.Millisecond), failure))
		},
		map[string]string{"QITS_EDGE_READY_TIMEOUT": "PT20S"})
	pipelineTestEnvErrorHas(t, err, failure, "nameservers")
	if c.restarts != 2 {
		t.Errorf("%d restarts", c.restarts)
	}
}

// A rate limit and a refused token fail at once: another order meets the same answer.
func TestPipelineAFailureAnotherOrderCannotMendFailsAtOnce(t *testing.T) {
	c := &pipelineTestEnvCert{t: t}
	for refused, advice := range map[string]string{
		certificateOrdersRateLimited: "rerun after that, not before",
		"acme: present dns-01 for _acme-challenge.qits-dev.eu: hetzner dns: GET " +
			"zones/qits-dev.eu answered HTTP 401: unauthorized": "QITS_DNS_HETZNER_TOKEN",
	} {
		c.log = nil
		_, err := c.run(func() string {
			if len(c.log) == 0 {
				c.log = append(c.log, certificateOrdersFailedLine(time.Now().Add(5*time.Millisecond), refused))
			}
			return pipelineTestEnvCertTemporary
		}, func() {}, map[string]string{"QITS_EDGE_READY_TIMEOUT": "PT20S"})
		pipelineTestEnvErrorHas(t, err, refused, advice)
	}
	if c.restarts != 0 {
		t.Errorf("%d restarts", c.restarts)
	}
}

// An order with no end after its lease was killed with its task: only a restart orders again.
func TestPipelineAnOrderOlderThanItsLeaseIsOver(t *testing.T) {
	c := &pipelineTestEnvCert{t: t, log: []string{certificateOrdersOrdering(time.Now().Add(-time.Hour))}}
	if _, err := c.run(func() string {
		if c.restarts == 0 {
			return pipelineTestEnvCertTemporary
		}
		return pipelineTestEnvCertHeld
	}, func() {}, nil); err != nil {
		t.Fatal(err)
	}
	if c.restarts != 1 {
		t.Errorf("%d restarts", c.restarts)
	}
}

// Staging and off give a certificate nothing here trusts: refused before a call.
func TestPipelineAModeWithoutATrustedCertificateIsRefused(t *testing.T) {
	for _, mode := range []string{"staging", "off"} {
		c := &pipelineTestEnvCert{t: t}
		_, err := c.run(func() string { return pipelineTestEnvCertHeld }, func() {},
			map[string]string{"QITS_ACME_MODE": mode})
		pipelineTestEnvErrorHas(t, err, "'"+mode+"'", "'production'")
	}
}
