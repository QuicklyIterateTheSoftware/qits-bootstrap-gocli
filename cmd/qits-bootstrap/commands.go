package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/estate"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/host"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/ingress"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/ui"
)

// loadConfig is the Quarkus @ConfigMapping's read: .env in the working directory under the real
// environment.
func loadConfig() (config.BootstrapConfig, error) {
	dir, err := os.Getwd()
	if err != nil {
		return config.BootstrapConfig{}, err
	}
	return config.Load(dir, os.Environ())
}

// launch is the host half: HostLauncher.run, relaying the payload's exit code.
func launch(ctx context.Context, cfg config.BootstrapConfig, args []string, bootstrap bool, stdout, stderr io.Writer) int {
	launcher, err := host.NewLauncher()
	if err == nil {
		var exit int
		exit, err = launcher.Run(ctx, cfg, args, bootstrap, stdout)
		if err == nil {
			return exit
		}
	}
	fmt.Fprintln(stderr, err.Error())
	return 2
}

// BootstrapCommand.
func bootstrapCommand() command {
	return command{
		name:        "bootstrap",
		description: "Build the seed, start it, and push the platform through its own pipeline.",
		options: []option{
			{names: []string{"--wrapper-dir"}, label: "<wrapperDir>", description: "The wrapper repository whose submodule checkouts are the sources."},
			{names: []string{"--skip-build"}, description: "The seed images and the daemon binary exist; skip to compose and the pushes."},
			{names: []string{"--ship-mains"}, description: "IGNORED. A deployment is qits/<app>:<version> and an unreleased main " +
				"has none; every checkout is stood at its release (QITS_SHIP_MAINS)."},
			{names: []string{"--no-tui"}, description: "Plain sequential output, even on a terminal that could take the live display."},
			{names: []string{"--platform-env"}, label: "<name>", description: "The standing environment to build the platform in. It holds the " +
				"platform plane and names every wire alias. Default: prod (QITS_ENV_NAME)."},
			{names: []string{"--domain"}, label: "<domain>", description: "The domain to serve: the name every service is addressed under and the " +
				"edge's certificate is issued for. Required. Its zone must exist at Hetzner; " +
				"the edge writes the records (QITS_DOMAIN)."},
			{names: []string{"--public-ip"}, label: "<ipv4>", description: "This host's public IPv4 address. Mandatory with --domain: it is what " +
				"the edge writes the node record with (QITS_PUBLIC_IP)."},
			{names: []string{"--acme-mode"}, label: "<mode>", description: "staging (default), production or off. Which Let's Encrypt directory the " +
				"edge's certificate is ordered from (QITS_ACME_MODE)."},
			{names: []string{"--acme-email"}, label: "<address>", description: "The ACME account's contact address. Default: hostmaster@<domain>, the " +
				"convention for the role that answers for a domain (QITS_ACME_EMAIL)."},
			{names: []string{"--acme-extra-san"}, label: "<name>", description: "An extra name for the edge's certificate, whole or relative to the " +
				"domain (status.acme). Repeatable. Only for names outside the wildcards " +
				"the edge derives, which already cover every project " +
				"(QITS_ACME_EXTRA_SANS)."},
			{names: []string{"--android-signing-key"}, label: "<path>|new", description: "The Android signing key: a PKCS#12 keystore to import, or new to make " +
				"one. Required when the estate holds an Android app " +
				"(QITS_ANDROID_SIGNING_KEY)."},
			{names: []string{"--android-signing-key-password-file"}, label: "<path>", description: "The file holding the keystore's password. Required with a keystore " +
				"path (QITS_ANDROID_SIGNING_KEY_PASSWORD_FILE)."},
			{names: []string{"--android-signing-key-out"}, label: "<dir>", description: "Where --android-signing-key=new writes the made key and its password, " +
				"mode 0600. Required with new (QITS_ANDROID_SIGNING_KEY_OUT)."},
		},
		define: func(fs *flag.FlagSet) func(context.Context, []string, io.Writer, io.Writer) int {
			var o config.Overrides
			var wrapperDir string
			var skipBuild, shipMains optionalBool
			var noTui bool
			var extraSans repeated
			fs.StringVar(&wrapperDir, "wrapper-dir", "", "")
			fs.Var(&skipBuild, "skip-build", "")
			fs.Var(&shipMains, "ship-mains", "")
			fs.BoolVar(&noTui, "no-tui", false, "")
			fs.StringVar(&o.PlatformEnv, "platform-env", "", "")
			fs.StringVar(&o.Domain, "domain", "", "")
			fs.StringVar(&o.PublicIP, "public-ip", "", "")
			fs.StringVar(&o.AcmeMode, "acme-mode", "", "")
			fs.StringVar(&o.AcmeEmail, "acme-email", "", "")
			fs.Var(&extraSans, "acme-extra-san", "")
			fs.StringVar(&o.AndroidSigningKey, "android-signing-key", "", "")
			fs.StringVar(&o.AndroidSigningKeyPasswordFile, "android-signing-key-password-file", "", "")
			fs.StringVar(&o.AndroidSigningKeyOut, "android-signing-key-out", "", "")
			return func(ctx context.Context, _ []string, stdout, stderr io.Writer) int {
				fs.Visit(func(f *flag.Flag) {
					if f.Name == "wrapper-dir" {
						o.WrapperDir = &wrapperDir
					}
				})
				o.SkipBuild, o.ShipMains = skipBuild.value, shipMains.value
				o.AcmeExtraSans = strings.Join(extraSans, ",")
				if noTui {
					off := false
					o.Tui = &off
				}
				base, err := loadConfig()
				if err != nil {
					fmt.Fprintln(stderr, err.Error())
					return 2
				}
				effective := o.Apply(base)
				if refusal := refuseWhatLeavesTheMachine(effective); refusal != "" {
					fmt.Fprintln(stderr, refusal)
					return 2
				}
				// The host half. Every address the phases dial is a wire alias on qits-net or, for a
				// private application, on qits-private (qits-2811), so they only ever run inside the
				// payload image — this builds it and runs this same program in it, and relays
				// whatever exit code comes back.
				if !effective.InContainer {
					return launch(ctx, effective, relayed(ctx), true, stdout, stderr)
				}
				// TODO(qits-4295): the payload half — DockerLogin.adopt($HOME), the run log, Boot,
				// BootstrapPlan, the EventFeed and the closing report (BootstrapCommand.call after
				// the launcher). host.AdoptDockerLogin is ported; the rest are the phases.
				fmt.Fprintln(stderr, "bootstrap: "+notPorted)
				return 2
			}
		},
	}
}

