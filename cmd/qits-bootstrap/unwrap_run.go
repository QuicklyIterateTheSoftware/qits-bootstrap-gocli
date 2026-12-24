//go:build port_rest

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/phases"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/ui"
)

// runUnwrap is UnwrapCommand.call's payload half: the run log, Boot, the unwrap's phases on the
// engine, and the closing note about the volumes that stay. The refusal of both sweeps and the
// host half are the command's, before this.
func runUnwrap(ctx context.Context, effective config.BootstrapConfig, withVolumes, withDataVolumes, dryRun bool,
	stdout, stderr io.Writer) int {
	log, err := proc.OpenRunLog(effective.LogFile)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	defer log.Close()
	var section strings.Builder
	section.WriteString("unwrap")
	if withVolumes {
		section.WriteString(" --with-volumes")
	}
	if withDataVolumes {
		section.WriteString(" --with-data-volumes")
	}
	if dryRun {
		section.WriteString(" --dry-run")
	}
	log.Section(section.String())
	boot := phases.NewBoot(effective, log)
	display, err := ui.Create(effective, stdout, os.Getenv)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	result := func() engine.RunResult {
		defer display.Close()
		return engine.NewPhaseEngine(display).Run(ctx, phases.UnwrapPlan(boot, withVolumes, withDataVolumes, dryRun))
	}()
	if withDataVolumes {
		fmt.Fprintln(stdout)
		fmt.Fprintln(stdout, "the qits-*-config volumes are still there — they hold the push "+
			"token, the client secrets and the pullers' docker credentials")
	} else if !withVolumes {
		fmt.Fprintln(stdout)
		fmt.Fprintln(stdout, "the qits-* volumes are still there — unwrap "+
			"--with-data-volumes resets the databases, --with-volumes removes "+
			"every one of them")
	}
	return result.ExitCode
}
