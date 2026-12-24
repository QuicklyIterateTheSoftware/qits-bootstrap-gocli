// Package ui is where a run shows itself: the Ui interface (declared in engine, which calls it),
// the live TuiUi, the PlainUi fallback, the CompositeUi that feeds several displays at once, the
// BootState the browser view and the durable progress journal are built on, the StateUi (the
// Java WebUi) that keeps it and the server that serves it, the JournalUi that writes it, the
// EventFeed that follows the platform's own events beside the boot's output, and the UiFactory
// that picks them.
//
// Java: eu.wohlben.qits.cli.bootstrap.ui.
package ui

import (
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
)

// Ui is engine.Ui: the displays are fed, never asked. A new display implements it and is added
// to the CompositeUi in Create; the engine knows nothing about how many there are.
type Ui = engine.Ui

// Defaults is engine.UiDefaults, for a display to embed.
type Defaults = engine.UiDefaults

// Duration is "9s", "2m10s", "1h04m". Java: Format.duration.
func Duration(d time.Duration) string { return engine.FormatDuration(d) }

// Fit cuts a line to the width of the terminal so nothing wraps into the next region. Java:
// Format.fit.
func Fit(line string, width int) string { return engine.Fit(line, width) }
