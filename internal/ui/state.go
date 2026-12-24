package ui

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// eventRing is how many changes are kept for a connection that is between polls.
const eventRing = 512

// eventLines is the right column's lines. Its own ring, because it is not cleared with the step's
// tail.
const eventLines = 500

var (
	// published is the state of the run in this process, for the HTTP layer to find.
	published atomic.Pointer[BootState]
	// readers is how many browsers are reading the stream right now.
	readers atomic.Int64
)

// StateEvent is one change, ready to send. Java: BootState.Event.
type StateEvent struct {
	Seq  int64
	Type string
	JSON string
}

// BootState is what the run looks like right now, in a form a browser can read: the phase list,
// the current wait, and the running step's tail.
//
// The engine writes to it from its own goroutine and the HTTP server reads from its own, so every
// method takes the lock and everything handed out is a copy.
//
// Beside the state it keeps a short ring of what just changed. A browser that connects gets one
// snapshot and then only the changes, and a browser that falls behind the ring gets a new
// snapshot rather than a hole.
type BootState struct {
	mu        sync.Mutex
	tail      *proc.TailBuffer
	eventTail *proc.TailBuffer
	events    []StateEvent
	phases    []engine.Phase
	states    []engine.PhaseState
	took      []int64
	notes     []string

	seq                int64
	startedAt          int64
	currentStartedAt   int64
	currentIndex       int
	status             string
	summary            string
	exitCode           *int
	logPath            string
	externalSnapshot   string
	externalSnapshotAt int64
	now                func() int64
}

// NewBootState keeps tailLines of the running step's output, and never fewer than 50.
func NewBootState(tailLines int) *BootState {
	s := &BootState{
		tail:         proc.NewTailBuffer(max(50, tailLines)),
		eventTail:    proc.NewTailBuffer(eventLines),
		currentIndex: -1,
		now:          func() int64 { return time.Now().UnixMilli() },
	}
	s.startedAt = s.now()
	return s
}

// PublishedState is the state the HTTP layer serves. There is one run per process, so this is the
// run — and before it starts, an empty one, so a browser opened early sees a page rather than an
// error.
func PublishedState() *BootState {
	for {
		if s := published.Load(); s != nil {
			return s
		}
		published.CompareAndSwap(nil, NewBootState(2000))
	}
}

// Publish makes this the state the HTTP layer serves.
func Publish(state *BootState) { published.Store(state) }

// ReaderJoined and ReaderLeft count the browsers reading the stream.
func ReaderJoined() { readers.Add(1) }
func ReaderLeft()   { readers.Add(-1) }

// Watched is whether anyone is watching — the one thing the closing display asks.
func Watched() bool { return readers.Load() > 0 }

// LogPath names the run log on the page.
func (s *BootState) LogPath(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logPath = path
}

// Started is the whole plan, pending.
func (s *BootState) Started(plan []engine.Phase) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.externalSnapshot = ""
	s.phases, s.states, s.took, s.notes = nil, nil, nil, nil
	for _, phase := range plan {
		s.appendPending(phase)
	}
	s.startedAt = s.now()
	s.currentIndex = -1
	s.status = ""
	s.summary = ""
	s.exitCode = nil
	// The whole plan changed, so the cheapest correct change is the whole state.
	s.emit("snapshot", s.snapshotLocked())
}

func (s *BootState) appendPending(phase engine.Phase) {
	s.phases = append(s.phases, phase)
	s.states = append(s.states, engine.Pending)
	s.took = append(s.took, 0)
	s.notes = append(s.notes, "")
}

// PlanChanged says the plan grew mid-run. Every phase up to the running one keeps its state, time
// and note — follow-ups are only ever inserted after the phase that asked — and the rest is the
// new plan, pending. Unlike Started the run's clock and summary are left alone.
func (s *BootState) PlanChanged(plan []engine.Phase) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := min(max(s.currentIndex+1, 0), len(s.phases))
	s.phases, s.states, s.took, s.notes = s.phases[:kept], s.states[:kept], s.took[:kept], s.notes[:kept]
	for i := kept; i < len(plan); i++ {
		s.appendPending(plan[i])
	}
	s.emit("snapshot", s.snapshotLocked())
}

