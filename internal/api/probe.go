package api

import (
	"context"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// HTTPProbe is names-ready's probe of a PRIVATE host, run where the host's real dialler stands
// (qits-2811): the bootstrap binary itself, started by the phase in a short-lived helper
// container on qits-private, created with --dns <qits-dns VIP> --dns <upstream>… — the resolvers
// this host's runner and every lease it starts are created with. Java: HttpProbe.
//
// WHY A HELPER AT ALL. system.qits.<domain> and every other private application's name is
// answered by qits-dns's overlay view with the service's VIP on qits-private (qits-3256). The
// payload container's own resolv.conf was fixed when it was created, before qits-dns existed, so
// asking from this process would prove a path nothing else on the host takes.
//
// WHY THIS CODE, IN THE PAYLOAD IMAGE, AND NOT CURL. The payload image is the one image the boot
// holds for certain — it is running in it — and it carries no curl. It carries this binary and
// the trust every public probe has always been answered over, so a private probe is asked with
// the same HTTP and the same trust as a public one: "served" means one thing on both paths. The
// Java ran it as `java -cp /opt/qits/app/* …HttpProbe <url>…`; the Go binary runs it as its
// ProbeSubcommand.
//
// THE OUTPUT IS THE CONTRACT, written by ProbeLine and read back by ProbeRead here: one line per
// URL, "<status> <url> <body>", the body on one line and cut at ProbeBodyLimit. A status of 0 is
// no answer, the body its reason — exactly a Response, so the phase's edgeServes rule applies
// unchanged. It never exits non-zero for an answer it did not like: a refused host is an answer.

// ProbeSubcommand is the argument the payload binary is started with to run the probe:
// `<binary> http-probe <url>…`; cmd/qits-bootstrap's run hands it to ProbeMain.
const ProbeSubcommand = "http-probe"

// ProbeBodyLimit is what a line keeps of a body: Response.Describe shows no more.
const ProbeBodyLimit = 300

// ProbeTimeout is each URL's own budget. Shorter than a phase call's 30 s, because one helper asks
// every private host in turn and the whole round is one poll of the names-ready wait.
const ProbeTimeout = 10 * time.Second

// ProbeMain asks each URL in order and writes one line per URL to out.
func ProbeMain(ctx context.Context, urls []string, out io.Writer) error {
	// The platform CA, handed over by the run that started this helper (qits-3273).
	if err := AddTrust(os.Getenv(AnchorsEnv)); err != nil {
		return err
	}
	h := NewHTTPTimeout(ProbeTimeout)
	for _, url := range urls {
		if _, err := fmt.Fprintln(out, ProbeLine(url, h.Get(ctx, url, map[string]string{}))); err != nil {
			return err
		}
	}
	return nil
}

var spaces = regexp.MustCompile(`\s+`)

// ProbeLine is "<status> <url> <body>": the body on one line and cut at ProbeBodyLimit.
func ProbeLine(url string, answer Response) string {
	body := strings.TrimSpace(spaces.ReplaceAllString(answer.Body, " "))
	body = cut(body, ProbeBodyLimit)
	if body == "" {
		return strconv.Itoa(answer.Status) + " " + url
	}
	return strconv.Itoa(answer.Status) + " " + url + " " + body
}

var probeStatus = regexp.MustCompile(`^\d{1,3}$`)

// ProbeRead is the answers in a helper's output, by URL. A line that is not one of ProbeLine's —
// the runner's "$ " echo, a warning — is passed over; a URL with no line has no entry, and the
// caller says why.
func ProbeRead(output []string) map[string]Response {
	answers := map[string]Response{}
	for _, raw := range output {
		fields := strings.SplitN(strings.TrimSpace(raw), " ", 3)
		if len(fields) < 2 || !probeStatus.MatchString(fields[0]) || !strings.HasPrefix(fields[1], "https://") {
			continue
		}
		status, _ := strconv.Atoi(fields[0])
		body := ""
		if len(fields) == 3 {
			body = fields[2]
		}
		answers[fields[1]] = Response{Status: status, Body: body}
	}
	return answers
}
