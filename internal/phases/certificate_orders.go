package phases

import (
	"regexp"
	"strings"
	"time"
)

// What qits-certificates says about its orders for the public certificate (qits-4836), read from
// its log: its status names what it holds and nothing about an order, so the reason of a refused
// one is said nowhere else. Java: phases.CertificateOrders.
//
// The lines are Go's slog text, behind docker's `<task>@<node> |` prefix:
// `time=… level=ERROR msg="public certificate ACME order failed" … err="acme: …"`. A line that
// reads otherwise is no event: the wait then says less, and never something wrong.

// certificateOrderKind is what an event says of an order.
type certificateOrderKind int

const (
	certificateOrderOrdering certificateOrderKind = iota + 1
	certificateOrderFailed
	certificateOrderBusy
)

// certificateOrderEvent is one event; text is the service's own words: the error of a failure,
// else the message.
type certificateOrderEvent struct {
	at   time.Time
	kind certificateOrderKind
	text string
}

// isFinal is whether another order would fail the same way, and one against Let's Encrypt's
// limits would prolong them: a rate limit, or a DNS token Hetzner refuses.
func (e certificateOrderEvent) isFinal() bool {
	return e.kind == certificateOrderFailed && (strings.Contains(e.text, "rateLimited") ||
		strings.Contains(e.text, "hetzner dns") && (strings.Contains(e.text, "HTTP 401") ||
			strings.Contains(e.text, "HTTP 403")))
}

const certificateOrdersQuoted = `"((?:\\.|[^"\\])*)"`

var (
	certificateOrdersLine  = regexp.MustCompile(`time=(\S+) level=\S+ msg=` + certificateOrdersQuoted)
	certificateOrdersError = regexp.MustCompile(` err=(?:` + certificateOrdersQuoted + `|(\S+))`)
)

// certificateOrdersLast is the newest event after since, by the service's own time: after a
// restart, docker prints the lines of both tasks and not in order.
func certificateOrdersLast(log []string, since time.Time) (certificateOrderEvent, bool) {
	var last certificateOrderEvent
	found := false
	for _, line := range log {
		event, ok := certificateOrdersEvent(line)
		if ok && event.at.After(since) && (!found || !event.at.Before(last.at)) {
			last, found = event, true
		}
	}
	return last, found
}

func certificateOrdersEvent(line string) (certificateOrderEvent, bool) {
	read := certificateOrdersLine.FindStringSubmatchIndex(line)
	if read == nil {
		return certificateOrderEvent{}, false
	}
	message := line[read[4]:read[5]]
	var kind certificateOrderKind
	switch {
	case message == "ordering public certificate via ACME":
		kind = certificateOrderOrdering
	case strings.HasPrefix(message, "public certificate reconcile: another task holds"):
		kind = certificateOrderBusy
	case strings.Contains(line, " level=ERROR ") && (strings.HasPrefix(message, "public certificate reconcile") ||
		strings.HasPrefix(message, "public certificate ACME order failed") ||
		strings.HasPrefix(message, "public certificate reload after")):
		kind = certificateOrderFailed
	default:
		return certificateOrderEvent{}, false
	}
	text := message
	if kind == certificateOrderFailed {
		if found := certificateOrdersError.FindStringSubmatch(line[read[1]:]); found != nil {
			if found[2] != "" {
				text = found[2]
			} else {
				text = strings.ReplaceAll(strings.ReplaceAll(found[1], `\n`, " "), `\"`, `"`)
			}
		}
	}
	at, err := time.Parse(time.RFC3339Nano, line[read[2]:read[3]])
	if err != nil {
		return certificateOrderEvent{}, false
	}
	return certificateOrderEvent{at: at, kind: kind, text: text}, true
}
