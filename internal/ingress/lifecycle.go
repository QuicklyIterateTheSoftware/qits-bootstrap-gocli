package ingress

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-integrations-golib/docker"
)

// Docker is the slice of the platform's docker facade the lifecycle drives. Java: the
// platform.Docker methods BootstrapIngressLifecycle calls. An interface because the facade is
// another package's, and because it is the seam a test fakes.
type Docker interface {
	// AllNames is every container's name, stopped ones too.
	AllNames(ctx context.Context) []string
	// ServiceNames is every swarm service's name.
	ServiceNames(ctx context.Context) []string
	// SelfImage is the image this program runs from, or "" when it cannot be identified.
	SelfImage(ctx context.Context) string
	// NetworksOf is the networks a container is attached to.
	NetworksOf(ctx context.Context, container string) []string
	NetworkConnect(ctx context.Context, network, container string, out func(string)) proc.ProcessResult
	// PsAll is docker ps -a with these filters, in this format.
	PsAll(ctx context.Context, filters []string, format string) proc.ProcessResult
	RemoveContainer(ctx context.Context, name string, out func(string)) proc.ProcessResult
	Run(ctx context.Context, cmd *proc.Cmd, out func(string)) proc.ProcessResult
}

// RunState is the two fields of the run's state the lifecycle owns. Java: BootstrapState's
// bootstrapIngressEnvFile and bootstrapIngressExpiresAt, which Boot holds.
type RunState struct {
	// EnvFile is the ingress container's environment file, "" before prepare.
	EnvFile string
	// ExpiresAt is when the ingress stops counting as this run's, in epoch seconds.
	ExpiresAt int64
}

const (
	// Container is the ingress container's name.
	Container = "qits-bootstrap-edge"
	label     = "qits.bootstrap.ingress"
	stateFile = ".qits-bootstrap-edge.env"

	// CertificateVolume is what public mode serves, and what decides whether it can (qits-3261):
	// the volume the seed qits-certificates exports its served certificate to for the seed
	// registry (platform.SeedTLSVolume). A rerun finds the pair the last seed exported; a cold
	// host finds it empty and gets the port-80 mode. Never qits-certificates-ca: that volume holds
	// the CA key.
	CertificateVolume = platform.SeedTLSVolume

	// Certificate and CertificateKey are the two files the ingress is configured with, in the
	// export's layout (SeedExport in qits-certificates-service): current links the newest
	// version. Their presence IS the mode decision.
	Certificate    = "/cert/current/tls.crt"
	CertificateKey = "/cert/current/tls.key"

	// ModeKey is the mode as the state file spells it, so a retry serves what the first attempt
	// started.
	ModeKey = "QITS_BOOTSTRAP_INGRESS_MODE"

	// network is Boot.NETWORK.
	network = "qits-net"
	// stack is Docker.STACK.
	stack = "qits"
	// supervisor is the durable progress supervisor the launcher starts.
	supervisor = "qits-bootstrap-progress"
)

var argv = docker.Argv{Binary: "docker"}

// Lifecycle owns the disposable ingress for exactly one bootstrap run: the progress page on port
// 80 until the boot ends. Port 443 it gives up before the seed stack starts, to the seed registry
// (ReleaseTLS). No edge takes the door over any more (qits-3273). It holds no credential — it
// serves no route that needs one. Java: BootstrapIngressLifecycle.
type Lifecycle struct {
	cfg    config.BootstrapConfig
	docker Docker
	state  *RunState
	getenv func(string) string
	now    func() time.Time

	// mode is WHERE THIS RUN'S INGRESS LISTENS, decided once and read by everything that has to
	// agree with it: the publish, the TLS environment and the address the operator is given. It
	// lives here rather than in the run state because this type is the only thing that decides it
	// — and because a run with no ingress at all still has to answer the question, which it does
	// with Loopback. 0 is not decided yet.
	mode Mode
}

// NewLifecycle is the ingress of one run: its configuration, the daemon, and the run state it
// writes the env file and the expiry into.
func NewLifecycle(cfg config.BootstrapConfig, d Docker, state *RunState) *Lifecycle {
	return &Lifecycle{cfg: cfg, docker: d, state: state, getenv: os.Getenv, now: time.Now}
}

// SetMode is the seam the address tests drive: a decided mode without a docker daemon to ask.
func (l *Lifecycle) SetMode(decided Mode) { l.mode = decided }

func instant(epoch int64) string { return time.Unix(epoch, 0).UTC().Format(time.RFC3339) }

