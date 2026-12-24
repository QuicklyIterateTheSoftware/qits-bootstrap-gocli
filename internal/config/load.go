package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// DotEnv is the file Load reads in the working directory, as Quarkus did.
const DotEnv = ".env"

// knob is one key of the mapping: its property name under the qits prefix, its default (""
// for none) and where its converted value goes.
type knob struct {
	property string
	def      string
	set      func(c *BootstrapConfig, value string) error
}

func str(p func(*BootstrapConfig) *string) func(*BootstrapConfig, string) error {
	return func(c *BootstrapConfig, v string) error { *p(c) = v; return nil }
}

func integer(p func(*BootstrapConfig) *int) func(*BootstrapConfig, string) error {
	return func(c *BootstrapConfig, v string) error {
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 32)
		if err != nil {
			return fmt.Errorf("is '%s', which is not a whole number", v)
		}
		*p(c) = int(n)
		return nil
	}
}

func boolean(p func(*BootstrapConfig) *bool) func(*BootstrapConfig, string) error {
	return func(c *BootstrapConfig, v string) error { *p(c) = ParseBool(v); return nil }
}

func duration(p func(*BootstrapConfig) *time.Duration) func(*BootstrapConfig, string) error {
	return func(c *BootstrapConfig, v string) error {
		d, err := ParseDuration(v)
		if err != nil {
			return err
		}
		*p(c) = d
		return nil
	}
}

// knobs is the whole mapping, with the defaults the Java @WithDefault annotations carried.
var knobs = []knob{
	{"org-url", ORGURL, str(func(c *BootstrapConfig) *string { return &c.OrgURL })},
	{"wrapper-dir", "", str(func(c *BootstrapConfig) *string { return &c.WrapperDir })},
	{"src", ".qits-bootstrap-src", str(func(c *BootstrapConfig) *string { return &c.Src })},
	{"port", "8080", integer(func(c *BootstrapConfig) *int { return &c.Port })},
	{"git-host-port", "8083", integer(func(c *BootstrapConfig) *int { return &c.GitHostPort })},
	{"domain", "", str(func(c *BootstrapConfig) *string { return &c.Domain })},
	{"public-ip", "", str(func(c *BootstrapConfig) *string { return &c.PublicIP })},
	{"target-name", "", str(func(c *BootstrapConfig) *string { return &c.TargetName })},
	{"acme-mode", "staging", str(func(c *BootstrapConfig) *string { return &c.AcmeMode })},
	{"acme-email", "", str(func(c *BootstrapConfig) *string { return &c.AcmeEmail })},
	{"acme-extra-sans", "", str(func(c *BootstrapConfig) *string { return &c.AcmeExtraSans })},
	{"android-signing-key", "", str(func(c *BootstrapConfig) *string { return &c.AndroidSigningKey })},
	{"android-signing-key-password-file", "", str(func(c *BootstrapConfig) *string { return &c.AndroidSigningKeyPasswordFile })},
	{"android-signing-key-out", "", str(func(c *BootstrapConfig) *string { return &c.AndroidSigningKeyOut })},
	{"dns-hetzner-token", "", str(func(c *BootstrapConfig) *string { return &c.DNSHetznerToken })},
	{"dns-hetzner-secret", "", str(func(c *BootstrapConfig) *string { return &c.DNSHetznerSecret })},
	{"host-oom", "true", boolean(func(c *BootstrapConfig) *bool { return &c.HostOom })},
	{"host-bbr", "true", boolean(func(c *BootstrapConfig) *bool { return &c.HostBbr })},
	{"skip-build", "false", boolean(func(c *BootstrapConfig) *bool { return &c.SkipBuild })},
	{"ship-mains", "false", boolean(func(c *BootstrapConfig) *bool { return &c.ShipMains })},
	{"keep-builder", "false", boolean(func(c *BootstrapConfig) *bool { return &c.KeepBuilder })},
	{"deploy-timeout", "3600", duration(func(c *BootstrapConfig) *time.Duration { return &c.DeployTimeout })},
	{"maintenance-timeout", "900", duration(func(c *BootstrapConfig) *time.Duration { return &c.MaintenanceTimeout })},
	{"release-timeout", "3600", duration(func(c *BootstrapConfig) *time.Duration { return &c.ReleaseTimeout })},
	{"edge-ready-timeout", "1800", duration(func(c *BootstrapConfig) *time.Duration { return &c.EdgeReadyTimeout })},
	{"health-timeout", "120", duration(func(c *BootstrapConfig) *time.Duration { return &c.HealthTimeout })},
	{"poll-interval", "10", duration(func(c *BootstrapConfig) *time.Duration { return &c.PollInterval })},
	{"push-token", "local-dev", str(func(c *BootstrapConfig) *string { return &c.PushToken })},
	{"machine-auth", "true", boolean(func(c *BootstrapConfig) *bool { return &c.MachineAuth })},
	{"env-name", "prod", str(func(c *BootstrapConfig) *string { return &c.EnvName })},
	{"log-file", "qits-bootstrap-cli.log", str(func(c *BootstrapConfig) *string { return &c.LogFile })},
	{"in-container", "false", boolean(func(c *BootstrapConfig) *bool { return &c.InContainer })},
	{"tail-lines", "2000", integer(func(c *BootstrapConfig) *int { return &c.TailLines })},
	{"tui", "true", boolean(func(c *BootstrapConfig) *bool { return &c.Tui })},
	{"events-feed", "true", boolean(func(c *BootstrapConfig) *bool { return &c.EventsFeed })},
	{"web", "true", boolean(func(c *BootstrapConfig) *bool { return &c.Web })},
	{"web-port", "8480", integer(func(c *BootstrapConfig) *int { return &c.WebPort })},
	{"web-host", "0.0.0.0", str(func(c *BootstrapConfig) *string { return &c.WebHost })},
	{"web-bind", "false", boolean(func(c *BootstrapConfig) *bool { return &c.WebBind })},
	{"bootstrap-ingress", "true", boolean(func(c *BootstrapConfig) *bool { return &c.BootstrapIngress })},
	{"bootstrap-ingress-public", "true", boolean(func(c *BootstrapConfig) *bool { return &c.BootstrapIngressPublic })},
	{"bootstrap-ingress-port", "8481", integer(func(c *BootstrapConfig) *int { return &c.BootstrapIngressPort })},
	{"bootstrap-ingress-bind", "127.0.0.1", str(func(c *BootstrapConfig) *string { return &c.BootstrapIngressBind })},
	{"bootstrap-ingress-host", "localhost", str(func(c *BootstrapConfig) *string { return &c.BootstrapIngressHost })},
	{"bootstrap-ingress-ttl", "8h", duration(func(c *BootstrapConfig) *time.Duration { return &c.BootstrapIngressTTL })},
}

