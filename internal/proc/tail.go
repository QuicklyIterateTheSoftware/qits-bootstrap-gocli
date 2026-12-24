package proc

import "sync"

// TailBuffer is the last N lines, and nothing older. A cold native build prints tens of thousands
// of lines; the screen shows a page of them and the log file keeps the rest, so memory here is
// bounded by construction. Safe for concurrent use.
type TailBuffer struct {
	mu      sync.Mutex
	max     int
	lines   []string
	dropped int64
}

// NewTailBuffer keeps the last max lines. A tail keeps at least one line: max < 1 is a
// programming error and panics, as the Java constructor threw.
func NewTailBuffer(max int) *TailBuffer {
	if max < 1 {
		panic("a tail keeps at least one line")
	}
	return &TailBuffer{max: max}
}

// Add keeps line, and drops the oldest past the bound.
func (t *TailBuffer) Add(line string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lines = append(t.lines, line)
	if over := len(t.lines) - t.max; over > 0 {
		t.dropped += int64(over)
		// Copy down rather than reslice, so the backing array does not grow without bound.
		t.lines = append(t.lines[:0], t.lines[over:]...)
	}
}

// Last is the last n lines, oldest first.
func (t *TailBuffer) Last(n int) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	skip := max(0, len(t.lines)-n)
	return append([]string{}, t.lines[skip:]...)
}

// All is every line it holds, oldest first.
func (t *TailBuffer) All() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string{}, t.lines...)
}

// Size is how many lines it holds.
func (t *TailBuffer) Size() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.lines)
}

// Dropped is how many lines fell off the front.
func (t *TailBuffer) Dropped() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.dropped
}

// Clear forgets everything, the count of dropped lines included.
func (t *TailBuffer) Clear() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lines = nil
	t.dropped = 0
}
