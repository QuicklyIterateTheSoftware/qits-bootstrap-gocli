package platform

import "strings"

// The seed stack, generated: qits-bootstrap-cli's ComposeTemplate. It is a port of the heredoc in
// qits-local-up.sh, comments and all: the comments are where the reasons live, and a generated
// file nobody can read is a file nobody can fix.
//
// Every service below is keyed and named by its WIRE ALIAS — prod-qits-system for an environment
// service, qits-idp for a platform one, exactly what model.WireAlias derives and exactly what the
// deployer will give the container that replaces it. A container's own name resolves on a
// user-defined network the way an alias does, so naming the seed after the alias is what makes
// the addresses in this very file right from the first second rather than from the first cutover.
// It is also how the deployer finds its predecessor: it searches the qualified alias AND the bare
// application name, so a seed under either spelling is adopted rather than left running beside
// its replacement.

// ComposeTemplate is the seed stack file with values filled in (ComposeTemplate.compose).
func ComposeTemplate(values *TokenValues) string {
	return TokensApply(composeTemplateText, values)
}

// ComposeTemplateOnly is the same file with only the named services left in it (ComposeTemplate.only),
// and the reason it exists is the rule every depends_on in this file was left out for: a service
// the deployer already manages must not be started beside its deployment.
//
// docker stack deploy takes a FILE and no service list — where compose up took both — so the
// choice of what to start is made here rather than on the command line. Deployed without --prune,
// a file naming a subset updates what it names and leaves every other service of the stack alone,
// which is exactly what compose up -d <subset> did.
//
// A service's own lines are everything from its key to the next one; the comment paragraph and
// the blank line above a key belong to the service below them, which is where they are read.
func ComposeTemplateOnly(stackFile string, services []string) string {
	wanted := map[string]bool{}
	for _, service := range services {
		wanted[service] = true
	}
	var kept, pending strings.Builder
	inServices := false
	keeping := true
	for _, line := range strings.Split(stackFile, "\n") {
		if !inServices {
			kept.WriteString(line + "\n")
			inServices = line == "services:"
			continue
		}
		if key, ok := composeServiceKey(line); ok {
			keeping = wanted[key]
			if keeping {
				kept.WriteString(pending.String() + line + "\n")
			}
			pending.Reset()
		} else if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "  #") {
			// Held back: it introduces whatever service comes next, and goes with it.
			pending.WriteString(line + "\n")
		} else if keeping {
			kept.WriteString(line + "\n")
		}
	}
	// The file ends inside a service block, so a trailing newline is all that is owed.
	return strings.TrimRight(kept.String(), " \t\n\r\f\v") + "\n"
}

// composeServiceKey is a service key: two spaces, a name, a colon and nothing after it. Anything
// else is not one.
func composeServiceKey(line string) (string, bool) {
	if !strings.HasPrefix(line, "  ") || strings.HasPrefix(line, "   ") ||
		strings.HasPrefix(line, "  #") || !strings.HasSuffix(line, ":") {
		return "", false
	}
	return line[2 : len(line)-1], true
}
