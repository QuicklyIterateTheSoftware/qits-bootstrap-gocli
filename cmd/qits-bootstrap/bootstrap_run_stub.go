//go:build !(port_rest && port_seed && port_pipeline)

package main

import (
	"context"
	"fmt"
	"io"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
)

// runBootstrap is the payload half while BootstrapPlan is behind the three phase ports' build
// tags (port_rest, port_seed and port_pipeline together).
func runBootstrap(_ context.Context, _ config.BootstrapConfig, _, stderr io.Writer) int {
	fmt.Fprintln(stderr, "bootstrap: "+notPorted)
	return 2
}
