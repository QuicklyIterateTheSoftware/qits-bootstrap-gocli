// Package ui is where a run shows itself: the Ui interface (declared in engine, which calls it),
// the PlainUi fallback, the CompositeUi that feeds several displays at once, the BootState the
// browser view and the durable progress journal are built on, the JournalUi that writes it, and
// the UiFactory that picks them.
//
// Java: eu.wohlben.qits.cli.bootstrap.ui. Not here yet (a later step of qits-4295): TuiUi, the
// live two-region display; WebUi, the browser view's server side; EventFeed, the poll of the
// platform's own events. factory.go marks where the first two plug in.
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
