package ui

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
)

// EventFeedTest: turning the platform's event log into one line each, and following it without
// reading a row twice. The HTTP is not here — a real bootstrap is what proves that.

func event(json string) api.Node { return api.Parse(json) }

// envelope is an event as the API answers it: the payload is canonical JSON inside a string.
func envelope(head, payload string) string {
	return "{" + head + `,"payload":` + api.Quote(payload) + "}"
}

func TestOneEventIsOneLine(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("no zone database: ", err)
	}
	for _, c := range []struct {
		name  string
		event string
		zone  *time.Location
		want  string
	}{
		{"a release is its package and its version", envelope(
			`"id":"e1","name":"SoftwareRelease","occurredAt":"2026-08-10T14:22:07Z"`,
			`{"packageName":"@qits/ui-components","repository":"qits-ui","version":"1.4.2"}`),
			time.UTC, "14:22:07 SoftwareRelease @qits/ui-components 1.4.2"},
		// A repository that publishes three artifacts must not print the same line three times.
		{"the package name wins over the repository", envelope(
			`"name":"SoftwareRelease","occurredAt":"2026-08-10T14:22:07Z"`,
			`{"packageName":"qits/qits-stt","repository":"qits-stt"}`),
			time.UTC, "14:22:07 SoftwareRelease qits/qits-stt"},
		// The row id can be a UUID minted per platform; the name is what a person recognises.
		{"the repository name wins over the repository id", envelope(
			`"name":"SCMRelease","occurredAt":"2026-08-10T09:05:00Z"`,
			`{"repository":"3f2b-uuid","repositoryName":"qits-projects","version":"2026.810.090500"}`),
			time.UTC, "09:05:00 SCMRelease qits-projects 2026.810.090500"},
		{"a build is its repository with no version to show", envelope(
			`"name":"BuildSuccessful","occurredAt":"2026-08-10T14:20:00Z"`,
			`{"repoId":"qits-stt","branch":"main"}`),
			time.UTC, "14:20:00 BuildSuccessful qits-stt"},
		// What qits-release sends (its internal/events), with and without the ids beside the names.
		{"a release request is its qualified id, which names the repository too", envelope(
			`"name":"ReleaseRequestChanged","occurredAt":"2026-08-10T14:20:00Z"`,
			`{"projectSlug":"qits","repoId":"3f2b-uuid","repoName":"qits-stt","releaseRequestQualifiedId":"qstt-rr-7"}`),
			time.UTC, "14:20:00 ReleaseRequestChanged qstt-rr-7"},
		{"a release is its repository and version, not its request", envelope(
			`"name":"SCMRelease","occurredAt":"2026-08-10T09:05:00Z"`,
			`{"repositoryName":"qits-stt","version":"2026.810.090500","releaseRequestQualifiedId":"qstt-rr-7"}`),
			time.UTC, "09:05:00 SCMRelease qits-stt 2026.810.090500"},
		{"a moved source has no request of its own", envelope(
			`"name":"ReleaseRequestSourceMoved","occurredAt":"2026-08-10T14:20:00Z"`,
			`{"repoId":"3f2b-uuid","repoName":"qits-stt","fromQualifiedId":"qstt-rr-7","toQualifiedId":"qstt-rr-8"}`),
			time.UTC, "14:20:00 ReleaseRequestSourceMoved qits-stt"},
		{"a branch's delivery is its repository", envelope(
			`"name":"BranchDeliveryChanged","occurredAt":"2026-08-10T14:20:00Z"`,
			`{"repository":"qits-stt","branch":"ticket/qits-1","qualifiedId":"qstt-rr-7","step":"JOINED"}`),
			time.UTC, "14:20:00 BranchDeliveryChanged qits-stt"},
		{"a push is its repository's name, not its id", envelope(
			`"name":"SCMPublishCommit","occurredAt":"2026-08-10T14:20:00Z"`, `{"repoId":"3f2b-uuid","repoName":"qits-stt"}`),
			time.UTC, "14:20:00 SCMPublishCommit qits-stt"},
		{"a target is its name", envelope(
			`"name":"TargetChanged","occurredAt":"2026-08-10T14:20:00Z"`, `{"targetId":"9c1d-uuid","targetName":"runner"}`),
			time.UTC, "14:20:00 TargetChanged runner"},
		{"an event with nothing to name falls back to its description",
			`{"name":"Reconciled","occurredAt":"2026-08-10T14:20:00Z","payload":"{}",` +
				`"description":"the deployer adopted three containers"}`,
			time.UTC, "14:20:00 Reconciled — the deployer adopted three containers"},
		// The payload is opaque to the service that stores it, so anything at all can arrive in it.
		{"a payload that is not JSON costs the line nothing but its subject", envelope(
			`"name":"Odd","occurredAt":"2026-08-10T14:20:00Z"`, "not json at all"),
			time.UTC, "14:20:00 Odd"},
		{"an envelope with no name and no time still makes a line", "{}", time.UTC, "--:--:-- event"},
		{"the clock is the watcher's own", `{"name":"N","occurredAt":"2026-08-10T14:22:07Z"}`,
			berlin, "16:22:07 N"},
	} {
		if got := EventLine(event(c.event), c.zone); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestALongDescriptionIsCutToOneLine(t *testing.T) {
	line := EventLine(event(`{"name":"N","occurredAt":"2026-08-10T00:00:00Z","description":"`+
		strings.Repeat("x", 300)+`"}`), time.UTC)
	if utf8.RuneCountInString(line) != utf8.RuneCountInString("00:00:00 N — ")+100 || !strings.HasSuffix(line, "…") {
		t.Errorf("%q", line)
	}
}

// --- following the log, poll by poll ----------------------------------------------------------

// fakeEvents answers a scripted page; an empty script is a read that did not answer.
type fakeEvents struct {
	answers []string
	asked   []string
}

func (f *fakeEvents) Page(_ context.Context, cursor string, ascending bool, _ int) (api.Node, bool) {
	order := "desc/"
	if ascending {
		order = "asc/"
	}
	if cursor == "" {
		cursor = "null"
	}
	f.asked = append(f.asked, order+cursor)
	if len(f.answers) == 0 {
		return api.Missing, false
	}
	body := f.answers[0]
	f.answers = f.answers[1:]
	return api.Parse(body), true
}

// eventRecorder remembers only the event channel.
type eventRecorder struct {
	Defaults
	mu    sync.Mutex
	lines []string
	panic bool
}

func (*eventRecorder) Started([]engine.Phase)            {}
func (*eventRecorder) PhaseStarted(int, engine.Phase)    {}
func (*eventRecorder) Output(string)                     {}
func (*eventRecorder) Status(string)                     {}
func (*eventRecorder) PhaseFinished(engine.PhaseOutcome) {}
func (*eventRecorder) Message(string)                    {}
func (*eventRecorder) Finished(engine.RunResult)         {}
func (*eventRecorder) Close()                            {}

func (r *eventRecorder) Event(line string) {
	r.mu.Lock()
	r.lines = append(r.lines, line)
	r.mu.Unlock()
	if r.panic {
		panic("the browser view broke")
	}
}

func page(events ...string) string { return `{"events":[` + strings.Join(events, ",") + `]}` }

func feedOf(api *fakeEvents, ui Ui) *EventFeed { return newEventFeed(api, ui, time.Second, time.UTC) }

func same(t *testing.T, what string, got, want []string) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %q, want %q", what, got, want)
	}
}