// EnvKey is the environment spelling of a property under the qits prefix:
// git-host-port is QITS_GIT_HOST_PORT.
func EnvKey(property string) string {
	return "QITS_" + strings.ToUpper(nonAlnum.ReplaceAllString(property, "_"))
}

var nonAlnum = regexp.MustCompile(`[^A-Za-z0-9]`)

// lookup answers a knob the way SmallRye's environment source did: the exact property name
// (qits.git-host-port), then with every other character an underscore (qits_git_host_port), then
// upper case (QITS_GIT_HOST_PORT). An empty value is no value, so the default applies.
func lookup(env map[string]string, property string) (string, bool) {
	exact := "qits." + property
	for _, name := range []string{exact, nonAlnum.ReplaceAllString(exact, "_"), EnvKey(property)} {
		if v, ok := env[name]; ok && v != "" {
			return v, true
		}
	}
	return "", false
}

// FromEnv is the configuration of these environment names alone, with every default the
// mapping declares — what a test feeds, and what Load builds once it has merged its sources.
func FromEnv(env map[string]string) (BootstrapConfig, error) {
	var c BootstrapConfig
	var errs []error
	for _, k := range knobs {
		value, given := lookup(env, k.property)
		if !given {
			value = k.def
		}
		if !given && value == "" {
			continue
		}
		if err := k.set(&c, value); err != nil {
			errs = append(errs, fmt.Errorf("%s %w", EnvKey(k.property), err))
		}
	}
	c.given = make(map[string]string, len(env))
	for k, v := range env {
		c.given[k] = v
	}
	return c, errors.Join(errs...)
}

// Load reads the configuration a run sees: the .env file in dir, with the real environment
// (environ, os.Environ's shape) on top of it, and the defaults below both. That is Quarkus'
// order — the environment's ordinal 300 over the .env file's 295 — so a value exported in the
// shell beats the one recorded in .env. A missing .env is no error; an unreadable one is.
func Load(dir string, environ []string) (BootstrapConfig, error) {
	env, err := ReadDotEnv(filepath.Join(dir, DotEnv))
	if err != nil {
		return BootstrapConfig{}, err
	}
	for _, entry := range environ {
		if k, v, ok := strings.Cut(entry, "="); ok {
			env[k] = v
		}
	}
	return FromEnv(env)
}

// ReadDotEnv reads a .env file as SmallRye's DotEnvConfigSourceProvider did, which is
// java.util.Properties.load: '#' and '!' start a comment, the key ends at the first unescaped
// '=', ':' or whitespace, whitespace around the separator is dropped, a trailing backslash
// continues the line, and \t \n \r \f \uXXXX and \<char> are unescaped. Quotes are NOT removed:
// Properties never did. An absent file is an empty map.
func ReadDotEnv(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %w", path, err)
	}
	return ParseProperties(string(data)), nil
}

// ParseProperties is the java.util.Properties.load subset ReadDotEnv describes.
func ParseProperties(text string) map[string]string {
	out := map[string]string{}
	lines := strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == '\r' })
	for i := 0; i < len(lines); i++ {
		line := strings.TrimLeft(lines[i], " \t\f")
		if line == "" || line[0] == '#' || line[0] == '!' {
			continue
		}
		// A logical line continues while it ends in an odd number of backslashes.
		for endsInContinuation(line) && i+1 < len(lines) {
			i++
			line = line[:len(line)-1] + strings.TrimLeft(lines[i], " \t\f")
		}
		if endsInContinuation(line) {
			line = line[:len(line)-1]
		}
		key, value := splitProperty(line)
		out[unescape(key)] = unescape(value)
	}
	return out
}

