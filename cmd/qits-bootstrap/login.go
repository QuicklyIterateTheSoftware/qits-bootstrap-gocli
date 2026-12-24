package main

import (
	"context"
	"flag"
	"fmt"
	"io"
)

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
