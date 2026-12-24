package phases

import (
	"context"
	"errors"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// seedReadSourceNames is what Boot.SourceNames keeps: SeedPhases.readSourceNames, the prefixes of
// every go.mod and go.sum on the main of the checkouts (GoSeed.prefixes), by the files that name
// them, handed to platform.SourceNamesOf.
//
// A STUB until SeedPhases is ported: it needs SeedPhases.goMods, which is that port's. The
// SeedPhases port replaces this body (and may move the function beside goMods); its signature is
// what Boot calls.
func seedReadSourceNames(ctx context.Context, b *Boot) (platform.SourceNames, error) {
	return platform.SourceNames{}, errors.New("SeedPhases.readSourceNames is not ported yet")
}
