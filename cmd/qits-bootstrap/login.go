package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/phases"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/workstation"
)

// The seams login and git-credential are tested through: git's request on stdin, the credential
// store, the idp's token endpoint and the browser.
var (
	loginStdin     io.Reader = os.Stdin
	newLoginStore            = func() workstation.CredentialStore { return workstation.SecretToolCredentialStore{} }
	newLoginTokens           = func() loginTokens { return api.NewTokenClient() }
	openBrowser              = func(url string) error {
		// This CLI's workstation image is Linux. xdg-open delegates to the user's browser.
		return exec.Command("xdg-open", url).Start()
	}
	// loginLookup is the configured-value lookup Settings resolves from; nil is the real one.
	loginLookup func(name string) (string, bool)
)

// loginTokens is api.TokenClient, at the seam a test answers instead.
type loginTokens interface {
	Exchange(ctx context.Context, idpURL, code, redirectURI, verifier string) (api.OAuthToken, error)
	Refresh(ctx context.Context, credential api.WorkstationCredential) (api.OAuthToken, error)
}

// LoginCommand: authorizes this workstation for the deliberately constrained external Git
// namespace.
func loginCommand() command {
	return command{
		name:        "login",
		description: "Log this workstation in for external Git pushes.",
		options: []option{
			// picocli rendered ${DEFAULT-VALUE} of an option with no default as "null", which is
			// what the Java help said; the default is worked out in the body from QITS_DOMAIN.
			{names: []string{"--idp-url"}, label: "<idpUrl>", description: "IdP public base URL. Default: null"},
			{names: []string{"--git-host"}, label: "<gitHost>", description: "Git HTTP origin. Default: null"},
			{names: []string{"--audience"}, label: "<audience>", description: "OAuth audience. Default: qits-platform"},
			{names: []string{"--timeout"}, label: "<timeout>", description: "Seconds to wait for browser login. Default: 300"},
		},
		define: func(fs *flag.FlagSet) func(context.Context, []string, io.Writer, io.Writer) int {
			var idpURL, gitHost, audience optionalString
			fs.Var(&idpURL, "idp-url", "")
			fs.Var(&gitHost, "git-host", "")
			fs.Var(&audience, "audience", "")
			timeout := fs.Int64("timeout", 300, "")
			return func(ctx context.Context, _ []string, stdout, stderr io.Writer) int {
				code, err := login(ctx, idpURL.value, gitHost.value, audience.value,
					time.Duration(*timeout)*time.Second, stdout, stderr)
				if err != nil {
					fmt.Fprintln(stderr, "login: "+err.Error())
					return 1
				}
				return code
			}
		},
	}
}

// optionalString is a string option that may be absent — Java's null.
type optionalString struct{ value *string }

func (o *optionalString) String() string {
	if o.value == nil {
		return ""
	}
	return *o.value
}

func (o *optionalString) Set(v string) error { o.value = &v; return nil }