// Prepare runs before compose: it decides the mode and the expiry a retry has to serve again.
func (l *Lifecycle) Prepare(ctx context.Context, out func(string)) error {
	if !l.cfg.BootstrapIngress {
		return nil
	}
	if !l.cfg.Web {
		return fmt.Errorf("QITS_BOOTSTRAP_INGRESS requires QITS_WEB=1: its fixed UI upstream is "+
			"qits-bootstrap-cli:%d", l.cfg.WebPort)
	}
	file, err := StateFile(l.getenv("QITS_PROGRESS_FILE"))
	if err != nil {
		return err
	}
	if info, err := os.Stat(file); err == nil && info.Mode().IsRegular() {
		restored, err := l.restore(ctx, file, out)
		if err != nil {
			return err
		}
		if restored {
			l.state.EnvFile = file
			return nil
		}
	}
	mode, err := l.decide(ctx, out)
	if err != nil {
		return err
	}
	l.mode = mode
	expiresAt := l.now().Add(l.cfg.BootstrapIngressTTL).Unix()
	l.state.ExpiresAt = expiresAt
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		return err
	}
	if err := secure(file); err != nil {
		return err
	}
	l.state.EnvFile = file
	out("  bootstrap edge prepared (" + l.Mode().String() + ", expires " + instant(expiresAt) + ")")
	return nil
}

// Start runs before the seed stack: it starts independently of the normal edge and its
// deployment configuration.
func (l *Lifecycle) Start(ctx context.Context, out func(string)) error {
	if !l.cfg.BootstrapIngress {
		return nil
	}
	l.reconcile(ctx, out)
	if contains(l.docker.AllNames(ctx), Container) {
		out("  bootstrap edge retained across worker retry")
		return nil
	}
	if l.Mode() == PublicTLS && l.seedEdgeUp(ctx) {
		// A rerun over a seed stack this boot already started: the seed registry holds 443 (it
		// serves registry.qits.<domain> to the pushes), so the progress page takes 80 alone.
		l.mode = PublicHTTP
		out("  the seed registry already holds 443 — the bootstrap ingress serves the " +
			"progress page on port 80 only")
	}
	image := l.docker.SelfImage(ctx)
	if image == "" {
		return errors.New("cannot identify this bootstrap payload image for bootstrap ingress")
	}
	if err := l.writeEnvironment(); err != nil {
		return err
	}
	// The supervisor starts before qits-net exists, so the edge attaches it after the worker's
	// network phase. Its browser port is never published independently.
	if contains(l.docker.AllNames(ctx), supervisor) && !contains(l.docker.NetworksOf(ctx, supervisor), network) {
		l.docker.NetworkConnect(ctx, network, supervisor, out)
	}
	edge := docker.HostRunDetachedSpec(Container, image).
		Label(label, "true").
		Label(label+".expires-at", strconv.FormatInt(l.state.ExpiresAt, 10)).
		Restart("unless-stopped").
		Network(network).
		CapDrop("ALL").
		SecurityOpt("no-new-privileges")
	switch l.Mode() {
	case PublicTLS:
		// The only ingress mount is the retained certificate pair, read-only. This container
		// receives neither the Docker socket nor any platform/configuration volume.
		edge.Publish("80:8080").Publish("443:8443").Volume(CertificateVolume + ":/cert:ro")
	case PublicHTTP:
		// The same public door with no TLS half: no 443 publish, no certificate mount, and no TLS
		// environment — the server then listens plainly on its one port and redirects nothing.
		edge.Publish("80:8080")
	default:
		edge.Publish(l.cfg.BootstrapIngressBind + ":" + strconv.Itoa(l.cfg.BootstrapIngressPort) + ":8080")
	}
	edge.EnvFile(l.state.EnvFile).Args("bootstrap-edge")
	words, err := argv.HostRun(edge.Build())
	if err != nil {
		return err
	}
	if err := must(l.docker.Run(ctx, proc.CmdOf(words), out), "starting the bootstrap ingress failed"); err != nil {
		return err
	}
	address, err := l.address()
	if err != nil {
		return err
	}
	out("  bootstrap ingress: " + address + " (" + l.description() + ", expires " +
		instant(l.state.ExpiresAt) + ")")
	return nil
}

// must is Boot.must: a failed command is an error carrying its exit code and its last lines.
func must(result proc.ProcessResult, what string) error {
	if result.OK() {
		return nil
	}
	return fmt.Errorf("%s (exit %d)\n%s", what, result.ExitCode, result.TailText(20))
}

