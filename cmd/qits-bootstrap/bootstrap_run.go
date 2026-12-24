//go:build port_rest && port_seed && port_pipeline

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/host"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/phases"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/ui"
)

// runBootstrap is BootstrapCommand.call's payload half: the full boot. The refusals of what leaves
// the machine and the host half are the command's, before this.
//
// Cost, honestly: every seed image and every pipeline run is a cold GraalVM native build. A first
// run is measured in hours. What this program adds over the shell script it replaces is that you
// can see which one of them is running, and what it is doing right now.
func runBootstrap(ctx context.Context, effective config.BootstrapConfig, stdout, stderr io.Writer) int {
	if err := host.AdoptDockerLogin(os.Getenv("HOME")); err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	log, err := proc.OpenRunLog(effective.LogFile)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	defer log.Close()
	log.Section("bootstrap")
	// Boot builds the bootstrap ingress's lifecycle with everything else (Boot.Ingress): the
	// phases bootstrap-ingress-prepare and bootstrap-ingress start it, and the edge's seed deploy
	// retires it.
	boot := phases.NewBoot(effective, log)
	plan, err := phases.BootstrapPlan(boot)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	display, err := ui.Create(effective, stdout, os.Getenv)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	// Ctrl-C in the middle of a four-hour build must still hand the terminal back: a signal
	// cancels ctx (main's signal.NotifyContext), the engine returns, and the deferred Close below
	// runs — the Java shutdown hook's job.
	result := func() engine.RunResult {
		defer display.Close()
		// Started with the boot rather than by a phase: the platform's events run across the
		// whole run, and for the first phases there is no service to read them from yet.
		// With the bootstrap's own token once it has one: the deployed qits-events refuses a
		// bare read. A token that cannot be made reads bare, and the feed says it stopped.
		feed := ui.StartEventFeed(ctx, effective, display, func() string {
			authorization, err := boot.StoreReadAuthorization(ctx)
			if err != nil {
				return ""
			}
			return authorization
		})
		// The bootstrap edge is deliberately NOT stopped here. It owns the public door while a
		// worker is retried, and only the successful platform-edge cutover takes it down. Its
		// expiry is the recovery path for an abandoned machine.
		defer feed.Close()
		// THROUGH THE BOOT, so the publishing identity goes back even when the run did not
		// finish: a publish that FAILED ends the run before the phase that hands it back, and
		// that is exactly when a credential would otherwise be left standing at the idp. See
		// Boot.RunPhases.
		return boot.RunPhases(ctx, engine.NewPhaseEngine(display), plan)
	}()
	if display.Live() {
		for _, line := range boot.State.Summary {
			fmt.Fprintln(stdout, line)
		}
	}
	fmt.Fprintln(stdout)
	path, err := filepath.Abs(log.Path())
	if err != nil {
		path = log.Path()
	}
	fmt.Fprintln(stdout, "full log: "+path)
	return result.ExitCode
}