func login(ctx context.Context, idpURL, gitHost, audience *string, timeout time.Duration,
	stdout, stderr io.Writer) (int, error) {
	// EVERY SERVICE HAS A HOST OF ITS OWN, the idp and the git host included, and EVERY PUBLIC
	// NAME IS READ RIGHT TO LEFT: <app>[.<env>].<project>.<domain>. This platform is the
	// project called `qits`, which has environments disabled, so the names are flat:
	// idp.qits.<domain> and githost.qits.<domain> (model.ProjectHasEnvironments).
	// QITS_ENV_NAME is read where it is set, but nothing here requires it any more: the token is
	// asked for the one platform audience (phases.PlatformAudience), not a per-environment one,
	// and ProjectHasEnvironments being false means the hostnames never carried a tier either.
	// There is no localhost arm any more: since 2026.1001.41945 a platform cannot be bootstrapped
	// without QITS_DOMAIN (BootstrapConfig.RequiredDomain), so a platform this command could
	// reach under a localhost name does not exist. QITS_DOMAIN is therefore read as a settled
	// fact of the platform being logged in to, not as a switch between two kinds of platform, and
	// is required; QITS_ENV_NAME is not.
	//
	// The lookup reads the .env file in the working directory under the environment, the way the
	// rest of this CLI's knobs are read (config.Load): reading the raw environment alone would
	// silently miss a QITS_DOMAIN set only in `.env`.
	lookup := loginLookup
	if lookup == nil {
		configured, err := configuredLookup()
		if err != nil {
			return 0, err
		}
		lookup = configured
	}
	settings := resolveLoginSettings(lookup)
	if settings.domain == "" {
		fmt.Fprintln(stderr, domainRefusal)
		return 2, nil
	}
	domain, err := config.CheckedDomain(settings.domain)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 2, nil
	}
	environment := environmentName(settings.environment)
	idpHost := serviceHost("idp", domain, environment)
	gitHostDefault := serviceHost("githost", domain, environment)
	resolvedIdp := idpHost + "/idp"
	if idpURL != nil {
		resolvedIdp = *idpURL
	} else if settings.idpURL != "" {
		resolvedIdp = settings.idpURL
	}
	resolvedIdp = api.TrimURL(resolvedIdp)
	// Git goes through the edge, at the git host's own name. The edge is the boundary which
	// turns Git's Basic oauth2 token into the forwarded identity headers the raw githost routes
	// enforce.
	rawOrigin := gitHostDefault
	if gitHost != nil {
		rawOrigin = *gitHost
	} else if settings.gitHostURL != "" {
		rawOrigin = settings.gitHostURL
	}
	origin, err := workstation.NormalizeGitOrigin(rawOrigin)
	if err != nil {
		return 0, err
	}
	resolvedAudience := phases.PlatformAudience
	if audience != nil {
		resolvedAudience = *audience
	}
	pkce, err := workstation.NewPkce()
	if err != nil {
		return 0, err
	}
	state, err := workstation.State()
	if err != nil {
		return 0, err
	}
	callback, err := workstation.OpenLoopbackCallback()
	if err != nil {
		return 0, err
	}
	defer callback.Close()
	authorize := resolvedIdp + "/authorize?" + api.EncodeForm(map[string]string{
		"response_type": "code", "client_id": api.WorkstationClientID,
		"redirect_uri": callback.RedirectURI(), "code_challenge": pkce.Challenge,
		"code_challenge_method": "S256", "audience": resolvedAudience, "state": state})
	fmt.Fprintln(stdout, "Opening your browser to sign in to qits…")
	if err := openBrowser(authorize); err != nil {
		return 0, err
	}
	fmt.Fprintln(stdout, "If it says that no session exists, sign in at "+resolvedIdp+
		"/login and run qits-bootstrap login again.")
	result, err := callback.Await(ctx, timeout)
	if err != nil {
		return 0, err
	}
	if state != result.State || result.Code == "" || result.Error != "" {
		fmt.Fprintln(stderr, "The IdP did not complete the requested login.")
		return 1, nil
	}
	token, err := newLoginTokens().Exchange(ctx, resolvedIdp, result.Code, callback.RedirectURI(), pkce.Verifier)
	if err != nil {
		return 0, err
	}
	if err := newLoginStore().Save(ctx, workstation.Credential{IdpURL: resolvedIdp,
		Audience: resolvedAudience, GitOrigin: origin, RefreshToken: token.RefreshToken}); err != nil {
		return 0, err
	}
	fmt.Fprintln(stdout, "This workstation is ready for Git pushes to "+origin+".")
	fmt.Fprintln(stdout, "Configure Git once: git config --global credential.helper '!qits-bootstrap git-credential'")
	return 0, nil
}

// serviceHost is one service's public origin, CARRYING THE PLATFORM'S PROJECT LABEL:
// https://<app>.qits.<domain>. The qits project has environments disabled, so no env label is in
// the name; model.InnermostDoor makes that choice for login and the closing report alike.
//
// Names are read right to left — <app>[.<env>].<project>.<domain>, each label inside the one to
// its right — and the project label is MANDATORY: there is no unqualified application tier and no
// top-level <env>.<domain> tier. The platform this command logs a workstation in to is simply the
// project called qits, which is why that slug is spelled here and nowhere else in this file.
func serviceHost(app, domain, environment string) string {
	return "https://" + app + "." + model.InnermostDoor(environment, model.Project+"."+domain)
}

// environmentName is THE ENVIRONMENT NAME, OR "" WHEN IT IS NOT CONFIGURED.
//
// QITS_ENV_NAME decides it, and there is no default — but nothing here requires it any more: the
// hostnames are flat (idp.qits.<domain>, ProjectHasEnvironments false) and the token is asked for
// the one platform audience, not a per-environment one, so an unset name is simply passed through
// as "" (Java: null) rather than guessed or refused.
func environmentName(configured string) string {
	return strings.TrimSpace(configured)
}

// domainRefusal is WHAT IS SAID WHEN QITS_DOMAIN IS NOT SET AT ALL. Since release 2026.1001.41945 a
// platform cannot be bootstrapped without a domain (config.DomainMissingRefusal,
// BootstrapConfig.RequiredDomain), so there is no platform this command could still reach without
// one — the refusal fires before the browser opens rather than reaching for a host that answers to
// nobody.
const domainRefusal = "QITS_DOMAIN is not set, and login has no platform to ask: " +
	"a platform cannot be bootstrapped without a domain any more, so there is no name left " +
	"to guess at. Set QITS_DOMAIN in .env or in the environment to the domain this platform " +
	"was bootstrapped with (--domain), and run `qits-bootstrap login` again."

