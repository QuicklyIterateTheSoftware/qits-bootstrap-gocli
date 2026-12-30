// Command qits-bootstrap is the Go port of qits-bootstrap-cli (qits-4295): the platform's
// bring-up.
//
// Two modes, and they are opposites: bootstrap brings the platform up on this machine's docker
// daemon through the platform's own pipeline, unwrap takes it off again. Called with no mode, it
// bootstraps — that is the thing people came here to do.
//
// The command tree is the Java CLI's picocli one (BootstrapCli and its subcommands), on the
// standard flag package: the same command names, option names and help texts. A command whose body
// is not ported yet says so and exits 2.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/estate"
	"strings"
	"syscall"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

const notPorted = "not ported yet (qits-4295)"

// option is one picocli @Option, as its help shows it.
type option struct {
	names       []string // "--domain", or "-h", "--help"
	label       string   // "<domain>"; "" for a switch
	description string
}

// command is one picocli @Command.
type command struct {
	name        string
	description string
	hidden      bool
	options     []option
	// positional is the usage's parameter part, e.g. "[<action>]".
	positional string
	// positionalHelp is its help line.
	positionalHelp string
	// define declares the flags on fs and answers the body to run once they are parsed.
	define func(fs *flag.FlagSet) func(ctx context.Context, rest []string, stdout, stderr io.Writer) int
}

// standardHelp is picocli's mixinStandardHelpOptions.
var standardHelp = []option{
	{names: []string{"-h", "--help"}, description: "Show this help message and exit."},
	{names: []string{"-V", "--version"}, description: "Print version information and exit."},
}

const rootName = "qits-bootstrap"

const rootDescription = "Bring the qits platform up on this workstation, and take it down again."

func commands() []command {
	return []command{bootstrapCommand(), restoreCommand(), unwrapCommand(), loginCommand(), gitCredentialCommand(),
		bootstrapEdgeCommand(), progressSupervisorCommand(), orderCommand()}
}

// run is the whole program: the root command, which bootstraps when it is given no mode.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "order" {
		// The estate package parses its own arguments, help included, and answers the exit code.
		return estate.RunOrder(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == api.ProbeSubcommand {
		// names-ready's private probe, in a helper container started from this same binary
		// (api.ProbeMain). Not a picocli command in the Java either — it was HttpProbe's own
		// main — so it is in no help. An exception there was the JVM's exit 1.
		if err := api.ProbeMain(ctx, args[1:], stdout); err != nil {
			fmt.Fprintln(stderr, err.Error())
			return 1
		}
		return 0
	}
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		for _, c := range commands() {
			if c.name == args[0] {
				return execute(ctx, c, args, args[1:], stdout, stderr)
			}
		}
		fmt.Fprintf(stderr, "Unmatched argument at index 0: '%s'\n", args[0])
		rootUsage(stderr)
		return 2
	}
	// The root takes only the standard help options; anything else is picocli's unknown option.
	root := flag.NewFlagSet(rootName, flag.ContinueOnError)
	root.SetOutput(io.Discard)
	help, version := standardFlags(root)
	if err := root.Parse(args); err != nil {
		fmt.Fprintln(stderr, unknownOption(err, args))
		rootUsage(stderr)
		return 2
	}
	if *help {
		rootUsage(stdout)
		return 0
	}
	if *version {
		// The Java CLI declared no version provider, so -V printed nothing.
		return 0
	}
	if root.NArg() > 0 {
		fmt.Fprintf(stderr, "Unmatched argument at index 0: '%s'\n", root.Arg(0))
		rootUsage(stderr)
		return 2
	}
	// BootstrapCli.call(): no mode is bootstrap, with this run's own arguments relayed.
	return execute(ctx, bootstrapCommand(), args, nil, stdout, stderr)
}