func (s *BootState) PhaseStarted(index int, phase engine.Phase) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.grow(index, phase)
	s.states[index] = engine.Running
	s.currentIndex = index
	s.currentStartedAt = s.now()
	s.status = ""
	// The tail belongs to the step that is running, the way the terminal display's does.
	s.tail.Clear()
	s.emit("snapshot", s.snapshotLocked())
}

func (s *BootState) Output(line string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	safe := Redact(line)
	s.tail.Add(safe)
	s.emit("line", jsonObject("text", safe))
}

// Event is one line of what the platform announced. The frame is named ev rather than event
// because in the browser every frame is an event, and a stream whose event type is "event" reads
// as a mistake.
func (s *BootState) Event(line string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	safe := Redact(line)
	s.eventTail.Add(safe)
	s.emit("ev", jsonObject("text", safe))
}

func (s *BootState) Status(status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status = Redact(status)
	s.emit("status", jsonObject("text", s.status))
}

func (s *BootState) PhaseFinished(outcome engine.PhaseOutcome) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := outcome.Index
	s.grow(index, outcome.Phase)
	s.states[index] = outcome.State
	s.took[index] = outcome.Took.Milliseconds()
	s.notes[index] = stateNote(outcome)
	if s.currentIndex == index {
		s.currentIndex = -1
		s.status = ""
	}
	s.emit("phase", s.phaseJSON(index))
}

func (s *BootState) Finished(result engine.RunResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.summary = Summary(result)
	exit := result.ExitCode
	s.exitCode = &exit
	s.currentIndex = -1
	s.emit("done", "{\"summary\":"+jsonQuote(s.summary)+",\"exitCode\":"+strconv.Itoa(exit)+"}")
}

// SnapshotJSON is the whole state, which is what a new connection and /state.json both want.
func (s *BootState) SnapshotJSON() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

func (s *BootState) snapshotLocked() string {
	now := s.now()
	if s.externalSnapshot != "" {
		since := now - s.externalSnapshotAt
		current := replaceNumber(s.externalSnapshot, "now", now)
		if strings.Contains(s.externalSnapshot, "\"exitCode\":null") {
			current = addToNumber(current, "runElapsedMs", since)
			if !strings.Contains(s.externalSnapshot, "\"currentIndex\":-1") {
				current = addToNumber(current, "currentElapsedMs", since)
			}
		}
		return current
	}
	var b strings.Builder
	b.WriteString("{")
	fmt.Fprintf(&b, "\"seq\":%d", s.seq)
	fmt.Fprintf(&b, ",\"now\":%d", now)
	fmt.Fprintf(&b, ",\"total\":%d", len(s.phases))
	fmt.Fprintf(&b, ",\"currentIndex\":%d", s.currentIndex)
	// The run's identity, for the page: a tab left open from an EARLIER run keeps that run's HTML
	// and quietly reattaches its stream to the next one — measured as "the new layout was never
	// added". A snapshot naming a different boot makes the page reload itself.
	fmt.Fprintf(&b, ",\"bootId\":%d", s.startedAt)
	fmt.Fprintf(&b, ",\"runElapsedMs\":%d", now-s.startedAt)
	currentElapsed := int64(0)
	if s.currentIndex >= 0 {
		currentElapsed = now - s.currentStartedAt
	}
	fmt.Fprintf(&b, ",\"currentElapsedMs\":%d", currentElapsed)
	b.WriteString(",\"status\":" + jsonQuote(s.status))
	b.WriteString(",\"summary\":" + jsonQuote(s.summary))
	if s.exitCode == nil {
		b.WriteString(",\"exitCode\":null")
	} else {
		fmt.Fprintf(&b, ",\"exitCode\":%d", *s.exitCode)
	}
	b.WriteString(",\"log\":" + jsonQuote(s.logPath))
	b.WriteString(",\"phases\":[")
	for i := range s.phases {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(s.phaseJSON(i))
	}
	b.WriteString("],\"tail\":[")
	quotedLines(&b, s.tail.All())
	b.WriteString("],\"events\":[")
	quotedLines(&b, s.eventTail.All())
	b.WriteString("]}")
	return b.String()
}