// loginSettings is THE KNOBS THIS COMMAND READS BEFORE ANYTHING ELSE RUNS, resolved through one
// lookup function, so a test can feed it values of its own without touching the real environment.
// domain is stripped and "" when unset; environment, idpURL and gitHostURL are stripped and ""
// when unset or blank.
type loginSettings struct {
	domain, environment, idpURL, gitHostURL string
}

func resolveLoginSettings(lookup func(name string) (string, bool)) loginSettings {
	get := func(name string) string {
		value, _ := lookup(name)
		return strings.TrimSpace(value)
	}
	return loginSettings{domain: get("qits.domain"), environment: get("qits.env-name"),
		idpURL: get("qits.idp-url"), gitHostURL: get("qits.git-host-url")}
}

// configuredLookup is THE LOOKUP login FEEDS loginSettings: A VALUE SOMEBODY SET, NEVER A DEFAULT.
// BootstrapConfig carries its defaults (env-name prod among them), and a lookup through it would
// answer prod on a workstation that never set QITS_ENV_NAME — exactly the guess
// loginSettings.environment must not report as configured. So it reads the sources themselves: the
// .env file in the working directory, with the environment over it, each name in the three
// spellings SmallRye's environment source answered to (qits.env-name, qits_env_name,
// QITS_ENV_NAME).
func configuredLookup() (func(name string) (string, bool), error) {
	dir, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	values, err := config.ReadDotEnv(filepath.Join(dir, config.DotEnv))
	if err != nil {
		return nil, err
	}
	for _, entry := range os.Environ() {
		if k, v, ok := strings.Cut(entry, "="); ok {
			values[k] = v
		}
	}
	return lookupIn(values), nil
}

var nonAlnumName = regexp.MustCompile(`[^A-Za-z0-9]`)

// lookupIn answers a qits.<property> name from values in SmallRye's three spellings; an empty value
// is no value.
func lookupIn(values map[string]string) func(name string) (string, bool) {
	return func(name string) (string, bool) {
		underscored := nonAlnumName.ReplaceAllString(name, "_")
		for _, spelling := range []string{name, underscored, strings.ToUpper(underscored)} {
			if v, ok := values[spelling]; ok && v != "" {
				return v, true
			}
		}
		return "", false
	}
}

// GitCredentialCommand: implements Git's credential-helper protocol and supplies a freshly rotated
// access token.
func gitCredentialCommand() command {
	return command{
		name:           "git-credential",
		description:    "Git credential helper for qits workstation login.",
		positional:     "[<action>]",
		positionalHelp: "Git credential action",
		define: func(fs *flag.FlagSet) func(context.Context, []string, io.Writer, io.Writer) int {
			return func(ctx context.Context, rest []string, stdout, stderr io.Writer) int {
				action := "get"
				if len(rest) > 0 {
					action = rest[0]
				}
				if len(rest) > 1 {
					fmt.Fprintf(stderr, "Unmatched argument at index 2: '%s'\n", rest[1])
					return 2
				}
				if err := gitCredential(ctx, action, loginStdin, stdout); err != nil {
					fmt.Fprintln(stderr, "git-credential: "+err.Error())
					return 1
				}
				return 0
			}
		},
	}
}

func gitCredential(ctx context.Context, action string, stdin io.Reader, stdout io.Writer) error {
	request := readGitRequest(stdin)
	origin, err := workstation.GitOriginFromRequest(request["protocol"], request["host"])
	if err != nil {
		// Not an HTTP request this helper answers for: git asks the next helper.
		return nil
	}
	store := newLoginStore()
	if action == "erase" {
		return store.Remove(ctx, origin)
	}
	if action != "get" {
		// Git's later `store` is intentionally ignored: only qits-bootstrap login can write a refresh token.
		return nil
	}
	saved, found, err := store.Find(ctx, origin)
	if err != nil || !found {
		return err
	}
	token, err := newLoginTokens().Refresh(ctx, saved)
	if err != nil {
		return err
	}
	// Refresh token rotation is persisted before returning the access token to Git.
	if err := store.Save(ctx, workstation.Credential{IdpURL: saved.IdpURL, Audience: saved.Audience,
		GitOrigin: origin, RefreshToken: token.RefreshToken}); err != nil {
		return err
	}
	_, err = fmt.Fprint(stdout, "username=oauth2\npassword="+token.AccessToken+"\n\n")
	return err
}

// readGitRequest is git's key=value lines, up to the first empty one.
func readGitRequest(stdin io.Reader) map[string]string {
	result := map[string]string{}
	scanner := bufio.NewScanner(stdin)
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			break
		}
		if separator := strings.Index(line, "="); separator > 0 {
			result[line[:separator]] = line[separator+1:]
		}
	}
	return result
}
