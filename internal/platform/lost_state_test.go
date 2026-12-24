package platform_test

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform/pgtest"
)

const lostStatePassword = "0123456789abcdef0123456789abcdef"

// What a person is told to set is what a run reads.
func TestLostStateTheNamedVariablesAreTheOnesARunReads(t *testing.T) {
	for _, env := range []string{"prod", "dev-2"} {
		cfg, err := config.FromEnv(map[string]string{platform.PgSuperuserPasswordVariable: "one",
			platform.BootstrapSecretVariable(env): "two"})
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := cfg.Lookup(platform.PgSuperuserPasswordProperty); got != "one" {
			t.Errorf("superuser password %q", got)
		}
		if got, _ := cfg.Lookup(platform.BootstrapSecretProperty(env)); got != "two" {
			t.Errorf("%s: secret %q", env, got)
		}
		if text := platform.LostStateWaysOut("/w/.qits-bootstrap.env", env, "v"); !strings.Contains(text,
			platform.BootstrapSecretVariable(env)) {
			t.Errorf("%s is not named in %s", platform.BootstrapSecretVariable(env), text)
		}
	}
	if got := platform.BootstrapSecretVariable("prod"); got != "QITS_IDP_CLIENT_PROD_QITS_BOOTSTRAP_SECRET" {
		t.Error(got)
	}
}

type lostStateContext struct{ said []string }

func (c *lostStateContext) Log(line string)      { c.said = append(c.said, line) }
func (c *lostStateContext) Status(line string)   { c.said = append(c.said, line) }
func (c *lostStateContext) Note(line string)     { c.said = append(c.said, line) }
func (c *lostStateContext) Warn(line string)     { c.said = append(c.said, line) }
func (c *lostStateContext) Then(...engine.Phase) {}

// A kept cluster refuses a new password for good, so the wait ends at the first answer. pgx asks
// with TLS and then without, so the refusal is one of two joined errors here.
func TestPgAwaitReadyARefusedPasswordEndsTheWaitAtOnce(t *testing.T) {
	server := pgtest.NewRefusing(t, "28P01", func(password string) string {
		return "password authentication failed, sent " + password
	})
	pc := &lostStateContext{}
	start := time.Now()

	err := platform.PgAwaitReady(context.Background(), server.URL, "postgres", lostStatePassword, time.Minute, pc)

	if !platform.PgPasswordRefused(err) {
		t.Fatalf("error %v", err)
	}
	if took := time.Since(start); took > 10*time.Second || server.Logins.Load() != 1 {
		t.Errorf("%d logins in %s", server.Logins.Load(), took)
	}
	if said := err.Error() + strings.Join(pc.said, "\n"); strings.Contains(said, lostStatePassword) ||
		!strings.Contains(said, "sent ***") {
		t.Errorf("said %q", said)
	}
}

// Every other refusal is a server that may still come up, as is no server at all.
func TestPgAwaitReadyAnyOtherErrorIsPolledUntilTheTimeout(t *testing.T) {
	starting := pgtest.NewRefusing(t, "57P03", func(string) string { return "the database system is starting up" })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	nobody := "jdbc:postgresql://" + listener.Addr().String() + "/postgres"
	_ = listener.Close()
	for what, url := range map[string]string{"starting up": starting.URL, "refused": nobody} {
		pc := &lostStateContext{}
		err := platform.PgAwaitReady(context.Background(), url, "postgres", lostStatePassword, 50*time.Millisecond, pc)
		var timeout *engine.TimeoutError
		if !errors.As(err, &timeout) || !strings.Contains(err.Error(), what) || platform.PgPasswordRefused(err) {
			t.Errorf("%s: %v", what, err)
		}
		if len(pc.said) == 0 {
			t.Errorf("%s: never polled", what)
		}
	}
	if starting.Logins.Load() < 2 {
		t.Errorf("%d logins", starting.Logins.Load())
	}
}

// lostStateSession answers one query, with the driver's own error as the real connection does.
type lostStateSession struct {
	rows [][]string
	err  error
	args []any
}

func (s *lostStateSession) PgExec(context.Context, string) error { return errors.New("only read here") }
func (s *lostStateSession) PgQuery(_ context.Context, _ string, args ...any) ([][]string, error) {
	s.args = args
	return s.rows, s.err
}

// NOTHING THERE AND NOT ANSWERED ARE TWO ANSWERS. The callers make a credential anew on the first
// and must stop on the second.
func TestPgTheLostStateReadsTellNoTableFromAnError(t *testing.T) {
	ctx := context.Background()
	reads := map[string]func(platform.PgSession) (bool, error){
		"idp_seed": func(s platform.PgSession) (bool, error) { return platform.PgIdpSeeded(ctx, s) },
		"pd_setting": func(s platform.PgSession) (bool, error) {
			_, found, err := platform.PgReleaseSealingKey(ctx, s, "prod")
			return found, err
		},
		"pd_resource": func(s platform.PgSession) (bool, error) {
			usable, unusable, err := platform.PgRegisteredPasswords(ctx, s)
			return len(usable)+len(unusable) > 0, err
		},
	}
	for what, read := range reads {
		if found, err := read(&lostStateSession{rows: [][]string{{"a-value", "a-second"}}}); !found || err != nil {
			t.Errorf("%s: a row reads %v, %v", what, found, err)
		}
		if found, err := read(&lostStateSession{}); found || err != nil {
			t.Errorf("%s: no row reads %v, %v", what, found, err)
		}
		if found, err := read(&lostStateSession{err: &pgconn.PgError{Code: "42P01"}}); found || err != nil {
			t.Errorf("%s: no table reads %v, %v", what, found, err)
		}
		for _, failure := range []error{&pgconn.PgError{Code: "42501", Message: "permission denied"}, errors.New("conn closed")} {
			if _, err := read(&lostStateSession{err: failure}); err == nil {
				t.Errorf("%s: %v was swallowed", what, failure)
			}
		}
	}
}

func TestPgTheSealingKeyIsReadOfTheReleaseServiceInThisEnvironment(t *testing.T) {
	session := &lostStateSession{rows: [][]string{{"the-key"}}}
	key, found, err := platform.PgReleaseSealingKey(context.Background(), session, "prod")
	if key != "the-key" || !found || err != nil {
		t.Fatalf("%q %v %v", key, found, err)
	}
	if len(session.args) != 3 || session.args[0] != "qits-release" || session.args[1] != "prod" ||
		session.args[2] != "QITS_RELEASE_SEALING_KEY" {
		t.Errorf("asked %v", session.args)
	}
	if _, _, err := platform.PgReleaseSealingKey(context.Background(), &lostStateSession{rows: [][]string{{" "}}}, "prod"); err == nil {
		t.Error("a blank key was taken for none")
	}
}
