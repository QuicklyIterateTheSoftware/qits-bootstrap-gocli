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
//
// THE BROWSER VIEW'S PORT IS BOUND HERE, FIRST, BEFORE THE BOOT STARTS AND BEFORE THE LIVE
// DISPLAY TAKES THE SCREEN, so a port in use ends the run with the error this returns rather than
// four hours in. The Java CLI's Quarkus bound it at process start whenever QITS_WEB_BIND said so
// (quarkus.http.host-enabled=${qits.web-bind:false}) — and only then: the same binary runs on the
// host and in the payload container, and only the second may hold the port. It is bound on
// QITS_WEB_BIND alone, as Quarkus did; the launcher derives that from QITS_WEB. The server serves
// the PUBLISHED state, and closes after the display returned here has closed.
func Create(cfg config.BootstrapConfig, out io.Writer, getenv func(string) string) (Ui, error) {
	if !cfg.WebBind {
		return create(cfg, out, getenv)
	}
	server, err := ServeWeb(cfg.WebHost, cfg.WebPort)
	if err != nil {
		return nil, err
	}
	display, err := create(cfg, out, getenv)
	if err != nil {
		_ = server.Close()
		return nil, err
	}
	return servedUi{Ui: display, server: server}, nil
}

func create(cfg config.BootstrapConfig, out io.Writer, getenv func(string) string) (Ui, error) {
	terminal := terminalUi(cfg, out)
	if progressFile := getenv(ProgressFileEnv); strings.TrimSpace(progressFile) != "" {
		journal, err := NewJournalUi(cfg.TailLines, cfg.LogFile, progressFile)
		if err != nil {
			terminal.Close()
			return nil, err
		}
		return NewCompositeUi(terminal, journal), nil
	}
	if !cfg.Web {
		return terminal, nil
	}
	// Said before the live display takes the screen, so it stays in the scrollback above it.
	fmt.Fprintf(out, "browser view: http://%s:%d\n", browserHost(cfg.WebHost), cfg.WebPort)
	// The state half of WebUi: it publishes its BootState, which is what the server serves.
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
	// The Java CLI pinned JLine to its exec provider and built a system terminal; here the
	// terminal is this process's stdout, sized by x/term and drawn with plain ANSI escapes.
	fd := int(os.Stdout.Fd())
	width, height, err := term.GetSize(fd)
	if err != nil {
		// No terminal to be had. Say so once and carry on in plain lines.
		fmt.Fprintf(out, "no interactive terminal (%s) — plain output\n", err.Error())
		return NewPlainUi(out)
	}
	if height < 12 || width < 40 {
		return NewPlainUi(out)
	}
	return NewTuiUi(StdoutTerminal(), cfg.TailLines, cfg.LogFile)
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
