//go:build !port_rest

package main

import (
	"context"
	"fmt"
	"io"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
)

// runUnwrap is the payload half while UnwrapPhases is behind its build tag (port_rest).
func runUnwrap(_ context.Context, _ config.BootstrapConfig, _, _, _ bool, _, stderr io.Writer) int {
	fmt.Fprintln(stderr, "unwrap: "+notPorted)
	return 2
}
