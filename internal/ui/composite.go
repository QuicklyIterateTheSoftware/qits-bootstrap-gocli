package ui

import "qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"

// CompositeUi is one run, shown in more than one place: the terminal and the browser get every
// event.
//
// The terminal display is the primary one — it decides what Live answers, and a failure in it is
// a real failure. The extra ones are watchers: if one panics, the boot carries on without it,
// because no boot should end because a browser view broke.
type CompositeUi struct {
	primary Ui
	extras  []Ui
}

// NewCompositeUi feeds primary and every extra.
func NewCompositeUi(primary Ui, extras ...Ui) *CompositeUi {
	return &CompositeUi{primary: primary, extras: append([]Ui(nil), extras...)}
}

func (c *CompositeUi) each(call func(Ui)) {
	call(c.primary)
	for _, extra := range c.extras {
		watch(extra, call)
	}
}

// watch calls one watcher. A watcher that fails is not a reason to stop the boot.
func watch(extra Ui, call func(Ui)) {
	defer func() { _ = recover() }()
	call(extra)
}

func (c *CompositeUi) Started(phases []engine.Phase) { c.each(func(u Ui) { u.Started(phases) }) }
func (c *CompositeUi) PlanChanged(phases []engine.Phase) {
	c.each(func(u Ui) { u.PlanChanged(phases) })
}
func (c *CompositeUi) PhaseStarted(index int, phase engine.Phase) {
	c.each(func(u Ui) { u.PhaseStarted(index, phase) })
}
func (c *CompositeUi) Output(line string)   { c.each(func(u Ui) { u.Output(line) }) }
func (c *CompositeUi) Status(status string) { c.each(func(u Ui) { u.Status(status) }) }
func (c *CompositeUi) PhaseFinished(outcome engine.PhaseOutcome) {
	c.each(func(u Ui) { u.PhaseFinished(outcome) })
}
func (c *CompositeUi) Message(line string)              { c.each(func(u Ui) { u.Message(line) }) }
func (c *CompositeUi) Event(line string)                { c.each(func(u Ui) { u.Event(line) }) }
func (c *CompositeUi) Finished(result engine.RunResult) { c.each(func(u Ui) { u.Finished(result) }) }

// Live is the terminal's answer: it is the one that takes the screen and has to give it back.
func (c *CompositeUi) Live() bool { return c.primary.Live() }

// Close closes every watcher, then the terminal. Closing a watcher must not stop the terminal
// being handed back.
func (c *CompositeUi) Close() {
	for _, extra := range c.extras {
		watch(extra, func(u Ui) { u.Close() })
	}
	c.primary.Close()
}