// refuseWhatLeavesTheMachine is the check BootstrapCommand makes BEFORE either half does anything,
// and on the host half too: every one of these values LEAVES this machine — into the records the
// edge writes at Hetzner, and into a certificate request to Let's Encrypt — and none of them is
// undone by rerunning with the spelling fixed. The pair rule is checked in the same breath: a
// domain with no address is a name that resolves to nothing, and it is far cheaper to say so here
// than four hours in. The message is the whole output — no stack trace, since there is no bug
// here to report. "" is no refusal.
func refuseWhatLeavesTheMachine(c config.BootstrapConfig) string {
	// A boot without a domain can never pass: the platform is addressed by subdomain and CI
	// reaches it only through its public names. Said first, so a missing domain is not reported as
	// a public address given without one.
	_, present, err := config.DomainNameOf(c)
	if err != nil {
		return err.Error()
	}
	if missing := config.DomainMissingRefusal(present); missing != "" {
		return missing
	}
	if _, err := config.PublicIP(c); err != nil {
		return err.Error()
	}
	mode, err := config.AcmeModeOf(c)
	if err != nil {
		return err.Error()
	}
	// The extra SANs leave the machine the same way, inside the same order — and one bad name
	// fails the WHOLE order, taking the names that would have worked with it.
	domain, err := c.RequiredDomain()
	if err != nil {
		return err.Error()
	}
	if _, err := config.ExtraSans(c, domain); err != nil {
		return err.Error()
	}
	// And the certificate has to be one this host's runner can trust — which the boot only finds
	// out at the names-ready gate, after the whole local build.
	if refusal := config.AcmeEdgeRunnerRefusal(mode); refusal != "" {
		return refusal
	}
	// Which signing-key options go together, and that a named file is one — on the host half too,
	// where a missing path would otherwise become a root-owned mount point.
	if _, err := config.AndroidSigningKeyOf(c); err != nil {
		return err.Error()
	}
	return ""
}

