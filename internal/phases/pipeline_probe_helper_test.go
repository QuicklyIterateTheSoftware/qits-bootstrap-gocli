package phases

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// Not in the Java tests, which ran the probe as a JVM main on the payload's classpath: the Go
// helper runs the payload's own binary as `<binary> http-probe <url>…`, so the argv, the
// subcommand and the image's layout have to agree on one path.

// The helper is the payload image started with its own binary as the entrypoint and the probe's
// subcommand before the urls, on the private network with qits-dns first.
func TestPipelineTheEdgeProbeRunsThePayloadsBinaryAsItsHTTPProbe(t *testing.T) {
	resolvers := platform.PrivateEdgeResolverSet{VIP: "10.231.0.2", Upstreams: []string{"1.1.1.1"},
		Network: "qits-private"}
	urls := []string{"https://idp.qits.qits-dev.eu/idp/q/health/ready", "https://registry.qits.qits-dev.eu/v2/"}

	argv, err := pipelineResolverEdgeProbe(resolvers, pipelineTestEnvPayloadImage, urls)
	if err != nil {
		t.Fatal(err)
	}

	at := slices.Index(argv, "--entrypoint")
	if at < 0 || at+1 >= len(argv) || argv[at+1] != "/usr/local/bin/qits-bootstrap" {
		t.Fatalf("no --entrypoint /usr/local/bin/qits-bootstrap in %v", argv)
	}
	image := slices.Index(argv, pipelineTestEnvPayloadImage)
	if image < at || !slices.Equal(argv[image+1:], append([]string{api.ProbeSubcommand}, urls...)) {
		t.Errorf("not <image> http-probe <url>… at the end: %v", argv)
	}
	if api.ProbeSubcommand != "http-probe" {
		t.Errorf("subcommand %q", api.ProbeSubcommand)
	}
	joined := strings.Join(argv, " ")
	if !strings.Contains(joined, "--network qits-private") ||
		strings.Index(joined, "--dns 10.231.0.2") > strings.Index(joined, "--dns 1.1.1.1") {
		t.Errorf("network or resolver order: %v", argv)
	}
}

// The payload stage of docker/Dockerfile.bootstrap puts the binary at the path the helper names,
// and starts it from there.
func TestPipelineThePayloadImageHoldsTheBinaryWhereTheProbeHelperStartsIt(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docker", "Dockerfile.bootstrap"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	at := strings.Index(text, " AS payload")
	if at < 0 {
		t.Fatal("no payload stage")
	}
	payload := text[at:]
	if next := regexp.MustCompile(`(?m)^FROM `).FindStringIndex(payload); next != nil {
		payload = payload[:next[0]]
	}
	if !regexp.MustCompile(`(?m)^COPY --from=build \S+ ` + regexp.QuoteMeta(PipelineProbeHelperEntrypoint) + `$`).MatchString(payload) {
		t.Errorf("the payload stage copies no binary to %s:\n%s", PipelineProbeHelperEntrypoint, payload)
	}
	if !strings.Contains(payload, `ENTRYPOINT ["`+PipelineProbeHelperEntrypoint+`"]`) {
		t.Errorf("the payload's entrypoint is not %s:\n%s", PipelineProbeHelperEntrypoint, payload)
	}
}
