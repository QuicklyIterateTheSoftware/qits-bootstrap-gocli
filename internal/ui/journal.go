package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
)

// JournalUi writes the real browser state where the durable supervisor can read it: after every
// change, the whole snapshot, to a sibling file renamed over the journal so a reader never sees
// half of one.
type JournalUi struct {
	delegate *StateUi
	path     string
	mu       sync.Mutex
	err      error
}

// NewJournalUi publishes an empty run to path at once, and fails when it cannot.
func NewJournalUi(tailLines int, logFile, path string) (*JournalUi, error) {
	j := &JournalUi{delegate: NewStateUi(tailLines, logFile), path: path}
	j.save()
	if err := j.Err(); err != nil {
		return nil, err
	}
	return j, nil
}

// State is the journalled state.
func (j *JournalUi) State() *BootState { return j.delegate.State() }

// Err is the last save that failed, or nil. A save that fails after the first is the Java
// IllegalStateException the composite swallowed: the boot goes on, and so does the journal's next
// attempt.
func (j *JournalUi) Err() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.err
}

func (j *JournalUi) Started(phases []engine.Phase)     { j.delegate.Started(phases); j.save() }
func (j *JournalUi) PlanChanged(phases []engine.Phase) { j.delegate.PlanChanged(phases); j.save() }
func (j *JournalUi) PhaseStarted(index int, phase engine.Phase) {
	j.delegate.PhaseStarted(index, phase)
	j.save()
}
func (j *JournalUi) Output(line string)   { j.delegate.Output(line); j.save() }
func (j *JournalUi) Status(status string) { j.delegate.Status(status); j.save() }
func (j *JournalUi) PhaseFinished(outcome engine.PhaseOutcome) {
	j.delegate.PhaseFinished(outcome)
	j.save()
}
func (j *JournalUi) Finished(result engine.RunResult) { j.delegate.Finished(result); j.save() }
func (j *JournalUi) Message(line string)              { j.delegate.Message(line); j.save() }
func (j *JournalUi) Event(line string)                { j.delegate.Event(line); j.save() }
func (j *JournalUi) Live() bool                       { return false }
func (j *JournalUi) Close()                           { j.save() }

func (j *JournalUi) save() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.err = nil
	abs, err := filepath.Abs(j.path)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(abs), 0o755)
	}
	temporary := j.path + ".new"
	if err == nil {
		err = os.WriteFile(temporary, []byte(j.delegate.State().SnapshotJSON()), 0o644)
	}
	if err == nil {
		// rename(2) is atomic on one filesystem, which a sibling always is.
		err = os.Rename(temporary, j.path)
	}
	if err != nil {
		j.err = fmt.Errorf("cannot publish bootstrap progress to %s: %w", j.path, err)
	}
}