// execute parses one command's flags and runs its body. all is this run's whole argument list,
// which the host half relays verbatim (Java: @CommandLineArguments).
func execute(ctx context.Context, c command, all, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(rootName+" "+c.name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	help, version := standardFlags(fs)
	body := c.define(fs)
	if err := fs.Parse(args); err != nil {
		fmt.Fprintln(stderr, unknownOption(err, args))
		usage(stderr, c)
		return 2
	}
	if *help {
		usage(stdout, c)
		return 0
	}
	if *version {
		return 0
	}
	if c.positional == "" && fs.NArg() > 0 {
		fmt.Fprintf(stderr, "Unmatched argument at index %d: '%s'\n", len(args)-fs.NArg()+1, fs.Arg(0))
		usage(stderr, c)
		return 2
	}
	return body(withArgs(ctx, all), fs.Args(), stdout, stderr)
}

type argsKey struct{}

func withArgs(ctx context.Context, all []string) context.Context {
	return context.WithValue(ctx, argsKey{}, append([]string{}, all...))
}

// relayed is this run's own arguments, as they were typed rather than rebuilt from the options: a
// flag added later is passed on without anyone remembering to.
func relayed(ctx context.Context) []string {
	all, _ := ctx.Value(argsKey{}).([]string)
	return all
}

func standardFlags(fs *flag.FlagSet) (help, version *bool) {
	help = fs.Bool("h", false, "")
	fs.BoolVar(help, "help", false, "")
	version = fs.Bool("V", false, "")
	fs.BoolVar(version, "version", false, "")
	return help, version
}

// unknownOption is picocli's message, naming the option as it was typed: the flag package's own
// takes its dashes off.
func unknownOption(err error, args []string) string {
	message := err.Error()
	if name, ok := strings.CutPrefix(message, "flag provided but not defined: "); ok {
		bare := strings.TrimLeft(name, "-")
		for _, arg := range args {
			typed, _, _ := strings.Cut(arg, "=")
			if strings.TrimLeft(typed, "-") == bare && strings.HasPrefix(typed, "-") {
				return "Unknown option: '" + typed + "'"
			}
		}
		return "Unknown option: '" + name + "'"
	}
	if errors.Is(err, flag.ErrHelp) {
		return ""
	}
	return message
}

// --- help, in picocli's shape ------------------------------------------------------------------

func rootUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: "+rootName+" [-hV] [COMMAND]")
	fmt.Fprintln(w, rootDescription)
	writeOptions(w, standardHelp)
	fmt.Fprintln(w, "Commands:")
	width := 0
	for _, c := range commands() {
		if !c.hidden {
			width = max(width, len(c.name))
		}
	}
	for _, c := range commands() {
		if !c.hidden {
			fmt.Fprintf(w, "  %-*s  %s\n", width, c.name, c.description)
		}
	}
}

func usage(w io.Writer, c command) {
	line := "Usage: " + rootName + " " + c.name + " [-hV]"
	for _, o := range c.options {
		long := o.names[len(o.names)-1]
		if o.label == "" {
			line += " [" + long + "]"
		} else {
			line += " [" + long + "=" + o.label + "]"
		}
	}
	if c.positional != "" {
		line += " " + c.positional
	}
	fmt.Fprintln(w, line)
	if c.description != "" {
		fmt.Fprintln(w, c.description)
	}
	if c.positional != "" {
		fmt.Fprintf(w, "      %s   %s\n", c.positional, c.positionalHelp)
	}
	writeOptions(w, append(append([]option{}, c.options...), standardHelp...))
}

func writeOptions(w io.Writer, options []option) {
	render := func(o option) string {
		names := strings.Join(o.names, ", ")
		if len(o.names) == 1 {
			names = "    " + names
		}
		if o.label != "" {
			names += "=" + o.label
		}
		return names
	}
	width := 0
	for _, o := range options {
		width = max(width, len(render(o)))
	}
	for _, o := range options {
		fmt.Fprintf(w, "  %-*s   %s\n", width, render(o), o.description)
	}
}

// --- flag values picocli had and the flag package has not ---------------------------------------

// optionalBool is a picocli Boolean option: nil when it was not given, true when it was.
type optionalBool struct{ value *bool }

func (b *optionalBool) String() string {
	if b == nil || b.value == nil {
		return ""
	}
	return fmt.Sprint(*b.value)
}
func (b *optionalBool) Set(s string) error {
	v := s == "" || strings.EqualFold(s, "true")
	if !v && !strings.EqualFold(s, "false") {
		return fmt.Errorf("invalid boolean value '%s'", s)
	}
	b.value = &v
	return nil
}
func (b *optionalBool) IsBoolFlag() bool { return true }

// repeated is a picocli List option: every value, in the order given.
type repeated []string

func (r *repeated) String() string { return strings.Join(*r, ",") }
func (r *repeated) Set(s string) error {
	*r = append(*r, s)
	return nil
}