func endsInContinuation(line string) bool {
	n := 0
	for i := len(line) - 1; i >= 0 && line[i] == '\\'; i-- {
		n++
	}
	return n%2 == 1
}

func splitProperty(line string) (string, string) {
	keyEnd := len(line)
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c == '\\' {
			i++
			continue
		}
		if c == '=' || c == ':' || c == ' ' || c == '\t' || c == '\f' {
			keyEnd = i
			break
		}
	}
	rest := strings.TrimLeft(line[keyEnd:], " \t\f")
	if rest != "" && (rest[0] == '=' || rest[0] == ':') {
		rest = strings.TrimLeft(rest[1:], " \t\f")
	}
	return line[:keyEnd], rest
}

func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' || i+1 == len(s) {
			b.WriteByte(c)
			continue
		}
		i++
		switch s[i] {
		case 't':
			b.WriteByte('\t')
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 'f':
			b.WriteByte('\f')
		case 'u':
			if i+4 < len(s) {
				if r, err := strconv.ParseUint(s[i+1:i+5], 16, 32); err == nil {
					b.WriteRune(rune(r))
					i += 4
					continue
				}
			}
			b.WriteByte('u')
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// ParseBool is SmallRye's boolean converter: true, 1, yes, y and on, in any case, are true, and
// every other word is false. The script's knobs are 1 and 0, not true and false, and both work.
func ParseBool(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true", "1", "yes", "y", "on":
		return true
	}
	return false
}

var (
	durationDigits  = regexp.MustCompile(`^[-+]?\d+$`)
	durationMillis  = regexp.MustCompile(`^[-+]?\d+(?i:ms)$`)
	durationUnits   = regexp.MustCompile(`^(?:[-+]?\d+(?:\.\d+)?(?i:[hms]))+$`)
	durationDays    = regexp.MustCompile(`^[-+]?\d+(?i:d)$`)
	durationISO     = regexp.MustCompile(`^(?i)([-+]?)P(?:([-+]?\d+)D)?(?:T(?:([-+]?\d+)H)?(?:([-+]?\d+)M)?(?:([-+]?\d+(?:[.,]\d{0,9})?)S)?)?$`)
	errNoISODigits  = errors.New("no amount")
	durationRefusal = "is '%s', which is not a duration: write seconds (3600), a number with a unit (90s, 15m, 8h, 2d, 500ms) or ISO-8601 (PT1H)"
)

// ParseDuration is Quarkus' DurationConverter: a bare number is SECONDS ("3600" is an hour),
// <n>ms is milliseconds, a sequence of <n>h/<n>m/<n>s (fractions allowed) is that time, <n>d is
// days, and anything else is ISO-8601 (PT1H30M, P2DT3H).
func ParseDuration(value string) (time.Duration, error) {
	v := strings.TrimSpace(value)
	switch {
	case durationDigits.MatchString(v):
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return 0, fmt.Errorf(durationRefusal, value)
		}
		return time.Duration(n) * time.Second, nil
	case durationMillis.MatchString(v):
		n, err := strconv.ParseInt(v[:len(v)-2], 10, 64)
		if err != nil {
			return 0, fmt.Errorf(durationRefusal, value)
		}
		return time.Duration(n) * time.Millisecond, nil
	case durationUnits.MatchString(v):
		d, err := time.ParseDuration(strings.ToLower(v))
		if err != nil {
			return 0, fmt.Errorf(durationRefusal, value)
		}
		return d, nil
	case durationDays.MatchString(v):
		n, err := strconv.ParseInt(v[:len(v)-1], 10, 64)
		if err != nil {
			return 0, fmt.Errorf(durationRefusal, value)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := parseISODuration(v)
	if err != nil {
		return 0, fmt.Errorf(durationRefusal, value)
	}
	return d, nil
}

func parseISODuration(v string) (time.Duration, error) {
	m := durationISO.FindStringSubmatch(v)
	if m == nil || (m[2] == "" && m[3] == "" && m[4] == "" && m[5] == "") || strings.HasSuffix(strings.ToUpper(v), "T") {
		return 0, errNoISODigits
	}
	var total time.Duration
	add := func(text string, unit time.Duration) {
		if text == "" {
			return
		}
		n, _ := strconv.ParseInt(text, 10, 64)
		total += time.Duration(n) * unit
	}
	add(m[2], 24*time.Hour)
	add(m[3], time.Hour)
	add(m[4], time.Minute)
	if m[5] != "" {
		f, err := strconv.ParseFloat(strings.ReplaceAll(m[5], ",", "."), 64)
		if err != nil {
			return 0, err
		}
		total += time.Duration(f * float64(time.Second))
	}
	if m[1] == "-" {
		total = -total
	}
	return total, nil
}