// ReplaceSnapshot replaces this process' empty state with the worker's redacted durable snapshot.
func (s *BootState) ReplaceSnapshot(json string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(json) == "" || json == s.externalSnapshot {
		return
	}
	s.externalSnapshot = Redact(json)
	s.externalSnapshotAt = s.now()
	s.emit("snapshot", s.externalSnapshot)
}

var leadingDigits = regexp.MustCompile(`^\d*`)

func addToNumber(json, field string, amount int64) string {
	marker := "\"" + field + "\":"
	start := strings.Index(json, marker)
	if start < 0 {
		return json
	}
	start += len(marker)
	end := start + len(leadingDigits.FindString(json[start:]))
	n, err := strconv.ParseInt(json[start:end], 10, 64)
	if err != nil {
		return json
	}
	return json[:start] + strconv.FormatInt(n+amount, 10) + json[end:]
}

func replaceNumber(json, field string, value int64) string {
	marker := "\"" + field + "\":"
	start := strings.Index(json, marker)
	if start < 0 {
		return json
	}
	start += len(marker)
	end := start + len(leadingDigits.FindString(json[start:]))
	return json[:start] + strconv.FormatInt(value, 10) + json[end:]
}

func quotedLines(b *strings.Builder, lines []string) {
	for i, line := range lines {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(jsonQuote(line))
	}
}

// Since is the changes after cursor, oldest first.
func (s *BootState) Since(cursor int64) []StateEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []StateEvent
	for _, event := range s.events {
		if event.Seq > cursor {
			out = append(out, event)
		}
	}
	return out
}

// HasEverythingAfter is whether everything after cursor is still in the ring. A false answer
// means the reader was away too long and needs a snapshot.
func (s *BootState) HasEverythingAfter(cursor int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.events) == 0 || s.events[0].Seq <= cursor+1
}

// Seq is the number of the latest change.
func (s *BootState) Seq() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seq
}

func (s *BootState) emit(kind, json string) {
	s.seq++
	s.events = append(s.events, StateEvent{Seq: s.seq, Type: kind, JSON: json})
	if over := len(s.events) - eventRing; over > 0 {
		s.events = append(s.events[:0], s.events[over:]...)
	}
}

func (s *BootState) phaseJSON(index int) string {
	phase := s.phases[index]
	took := s.took[index]
	if s.currentIndex == index {
		took = s.now() - s.currentStartedAt
	}
	return "{\"index\":" + strconv.Itoa(index) +
		",\"id\":" + jsonQuote(phase.ID) +
		",\"title\":" + jsonQuote(phase.Title) +
		",\"state\":" + jsonQuote(s.states[index].String()) +
		",\"tookMs\":" + strconv.FormatInt(took, 10) +
		",\"note\":" + jsonQuote(s.notes[index]) +
		"}"
}

// grow lets a phase be reported without the plan ever being announced — a test, or a mode that
// runs one step. Growing the lists keeps that from being an index error.
func (s *BootState) grow(index int, phase engine.Phase) {
	for len(s.phases) <= index {
		s.appendPending(phase)
	}
	s.phases[index] = phase
}

func stateNote(outcome engine.PhaseOutcome) string {
	if outcome.State == engine.Failed && outcome.Error != nil {
		return outcome.Error.Error()
	}
	return outcome.Note
}