func polls(feed *EventFeed, n int) {
	for i := 0; i < n; i++ {
		feed.poll(context.Background())
	}
}

func TestFollowingTheLog(t *testing.T) {
	for _, c := range []struct {
		name string
		// script is the pages in order; "" is a read that did not answer.
		script []string
		polls  int
		panics bool
		lines  []string
		asked  []string
	}{
		{name: "the first contact takes the head and shows no history",
			script: []string{page(`{"id":"old","name":"Ancient","occurredAt":"2026-01-01T00:00:00Z"}`)},
			polls:  1, lines: nil, asked: []string{"desc/null"}},
		// Each ascending read resumes after the last row of the one before it.
		{name: "what arrives after the head is shown once",
			script: []string{page(`{"id":"head","occurredAt":"2026-08-10T10:00:00Z"}`),
				page(`{"id":"a","name":"One","occurredAt":"2026-08-10T10:00:05Z"}`),
				page(`{"id":"b","name":"Two","occurredAt":"2026-08-10T10:00:09Z"}`)},
			polls: 3, lines: []string{"10:00:05 One", "10:00:09 Two"},
			asked: []string{"desc/null", "asc/2026-08-10T10:00:00Z,head", "asc/2026-08-10T10:00:05Z,a"}},
		// nextCursor is null on the last page, and a caught-up feed reads only last pages. The
		// watermark has to come from the page's own rows or the follow restarts on every poll.
		{name: "a page that says it is the last still advances the watermark",
			script: []string{page(`{"id":"head","occurredAt":"2026-08-10T10:00:00Z"}`),
				`{"events":[{"id":"a","name":"One","occurredAt":"2026-08-10T10:00:05Z"}],"nextCursor":null}`,
				page()},
			polls: 3, lines: []string{"10:00:05 One"},
			asked: []string{"desc/null", "asc/2026-08-10T10:00:00Z,head", "asc/2026-08-10T10:00:05Z,a"}},
		// A row with nothing to resume from leaves the watermark — and must not be shown again.
		{name: "a row that cannot advance the watermark is not shown twice",
			script: []string{page(`{"id":"head","occurredAt":"2026-08-10T10:00:00Z"}`),
				page(`{"id":"a","name":"One"}`), page(`{"id":"a","name":"One"}`)},
			polls: 3, lines: []string{"--:--:-- One"},
			asked: []string{"desc/null", "asc/2026-08-10T10:00:00Z,head", "asc/2026-08-10T10:00:00Z,head"}},
		// An empty log is not a missing head: reading forward from nothing is the same feed.
		{name: "an empty log is followed from its beginning",
			script: []string{page(), page(`{"id":"a","name":"First","occurredAt":"2026-08-10T10:00:01Z"}`)},
			polls:  2, lines: []string{"10:00:01 First"}, asked: []string{"desc/null", "asc/null"}},
		// The courtesy rule: a display that breaks costs its line and nothing else.
		{name: "a display that panics does not stop the feed", panics: true,
			script: []string{page(`{"id":"head","occurredAt":"2026-08-10T10:00:00Z"}`),
				page(`{"id":"a","name":"One","occurredAt":"2026-08-10T10:00:01Z"}`,
					`{"id":"b","name":"Two","occurredAt":"2026-08-10T10:00:02Z"}`)},
			polls: 2, lines: []string{"10:00:01 One", "10:00:02 Two"},
			asked: []string{"desc/null", "asc/2026-08-10T10:00:00Z,head"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			events := &fakeEvents{answers: c.script}
			ui := &eventRecorder{panic: c.panics}
			polls(feedOf(events, ui), c.polls)
			same(t, "lines", ui.lines, c.lines)
			same(t, "asked", events.asked, c.asked)
		})
	}
}