// ReleaseTLS GIVES 443 TO THE SEED REGISTRY — see SeedPhases.registryTlsHandoff: every image
// push of the boot goes to registry.qits.<domain>, which arrives on this host's 443, and the seed
// qits-artifacts answers it there itself (qits-3273). An ingress in PublicTLS mode is restarted
// as PublicHTTP: the same progress page on port 80, no TLS half. The mode is recorded in the
// state file as every start records it, so a worker retry restores the port-80-only ingress
// rather than binding 443 again.
//
// It answers whether there was a 443 to give up.
func (l *Lifecycle) ReleaseTLS(ctx context.Context, out func(string)) (bool, error) {
	if !l.HoldsTLS() {
		return false, nil
	}
	domain, err := l.cfg.RequiredDomain()
	if err != nil {
		return false, err
	}
	out("  the bootstrap ingress gives 443 to the seed registry; the progress page stays " +
		"on http://" + domain)
	if contains(l.docker.AllNames(ctx), Container) {
		l.docker.RemoveContainer(ctx, Container, out)
	}
	l.mode = PublicHTTP
	if err := l.Start(ctx, out); err != nil {
		return false, err
	}
	return true, nil
}

// HoldsTLS is whether this run's ingress holds 443 — the one case ReleaseTLS has work in.
func (l *Lifecycle) HoldsTLS() bool {
	return l.cfg.BootstrapIngress && l.Mode() == PublicTLS
}

// ProgressAddress is where a person reaches the live progress page right now — https://<domain>
// in PublicTLS, http://<domain> once ReleaseTLS has run, the loopback door otherwise. What the
// handoff tells the operator, the open page and the closing report.
func (l *Lifecycle) ProgressAddress() (string, error) { return l.address() }

// seedEdgeUp is whether this boot's seed stack already runs the registry — the holder of 443
// from then on.
func (l *Lifecycle) seedEdgeUp(ctx context.Context) bool {
	return contains(l.docker.ServiceNames(ctx), stack+"_"+model.WireAlias(model.Artifacts, l.cfg.EnvName))
}

// Stop is safe to call for every outcome, including Ctrl-C and an earlier failed phase.
func (l *Lifecycle) Stop(ctx context.Context, out func(string)) {
	defer func() {
		if l.state.EnvFile != "" {
			// The container is already gone; an owner-readable file is safer than a broad delete.
			_ = os.Remove(l.state.EnvFile)
		}
	}()
	if contains(l.docker.AllNames(ctx), Container) {
		l.docker.RemoveContainer(ctx, Container, out)
	}
}

// reconcile takes only expired containers carrying our exact label; an active bootstrap is
// untouched.
func (l *Lifecycle) reconcile(ctx context.Context, out func(string)) {
	result := l.docker.PsAll(ctx, []string{"label=" + label + "=true"},
		"{{.Names}}|{{.Label \""+label+".expires-at\"}}")
	if !result.OK() {
		return
	}
	now := l.now().Unix()
	for _, line := range result.Captured {
		parts := strings.SplitN(strings.TrimSpace(line), "|", 2)
		if len(parts) == 2 && expired(parts[1], now) {
			out("  removing expired bootstrap ingress " + parts[0])
			l.docker.RemoveContainer(ctx, parts[0], out)
		}
	}
	// Do not take an unlabelled same-name container. It is not evidence it belongs to this
	// bootstrap, and Docker's name collision is a safer, actionable failure than deleting it.
}

func (l *Lifecycle) writeEnvironment() error {
	host, err := l.ingressHost()
	if err != nil {
		return err
	}
	text := strings.Join([]string{
		"QITS_WEB_BIND=false",
		"QITS_BOOTSTRAP_INGRESS_INTERNAL_PORT=8080",
		"QITS_BOOTSTRAP_INGRESS_HOST=" + host,
		"QITS_BOOTSTRAP_INGRESS_EXPIRES_AT=" + strconv.FormatInt(l.state.ExpiresAt, 10),
		"QITS_BOOTSTRAP_INGRESS_UI_UPSTREAM=http://" + supervisor + ":" + strconv.Itoa(l.cfg.WebPort),
		// Recorded so a worker retry serves what the first attempt started: the retained
		// container is not restarted, and the address the operator is given has to be the one it
		// already listens on.
		ModeKey + "=" + l.Mode().String(),
	}, "\n")
	if l.Mode() == PublicTLS {
		text += "\nQITS_BOOTSTRAP_INGRESS_TLS_PORT=8443" +
			"\nQITS_BOOTSTRAP_INGRESS_TLS_CERTIFICATE=" + Certificate +
			"\nQITS_BOOTSTRAP_INGRESS_TLS_KEY=" + CertificateKey
	}
	text += "\n"
	if err := os.WriteFile(l.state.EnvFile, []byte(text), 0o600); err != nil {
		return err
	}
	return secure(l.state.EnvFile)
}

