package ui

import (
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
)

// ProgressFileEnv names the durable progress journal the host half hands the payload.
const ProgressFileEnv = "QITS_PROGRESS_FILE"

// Create picks the display. A real terminal gets the live one; a pipe, a dumb TERM or QITS_TUI=0
// gets plain lines, which is what a CI job wants anyway.
//
// Whichever it is, the browser view is fed beside it unless QITS_WEB=0 — one run, shown in two
// places. getenv is os.Getenv outside a test. Java: UiFactory.create.
func Create(cfg config.BootstrapConfig, out io.Writer, getenv func(string) string) (Ui, error) {
	terminal := terminalUi(cfg, out)
	if progressFile := getenv(ProgressFileEnv); strings.TrimSpace(progressFile) != "" {
		journal, err := NewJournalUi(cfg.TailLines, cfg.LogFile, progressFile)
		if err != nil {
			return nil, err
		}
		return NewCompositeUi(terminal, journal), nil
	}
	if !cfg.Web {
		return terminal, nil
	}
	// Said before the live display takes the screen, so it stays in the scrollback above it.
	fmt.Fprintf(out, "browser view: http://%s:%d\n", browserHost(cfg.WebHost), cfg.WebPort)
	// TODO(qits-4295): the browser view. Java: `new CompositeUi(terminal, new WebUi(config))` —
	// WebUi is the HTTP server over a StateUi's BootState (the state is already published by
	// NewStateUi, so the server only has to serve PublishedState()). Until it is ported, the state
	// is kept and nobody serves it.
	return NewCompositeUi(terminal, NewStateUi(cfg.TailLines, cfg.LogFile)), nil
}

// browserHost: 0.0.0.0 is what the server binds, not an address to type into a browser.
func browserHost(host string) string {
	if strings.TrimSpace(host) == "" || host == "0.0.0.0" {
		return "127.0.0.1"
	}
	return host
}

func terminalUi(cfg config.BootstrapConfig, out io.Writer) Ui {
	if !cfg.Tui || !IsTerminal() {
		return NewPlainUi(out)
	}
	// TODO(qits-4295): the live display. Java: a JLine terminal on the `exec` provider, PlainUi
	// when it is smaller than 40x12, and otherwise `new TuiUi(terminal, config.tailLines(),
	// config.logFile())`; a terminal that cannot be had says "no interactive terminal (<reason>)
	// — plain output" once and carries on in plain lines.
	return NewPlainUi(out)
}

// IsTerminal is public because the host half asks the same question before it decides whether to
// give the payload a -it. One test, so the launcher and the display cannot disagree about whether
// there is a terminal. Java's System.console().isTerminal() is a terminal on both stdin and
// stdout.
func IsTerminal() bool {
	if os.Getenv("TERM") == "dumb" {
		return false
	}
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
}