// UnwrapCommand: the opposite of bootstrap — containers, images and networks go, and the volumes
// stay.
//
// The volumes are where the platform's databases, the registry's blobs and the git host's
// repositories live, so removing them is the one decision this command asks for out loud. There
// are three answers, and the middle one is the re-bootstrap's: --with-data-volumes resets every
// database and keeps the config volumes, so the push token, the client secrets and the pullers'
// docker credentials survive a migration that only needs the data gone.
func unwrapCommand() command {
	return command{
		name: "unwrap",
		description: "Remove the platform's containers, images and networks. " +
			"Volumes stay unless --with-volumes or --with-data-volumes.",
		options: []option{
			{names: []string{"--with-volumes"}, description: "Also delete the qits-* volumes: databases, registry blobs, git host. " +
				"The full clean slate."},
			{names: []string{"--with-data-volumes"}, description: "Also delete the qits-*-data volumes (and qits-maven-seed), keeping " +
				"qits-*-config and the qits-maven-cache download cache. The re-bootstrap's " +
				"answer. Not with --with-volumes."},
			{names: []string{"--dry-run"}, description: "List what would go, remove nothing."},
			{names: []string{"--wrapper-dir"}, label: "<wrapperDir>", description: "Where the generated compose file is."},
			{names: []string{"--no-tui"}, description: "Plain sequential output."},
		},
		define: func(fs *flag.FlagSet) func(context.Context, []string, io.Writer, io.Writer) int {
			withVolumes := fs.Bool("with-volumes", false, "")
			withDataVolumes := fs.Bool("with-data-volumes", false, "")
			_ = fs.Bool("dry-run", false, "")
			wrapperDir := fs.String("wrapper-dir", "", "")
			noTui := fs.Bool("no-tui", false, "")
			return func(ctx context.Context, _ []string, stdout, stderr io.Writer) int {
				// Refused rather than ranked. The two flags mean different sweeps, and a run that
				// silently picked one would delete either more or less than the person typing both
				// expected.
				if *withVolumes && *withDataVolumes {
					fmt.Fprintln(stderr, "--with-volumes and --with-data-volumes are two different sweeps: "+
						"the first removes every qits-* volume, the second removes the data ones and "+
						"keeps qits-*-config. Name one.")
					return 2
				}
				var o config.Overrides
				fs.Visit(func(f *flag.Flag) {
					if f.Name == "wrapper-dir" {
						o.WrapperDir = wrapperDir
					}
				})
				if *noTui {
					off := false
					o.Tui = &off
				}
				base, err := loadConfig()
				if err != nil {
					fmt.Fprintln(stderr, err.Error())
					return 2
				}
				effective := o.Apply(base)
				// The host half, after the refusal above so a mistyped sweep is answered without
				// building anything. unwrap runs in the container for the same reason bootstrap
				// does: it disconnects itself from the platform's networks before it removes them,
				// which only a member can do.
				if !effective.InContainer {
					return launch(ctx, effective, relayed(ctx), false, stdout, stderr)
				}
				// TODO(qits-4295): the payload half — the run log, Boot, UnwrapPhases(withVolumes,
				// withDataVolumes, dryRun) on the PhaseEngine, and the closing note about the volumes
				// that stay (UnwrapCommand.call after the launcher).
				fmt.Fprintln(stderr, "unwrap: "+notPorted)
				return 2
			}
		},
	}
}

func notPortedBody(name string) func(context.Context, []string, io.Writer, io.Writer) int {
	return func(_ context.Context, _ []string, _, stderr io.Writer) int {
		fmt.Fprintln(stderr, name+": "+notPorted)
		return 2
	}
}

// LoginCommand. TODO(qits-4295): its body — the browser sign-in at the idp and the git host's
// credential store (LoginCommand.call).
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
			fs.String("idp-url", "", "")
			fs.String("git-host", "", "")
			fs.String("audience", "", "")
			fs.Int64("timeout", 300, "")
			return notPortedBody("login")
		},
	}
}

