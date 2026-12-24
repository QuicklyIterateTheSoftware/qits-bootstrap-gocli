package phases

import (
	"strings"
	"testing"
	"time"
)

// What certificate-ready reads of qits-certificates' own log (qits-4836). The Java CLI proves
// CertificateOrders only through CertificateReadyTest, which is PipelinePhases'; these cases are
// that test's log lines, asked of the reader directly.

const certificateOrdersTask = "qits_prod-qits-certificates-goservice.1.x1@node    | "

const certificateOrdersRateLimited = "acme: authorize order: 429 urn:ietf:params:acme:error:rateLimited: " +
	"too many certificates (5) already issued for this exact set of identifiers, retry after 2026-12-24 09:00:00 UTC"

func certificateOrdersOrdering(at time.Time) string {
	return certificateOrdersTask + "time=" + at.Format(time.RFC3339Nano) +
		` level=INFO msg="ordering public certificate via ACME" mode=production reason="no trusted certificate" names=3`
}

func certificateOrdersFailedLine(at time.Time, err string) string {
	return certificateOrdersTask + "time=" + at.Format(time.RFC3339Nano) +
		` level=ERROR msg="public certificate ACME order failed" mode=production reason="no trusted certificate" err="` +
		strings.ReplaceAll(err, `"`, `\"`) + `"`
}

func TestCertificateOrdersLast(t *testing.T) {
	since := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	before, at1, at2 := since.Add(-time.Minute), since.Add(time.Minute), since.Add(2*time.Minute)
	dns := `acme: dns propagation timed out for _acme-challenge.qits-dev.eu: context deadline exceeded ("127.0.0.1:53" refused)`
	hetzner := "acme: present dns-01 for _acme-challenge.qits-dev.eu: hetzner dns: GET zones/qits-dev.eu answered HTTP 401: unauthorized"
	for _, c := range []struct {
		name  string
		log   []string
		found bool
		kind  certificateOrderKind
		text  string
		final bool
	}{
		{"nothing in the log", nil, false, 0, "", false},
		{"a line that reads otherwise is no event", []string{"some other line", certificateOrdersTask +
			`time=` + at1.Format(time.RFC3339) + ` level=INFO msg="serving certificate"`}, false, 0, "", false},
		{"an order running", []string{certificateOrdersOrdering(at1)}, true, certificateOrderOrdering,
			"ordering public certificate via ACME", false},
		{"an event before since counts no more", []string{certificateOrdersOrdering(before)}, false, 0, "", false},
		{"a failure says the service's error, unquoted", []string{certificateOrdersOrdering(at1),
			certificateOrdersFailedLine(at2, dns)}, true, certificateOrderFailed, dns, false},
		{"the newest by the service's time, not by the line's place", []string{
			certificateOrdersFailedLine(at2, dns), certificateOrdersOrdering(at1)}, true, certificateOrderFailed, dns, false},
		{"a rate limit is final", []string{certificateOrdersFailedLine(at1, certificateOrdersRateLimited)}, true,
			certificateOrderFailed, certificateOrdersRateLimited, true},
		{"a token hetzner refuses is final", []string{certificateOrdersFailedLine(at1, hetzner)}, true,
			certificateOrderFailed, hetzner, true},
		{"another task holding the lease", []string{certificateOrdersTask + "time=" + at1.Format(time.RFC3339) +
			` level=INFO msg="public certificate reconcile: another task holds the lease"`}, true, certificateOrderBusy,
			"public certificate reconcile: another task holds the lease", false},
		{"an unquoted error", []string{certificateOrdersTask + "time=" + at1.Format(time.RFC3339) +
			` level=ERROR msg="public certificate reload after order" err=EOF`}, true, certificateOrderFailed, "EOF", false},
		{"a reconcile message at INFO is no failure", []string{certificateOrdersTask + "time=" + at1.Format(time.RFC3339) +
			` level=INFO msg="public certificate reconcile done"`}, false, 0, "", false},
		{"a stamp that does not parse is no event", []string{certificateOrdersTask +
			`time=yesterday level=INFO msg="ordering public certificate via ACME"`}, false, 0, "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			event, found := certificateOrdersLast(c.log, since)
			if found != c.found {
				t.Fatalf("found %v, want %v (%+v)", found, c.found, event)
			}
			if !found {
				return
			}
			if event.kind != c.kind || event.text != c.text || event.isFinal() != c.final {
				t.Errorf("got %+v final %v, want kind %d text %q final %v", event, event.isFinal(), c.kind, c.text, c.final)
			}
		})
	}
}