// Most of a bootstrap has no bus to read. The feed keeps asking and says nothing.
func TestAServiceThatDoesNotAnswerIsSilentAndKeepsTrying(t *testing.T) {
	events := &fakeEvents{}
	ui := &eventRecorder{}
	feed := feedOf(events, ui)
	polls(feed, 2)
	events.answers = append(events.answers, page(`{"id":"head","occurredAt":"2026-08-10T10:00:00Z"}`))
	polls(feed, 1)
	events.answers = append(events.answers, page(`{"id":"a","name":"Up","occurredAt":"2026-08-10T10:00:01Z"}`))
	polls(feed, 1)

	same(t, "lines", ui.lines, []string{"10:00:01 Up"})
	same(t, "asked", events.asked, []string{"desc/null", "desc/null", "desc/null", "asc/2026-08-10T10:00:00Z,head"})
}

// The pacts read a page's cursor through this (Java: EventFeedReads.lastCursor).
func TestTheCursorIsThePagesLastResumableRow(t *testing.T) {
	got := LastEventCursor(api.Parse(page(`{"id":"a","occurredAt":"t1"}`, `{"id":"b"}`)), "")
	if got != "t1,a" {
		t.Errorf("%q", got)
	}
	if got := LastEventCursor(api.Parse(`{}`), "kept"); got != "kept" {
		t.Errorf("%q", got)
	}
}

// The feed polls on its own goroutine, and a disabled one does nothing at all.
func TestTheFeedFollowsOnItsOwnGoroutineUntilClosed(t *testing.T) {
	events := &lockedEvents{fake: fakeEvents{answers: []string{page(`{"id":"head","occurredAt":"2026-08-10T10:00:00Z"}`),
		page(`{"id":"a","name":"One","occurredAt":"2026-08-10T10:00:01Z"}`)}}}
	ui := &eventRecorder{}
	feed := startEventFeed(context.Background(), true, events, ui, 10*time.Millisecond)
	deadline := time.Now().Add(5 * time.Second)
	for {
		ui.mu.Lock()
		n := len(ui.lines)
		ui.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the feed never showed the row")
		}
		time.Sleep(5 * time.Millisecond)
	}
	feed.Close()
	feed.Close()

	off := &lockedEvents{}
	startEventFeed(context.Background(), false, off, ui, time.Millisecond).Close()
	time.Sleep(20 * time.Millisecond)
	if len(off.fake.asked) != 0 {
		t.Errorf("a disabled feed asked %q", off.fake.asked)
	}
}

type lockedEvents struct {
	mu   sync.Mutex
	fake fakeEvents
}

func (l *lockedEvents) Page(ctx context.Context, cursor string, ascending bool, limit int) (api.Node, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.fake.Page(ctx, cursor, ascending, limit)
}

// *api.EventsAPI is what the run hands the feed.
var _ EventPages = (*api.EventsAPI)(nil)
