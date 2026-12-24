package proc

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// RunLog is the full log. The screen keeps a page of output; this keeps all of it, which is what
// makes the rolling tail safe to be a tail. Safe for concurrent use.
type RunLog struct {
	mu     sync.Mutex
	path   string
	file   *os.File
	writer *bufio.Writer
	closed bool
	now    func() time.Time
}

// OpenRunLog opens path for appending, creating it and its directory.
func OpenRunLog(path string) (*RunLog, error) {
	if abs, err := filepath.Abs(path); err == nil {
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return nil, fmt.Errorf("cannot open the log file %s: %w", path, err)
		}
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("cannot open the log file %s: %w", path, err)
	}
	return &RunLog{path: path, file: file, writer: bufio.NewWriter(file), now: time.Now}, nil
}

// Path is the file, as it was given.
func (l *RunLog) Path() string { return l.path }

// Line writes one stamped line.
func (l *RunLog) Line(line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.write(l.stamp() + " " + line)
}

// Section is a section marker, so the log reads as the phases the screen showed.
func (l *RunLog) Section(title string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.write("")
	l.write("=== " + l.stamp() + " " + title + " ===")
}

func (l *RunLog) stamp() string { return l.now().Format("15:04:05.000") }

func (l *RunLog) write(text string) {
	// The shutdown hooks still run commands after the log is closed. Dropping their lines is
	// better than a failure that kills the cleanup they exist for. A write that fails is dropped
	// the same way: the log is not worth failing a boot over.
	if l.closed {
		return
	}
	_, _ = l.writer.WriteString(text + "\n")
	_ = l.writer.Flush()
}

// Close closes the log; later lines are dropped.
func (l *RunLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true
	_ = l.writer.Flush()
	// Closing the log is not worth failing a boot over.
	_ = l.file.Close()
	return nil
}