// restore reuses what the retained edge was started with on a retry, while it has not expired.
func (l *Lifecycle) restore(ctx context.Context, file string, out func(string)) (bool, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return false, err
	}
	values := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if equals := strings.IndexByte(line, '='); equals > 0 {
			values[line[:equals]] = line[equals+1:]
		}
	}
	expiry, ok := values["QITS_BOOTSTRAP_INGRESS_EXPIRES_AT"]
	if !ok {
		return false, nil
	}
	expiresAt, err := strconv.ParseInt(expiry, 10, 64)
	if err != nil {
		return false, nil
	}
	if expiresAt <= l.now().Unix() {
		return false, nil
	}
	l.state.ExpiresAt = expiresAt
	// A state file from a run older than the three modes records none; deciding afresh is the
	// right answer there, because the certificate volume says the same thing it said then.
	l.mode = ModeOf(values[ModeKey], 0)
	if l.mode == 0 {
		if l.mode, err = l.decide(ctx, out); err != nil {
			return false, err
		}
	}
	out("  bootstrap edge retained (expires " + instant(expiresAt) + ")")
	return true, nil
}

// decide is WHICH MODE THIS RUN IS IN, and it is decided by what is on the certificate volume.
//
// Configuration decides only whether public mode is wanted at all, and it is on by default. What
// it cannot decide is whether the machine can serve TLS, because that is a fact about the volume
// — a re-bootstrap keeps the pair its last run wrote, a fresh host has an empty volume, and the
// placeholder certificate is written forty phases below this one. Asking the volume is the only
// honest question, and asking it wrongly is a door that does not answer.
//
// The probe runs test -f on the two paths the ingress would be CONFIGURED with, in this program's
// own payload image, mounting the volume read-only. Where the image cannot be identified the
// answer is TLS, which is what this did before there were three modes — and Start refuses a run
// with no payload image two phases later anyway.
func (l *Lifecycle) decide(ctx context.Context, out func(string)) (Mode, error) {
	decided := Decide(l.cfg.BootstrapIngressPublic, l.certificatePairPresent(ctx))
	if decided == PublicHTTP {
		domain, err := l.cfg.RequiredDomain()
		if err != nil {
			return 0, err
		}
		out("  " + CertificateVolume + " holds no certificate pair yet — the bootstrap " +
			"ingress serves " + domain + " over plain HTTP on port 80 for this run")
	}
	return decided, nil
}

// Decide is the decision itself, so the two facts it turns on can be read without a docker
// daemon.
func Decide(publicWanted, certificatePresent bool) Mode {
	if !publicWanted {
		return Loopback
	}
	if certificatePresent {
		return PublicTLS
	}
	return PublicHTTP
}

func (l *Lifecycle) certificatePairPresent(ctx context.Context) bool {
	image := l.docker.SelfImage(ctx)
	if image == "" {
		return true
	}
	words, err := argv.HostRun(docker.HostRunRemovedSpec(image).
		Volume(CertificateVolume+":/cert:ro").
		Entrypoint("sh").
		Args("-c", "test -f "+Certificate+" -a -f "+CertificateKey).
		Build())
	if err != nil {
		return false
	}
	return l.docker.Run(ctx, proc.CmdOf(words), nil).OK()
}

// Mode is the mode this run decided. Before Prepare has decided it — and for a run that never
// prepares an ingress at all — it is what configuration alone implies, which is what every
// consumer read before the certificate volume had a say.
func (l *Lifecycle) Mode() Mode {
	if l.mode != 0 {
		return l.mode
	}
	return Decide(l.cfg.BootstrapIngress && l.cfg.BootstrapIngressPublic, true)
}

// address is where a person reaches the live progress page while this runs.
func (l *Lifecycle) address() (string, error) {
	if l.Mode().IsPublic() {
		host, err := l.ingressHost()
		if err != nil {
			return "", err
		}
		return l.Mode().Scheme() + "://" + host, nil
	}
	return "http://" + l.cfg.BootstrapIngressHost + ":" + strconv.Itoa(l.cfg.BootstrapIngressPort), nil
}

func (l *Lifecycle) description() string {
	switch l.Mode() {
	case PublicTLS:
		return "TLS domain handoff"
	case PublicHTTP:
		return "plain HTTP on the domain, no certificate on the volume yet"
	}
	return "loopback-published"
}

func (l *Lifecycle) ingressHost() (string, error) {
	if l.Mode().IsPublic() {
		return l.cfg.RequiredDomain()
	}
	return l.cfg.BootstrapIngressHost, nil
}

// StateFile keeps the state file on the same durable host mount as the supervisor journal:
// beside QITS_PROGRESS_FILE when there is one, in the working directory otherwise.
func StateFile(progress string) (string, error) {
	if strings.TrimSpace(progress) != "" {
		journal, err := filepath.Abs(progress)
		if err != nil {
			return "", err
		}
		return filepath.Join(filepath.Dir(journal), stateFile), nil
	}
	return filepath.Abs(stateFile)
}

func expired(value string, now int64) bool {
	at, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return true
	}
	return at <= now
}

// secure is owner read and write. The payload's Linux filesystem supports POSIX permissions.
func secure(file string) error { return os.Chmod(file, 0o600) }

func contains(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}