// jsonObject is a JSON object from alternating key and value strings, every value quoted. Java:
// api.Json.object (without its verbatim marker, which nothing here uses).
func jsonObject(keysAndValues ...string) string {
	var b strings.Builder
	b.WriteString("{")
	for i := 0; i+1 < len(keysAndValues); i += 2 {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(jsonQuote(keysAndValues[i]) + ":" + jsonQuote(keysAndValues[i+1]))
	}
	b.WriteString("}")
	return b.String()
}

// jsonQuote is api.Json.quote: the five escapes, \u00XX for the other control characters, and
// every other character as it is.
func jsonQuote(value string) string {
	var b strings.Builder
	b.WriteString("\"")
	for _, c := range value {
		switch c {
		case '"':
			b.WriteString("\\\"")
		case '\\':
			b.WriteString("\\\\")
		case '\n':
			b.WriteString("\\n")
		case '\r':
			b.WriteString("\\r")
		case '\t':
			b.WriteString("\\t")
		default:
			if c < 0x20 {
				fmt.Fprintf(&b, "\\u%04x", c)
			} else {
				b.WriteRune(c)
			}
		}
	}
	b.WriteString("\"")
	return b.String()
}

var (
	redactNamed  = regexp.MustCompile(`(?i)\b(token|secret|password|authorization)\s*([=:])\s*([^\s,;]+)`)
	redactBearer = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/-]+=*`)
)

// Redact keeps credential-like values out of the externally reachable bootstrap progress view.
// Java: ProgressRedaction.redact.
func Redact(value string) string {
	if strings.TrimSpace(value) == "" {
		return value
	}
	return redactBearer.ReplaceAllString(redactNamed.ReplaceAllString(value, "${1}${2}***"), "${1} ***")
}

// StateUi is the Ui that keeps the run's state in a BootState and draws nothing itself, so a
// page can show the same phases, the same wait and the same tail as the terminal does. It is the
// body of the Java WebUi, without the server: the browser view (a later step of qits-4295) and
// JournalUi are both built on it. Constructing one publishes its state for the HTTP layer, as
// the Java WebUi did.
type StateUi struct {
	engine.UiDefaults
	state *BootState
}

// NewStateUi keeps the configured tail and names the configured log.
func NewStateUi(tailLines int, logFile string) *StateUi {
	state := NewBootState(tailLines)
	state.LogPath(logFile)
	Publish(state)
	return &StateUi{state: state}
}

// State is what this display keeps.
func (u *StateUi) State() *BootState { return u.state }

func (u *StateUi) Started(phases []engine.Phase)     { u.state.Started(phases) }
func (u *StateUi) PlanChanged(phases []engine.Phase) { u.state.PlanChanged(phases) }
func (u *StateUi) PhaseStarted(index int, phase engine.Phase) {
	u.state.PhaseStarted(index, phase)
}
func (u *StateUi) Output(line string)                        { u.state.Output(line) }
func (u *StateUi) Status(status string)                      { u.state.Status(status) }
func (u *StateUi) PhaseFinished(outcome engine.PhaseOutcome) { u.state.PhaseFinished(outcome) }
func (u *StateUi) Message(line string)                       { u.state.Output(line) }
func (u *StateUi) Event(line string)                         { u.state.Event(line) }
func (u *StateUi) Finished(result engine.RunResult)          { u.state.Finished(result) }

// drainTries and drainMillis are long enough for two of the stream's quarter-second passes, short
// enough not to be felt.
const (
	drainTries  = 6
	drainMillis = 100
)

// Close gives nothing back: this display owns no terminal. What it does do is wait a moment while
// a browser is connected, because the process exits straight after this and the server with it —
// and the last frames, the ones saying how the run ended, are still on their way out.
func (u *StateUi) Close() {
	for i := 0; i < drainTries && Watched(); i++ {
		time.Sleep(drainMillis * time.Millisecond)
	}
}
