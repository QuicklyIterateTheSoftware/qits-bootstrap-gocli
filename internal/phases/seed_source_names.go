package phases

// No build tag: Boot.SourceNames calls seedReadSourceNames, so this file — with the holder type
// and the go.mod reading it needs — compiles in every build of the package, while the rest of the
// SeedPhases port is behind port_seed.

import (
	"context"
	"regexp"
	"sort"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// seedPhases is the hand-built part: everything the pipeline cannot make for itself on the first
// boot, plus the files the seed stack is started from. Java: phases.SeedPhases.
//
// EVERY ONE OF THESE BUILDS READS A CHECKOUT THE sources PHASE HAS ALREADY STOOD AT THIS BOOT'S
// IDENTITY — the newest release tag in a restore, main under --ship-mains. The seed containers are
// scaffolding and are replaced within the hour, but scaffolding that migrates a database or
// publishes a coordinate has to agree with the successor that replaces it, so there is one commit
// per repository per boot and no phase here picks its own.
type seedPhases struct {
	boot *Boot

	// recordedIdpClients reads the deployer's idp-client rows: platform.PgRecordedIdpClients when
	// nil. A test hands in its own.
	recordedIdpClients func(ctx context.Context, environmentName string) (map[string]platform.PgIdpRow, error)
	// recordIdpClient writes one: platform.PgRecordIdpClient when nil. A test hands in its own.
	recordIdpClient func(ctx context.Context, applicationName, environmentName, clientID, secret string) (bool, error)
	// idpProbePause is the wait between two tries of a token probe that got no clear answer
	// (idpProbeTries). A test hands in none.
	idpProbePause time.Duration
}

func newSeedPhases(b *Boot) *seedPhases {
	return &seedPhases{boot: b, idpProbePause: idpProbePause}
}

// seedReadSourceNames is what Boot.SourceNames keeps: SeedPhases.readSourceNames.
func seedReadSourceNames(ctx context.Context, b *Boot) (platform.SourceNames, error) {
	return newSeedPhases(b).readSourceNames(ctx)
}

// seedGoMod is one go.mod, and the go.sum beside it or "". Java: SeedPhases.GoMod.
type seedGoMod struct {
	Origin string
	GoMod  string
	GoSum  string
}

var seedGoSumOfMod = regexp.MustCompile(`mod$`)

// goMods is every go.mod of the hosted repositories, at the ref the train releases.
func (s *seedPhases) goMods(ctx context.Context) ([]seedGoMod, error) {
	b := s.boot
	e, err := b.Estate(ctx)
	if err != nil {
		return nil, err
	}
	var files []seedGoMod
	for _, name := range e.Repos() {
		repo := b.State.RepoDir(name)
		paths, err := b.Git.GoModsAt(ctx, repo, "main")
		if err != nil {
			return nil, err
		}
		for _, path := range paths {
			goMod, _ := b.Git.FileAt(ctx, repo, "main", path)
			goSum, _ := b.Git.FileAt(ctx, repo, "main", seedGoSumOfMod.ReplaceAllString(path, "sum"))
			files = append(files, seedGoMod{Origin: model.Repo(name) + "/" + path, GoMod: goMod, GoSum: goSum})
		}
	}
	return files, nil
}

// readSourceNames is what Boot.SourceNames keeps: the prefixes of every go.mod and go.sum on the
// main of the checkouts (model.GoPrefixes), by the files that name them, handed to
// platform.SourceNamesOf.
func (s *seedPhases) readSourceNames(ctx context.Context) (platform.SourceNames, error) {
	files, err := s.goMods(ctx)
	if err != nil {
		return platform.SourceNames{}, err
	}
	// A TreeMap of TreeSets in the Java: each prefix's files sorted and named once.
	named := map[string]map[string]bool{}
	for _, file := range files {
		for _, prefix := range model.GoPrefixes(file.GoMod, file.GoSum) {
			if named[prefix] == nil {
				named[prefix] = map[string]bool{}
			}
			named[prefix][file.Origin] = true
		}
	}
	prefixes := map[string][]string{}
	for prefix, origins := range named {
		for origin := range origins {
			prefixes[prefix] = append(prefixes[prefix], origin)
		}
		sort.Strings(prefixes[prefix])
	}
	return platform.SourceNamesOf(prefixes)
}
