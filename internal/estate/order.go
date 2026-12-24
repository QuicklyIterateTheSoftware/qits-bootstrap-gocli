package estate

import (
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/graph"
)

// orderUsage is the order command's help, as picocli printed it for the Java command.
const orderUsage = `Usage: qits-bootstrap order [-hV] --wrapper=<wrapper>
Derive the push, replay and deploy order from the wrapper's declarations. Reads
only.
  -h, --help              Show this help message and exit.
  -V, --version           Print version information and exit.
      --wrapper=<wrapper> The wrapper checkout (qits-qits) whose submodules are
                            materialised.
`

// RunOrder is the order subcommand: the boot's order, as the wrapper's repositories declare it
// (qits-3) — what is pushed, what is replayed and the deploy order the plan-train phase would
// plan from this checkout. It reads the checkouts and changes nothing — no git write, no network,
// no docker — so it is safe on any wrapper, including a project agent's /workspace.
//
// args are the arguments after "order". It answers 0 with a derivation, 2 when the declarations
// allow none or the arguments are wrong, and 1 when the checkouts could not be read.
func RunOrder(args []string, stdout, stderr io.Writer) int {
	wrapper := ""
	hasWrapper := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			fmt.Fprint(stdout, orderUsage)
			return 0
		case arg == "-V" || arg == "--version":
			// picocli's version provider printed nothing for this command.
			return 0
		case arg == "--wrapper":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "Missing required parameter for option '--wrapper' (<wrapper>)")
				fmt.Fprint(stderr, orderUsage)
				return 2
			}
			i++
			wrapper, hasWrapper = args[i], true
		case strings.HasPrefix(arg, "--wrapper="):
			wrapper, hasWrapper = strings.TrimPrefix(arg, "--wrapper="), true
		default:
			if strings.HasPrefix(arg, "-") {
				fmt.Fprintf(stderr, "Unknown option: '%s'\n", arg)
			} else {
				fmt.Fprintf(stderr, "Unmatched argument at index %d: '%s'\n", i, arg)
			}
			fmt.Fprint(stderr, orderUsage)
			return 2
		}
	}
	if !hasWrapper {
		fmt.Fprintln(stderr, "Missing required option: '--wrapper=<wrapper>'")
		fmt.Fprint(stderr, orderUsage)
		return 2
	}
	report, err := OrderReport(WorkingTree(wrapper))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprint(stdout, report.Text)
	if !report.Derived {
		return 2
	}
	return 0
}

// Report is the order report's text, and whether a derivation was possible at all.
type Report struct {
	Text    string
	Derived bool
}

// OrderReport is everything order prints, for any form of the checkouts. A checkout that will
// not read, or a source that names a repository twice, is an error; a cycle is a report that
// says so and is not Derived.
func OrderReport(checkouts Checkouts) (Report, error) {
	source, err := ReadCheckouts(checkouts)
	if err != nil {
		return Report{}, err
	}
	g, err := graph.Of(source, ResourceProviders)
	if err != nil {
		return Report{}, err
	}
	var out strings.Builder

	var cycles [][]string
	for _, component := range g.Components(graph.AllKinds...) {
		if len(component) > 1 {
			members := append([]string(nil), component...)
			sort.Strings(members)
			cycles = append(cycles, members)
		}
	}
	out.WriteString("repositories: " + strconv.Itoa(len(g.Nodes())) + "\n")
	out.WriteString("cycles: ")
	if len(cycles) == 0 {
		out.WriteString("none")
	} else {
		var sets []string
		for _, cycle := range cycles {
			sets = append(sets, javaList(cycle))
		}
		out.WriteString("[" + strings.Join(sets, ", ") + "]")
	}
	out.WriteString("\n")
	out.WriteString("unresolved: " + noneOrEmpty(len(g.Unresolved())) + "\n")
	for _, unresolved := range g.Unresolved() {
		out.WriteString("  " + unresolved.Repository + " " + unresolved.Resource + ": " + unresolved.Reason + "\n")
	}
	out.WriteString("ambiguous: " + noneOrEmpty(len(g.Ambiguous())) + "\n")
	for _, ambiguity := range g.Ambiguous() {
		out.WriteString("  " + ambiguity.Subject + ": " + javaList(ambiguity.Repositories) + "\n")
	}

	order, err := DeriveBootOrder(g, source)
	if err != nil {
		out.WriteString("no order: " + err.Error() + "\n")
		return Report{Text: out.String(), Derived: false}, nil
	}
	out.WriteString("unnamed (no model name): ")
	if len(order.Unnamed) == 0 {
		out.WriteString("none")
	} else {
		out.WriteString(javaList(order.Unnamed))
	}
	out.WriteString("\n")
	out.WriteString("\npushes:  " + javaList(order.Pushes) + "\n")
	out.WriteString("replays: " + javaList(order.Replays) + "\n")
	out.WriteString("deploys: " + javaList(order.Deploys) + "\n")
	return Report{Text: out.String(), Derived: true}, nil
}

// noneOrEmpty is "none" for nothing, and nothing when the entries follow on lines of their own.
func noneOrEmpty(count int) string {
	if count == 0 {
		return "none"
	}
	return ""
}

// javaList is a list as Java's List.toString prints it: [a, b, c].
func javaList(items []string) string {
	return "[" + strings.Join(items, ", ") + "]"
}