// GitCredentialCommand. TODO(qits-4295): its body — git's credential-helper protocol over the
// login's stored token (GitCredentialCommand.call).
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
				_ = action
				return notPortedBody("git-credential")(ctx, rest, stdout, stderr)
			}
		},
	}
}

// BootstrapIngressCommand: the entrypoint run by the disposable, non-Swarm bootstrap ingress
// container. Its settings are the environment file the ingress lifecycle wrote.
func bootstrapEdgeCommand() command {
	return command{
		name:        "bootstrap-edge",
		description: "Run the temporary bootstrap ingress that serves the progress page.",
		define: func(*flag.FlagSet) func(context.Context, []string, io.Writer, io.Writer) int {
			return func(ctx context.Context, _ []string, _, stderr io.Writer) int {
				settings, err := ingress.SettingsFromEnvironment(os.Getenv)
				if err == nil {
					// The process is the ingress. A signal ends ctx, which closes the server.
					err = ingress.Serve(ctx, settings)
				}
				if err != nil {
					fmt.Fprintln(stderr, "bootstrap-edge: "+err.Error())
					return 1
				}
				return 0
			}
		},
	}
}

// ProgressSupervisorCommand, hidden: the durable supervisor the launcher starts as
// qits-bootstrap-progress. It keeps the public progress surface alive independently of a
// bootstrap worker: it publishes a BootState and replaces its snapshot from --state every 100 ms,
// and the browser view's server serves it — bound first, as the Java CLI's Quarkus bound it at
// process start, when QITS_WEB_BIND says so (the launcher sets it for this container).
func progressSupervisorCommand() command {
	return command{
		name:    "progress-supervisor",
		hidden:  true,
		options: []option{{names: []string{"--state"}, label: "<state>", description: ""}},
		define: func(fs *flag.FlagSet) func(context.Context, []string, io.Writer, io.Writer) int {
			state := fs.String("state", "", "")
			return func(ctx context.Context, rest []string, stdout, stderr io.Writer) int {
				if *state == "" {
					fmt.Fprintln(stderr, "Missing required option: '--state=<state>'")
					return 2
				}
				cfg, err := loadConfig()
				if err != nil {
					fmt.Fprintln(stderr, err.Error())
					return 2
				}
				published := ui.NewBootState(2000)
				ui.Publish(published)
				if cfg.WebBind {
					server, err := ui.ServeWeb(cfg.WebHost, cfg.WebPort)
					if err != nil {
						fmt.Fprintln(stderr, "progress-supervisor: "+err.Error())
						return 1
					}
					defer server.Close()
				}
				ticker := time.NewTicker(100 * time.Millisecond)
				defer ticker.Stop()
				for {
					if info, err := os.Stat(*state); err == nil && info.Mode().IsRegular() {
						if data, err := os.ReadFile(*state); err == nil {
							published.ReplaceSnapshot(string(data))
						}
					}
					select {
					case <-ctx.Done():
						return 0
					case <-ticker.C:
					}
				}
			}
		},
	}
}

// OrderCommand: the push, replay and deploy order, derived from the wrapper's declarations.
func orderCommand() command {
	return command{
		name: "order",
		description: "Derive the push, replay and deploy order from the wrapper's declarations." +
			" Reads only.",
		options: []option{{names: []string{"--wrapper"}, label: "<wrapper>",
			description: "The wrapper checkout (qits-qits) whose submodules are materialised."}},
		define: func(fs *flag.FlagSet) func(context.Context, []string, io.Writer, io.Writer) int {
			wrapper := fs.String("wrapper", "", "")
			return func(ctx context.Context, rest []string, stdout, stderr io.Writer) int {
				if *wrapper == "" {
					fmt.Fprintln(stderr, "Missing required option: '--wrapper=<wrapper>'")
					return 2
				}
				// Never reached: run() hands `order` to estate.RunOrder before any flag set is
				// parsed. This entry is kept for the root help's list of commands.
				return estate.RunOrder([]string{"--wrapper", *wrapper}, stdout, stderr)
			}
		},
	}
}
