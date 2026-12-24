package platform

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// SourceNames is what the sources call the platform they were written on (qits-4823):
// qits-bootstrap-cli's SourceNames record. Their files spell its domain, and a platform on another
// domain builds the same files, so each service that looks for such a name has to be told it. The
// values are read from the sources, never written here.
//
// This is the one list of who is told what: Settings becomes rows of the deployer's settings
// store, and StackLines the same rows for a service of the seed stack. A further name of this kind
// is one more component and its rows.
type SourceNames struct {
	// GoModulePrefix is what the platform's own Go modules start with, qits.<domain>.
	GoModulePrefix string
}

const (
	// GoModulePrefixKey is the prefix in qits-artifacts, qits-release and qits-system, which have
	// to agree on it, and in qits-workspaces and qits-projects, which hand it to their containers
	// (qits-4830).
	GoModulePrefixKey = "QITS_GO_MODULE_PREFIX"
	// MaintenanceGoPrefixesKey is qits-maintenance's list of the prefixes that are the platform's
	// own.
	MaintenanceGoPrefixesKey = "QITS_MAINTENANCE_INTERNAL_GO_PREFIXES"
)

// sourceNamesGoModulePrefix is the rule of those services: any other value stops their start.
var sourceNamesGoModulePrefix = regexp.MustCompile(`^qits(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?){2,}$`)

// NewSourceNames is the names for one prefix, and an error for a prefix those services refuse.
func NewSourceNames(goModulePrefix string) (SourceNames, error) {
	if !sourceNamesGoModulePrefix.MatchString(goModulePrefix) {
		return SourceNames{}, fmt.Errorf("the platform's Go modules start with '%s', and its "+
			"services take only qits.<domain>, in lowercase", goModulePrefix)
	}
	return SourceNames{GoModulePrefix: goModulePrefix}, nil
}

// SourceNamesOf is the names of the platform, from each prefix the platform's own modules carry
// with the go.mod files that name it. It is an error unless there is exactly one: a store holds
// modules of one.
func SourceNamesOf(goModulePrefixes map[string][]string) (SourceNames, error) {
	if len(goModulePrefixes) == 0 {
		return SourceNames{}, fmt.Errorf("no go.mod on the main of the platform's repositories " +
			"names a module qits.<domain>/<repository>, so the prefix of the platform's " +
			"Go modules is unknown")
	}
	if len(goModulePrefixes) > 1 {
		// The fewest files first: those are most likely the wrong ones. Ties by the prefix, and the
		// files sorted, so the message is the same on every run.
		prefixes := make([]string, 0, len(goModulePrefixes))
		for prefix := range goModulePrefixes {
			prefixes = append(prefixes, prefix)
		}
		sort.SliceStable(prefixes, func(i, j int) bool {
			a, b := len(goModulePrefixes[prefixes[i]]), len(goModulePrefixes[prefixes[j]])
			if a != b {
				return a < b
			}
			return prefixes[i] < prefixes[j]
		})
		parts := make([]string, 0, len(prefixes))
		for _, prefix := range prefixes {
			files := append([]string(nil), goModulePrefixes[prefix]...)
			sort.Strings(files)
			parts = append(parts, prefix+" in "+strings.Join(files, ", "))
		}
		return SourceNames{}, errors.New("the go.mod files, each with its go.sum, disagree on " +
			"the prefix of the platform's Go modules, and its store takes one: " +
			strings.Join(parts, "; "))
	}
	var only string
	for prefix := range goModulePrefixes {
		only = prefix
	}
	return NewSourceNames(only)
}

// Settings is the settings of a platform on domain. None where the sources name that domain:
// there every service derives the same value itself, and only what applies is stated.
func (s SourceNames) Settings(domain string) []Setting {
	if s.GoModulePrefix == "qits."+domain {
		return nil
	}
	return []Setting{
		s.goModulePrefix(model.Artifacts, GoModulePrefixKey),
		s.goModulePrefix(model.Release, GoModulePrefixKey),
		s.goModulePrefix("system", GoModulePrefixKey),
		s.goModulePrefix(model.Workspaces, GoModulePrefixKey),
		s.goModulePrefix(model.Projects, GoModulePrefixKey),
		s.goModulePrefix(model.Maintenance, MaintenanceGoPrefixesKey),
	}
}

func (s SourceNames) goModulePrefix(name, key string) Setting {
	return Setting{model.Application(name), key, s.GoModulePrefix, false}
}

// StackLines is the settings of one service, as lines of its environment: in the seed stack.
func (s SourceNames) StackLines(name, domain string) string {
	var lines strings.Builder
	for _, setting := range s.Settings(domain) {
		if setting.Application == model.Application(name) {
			lines.WriteString("\n      # The sources name another domain than this platform's.\n" +
				"      " + setting.Key + ": " + setting.Value)
		}
	}
	return lines.String()
}
