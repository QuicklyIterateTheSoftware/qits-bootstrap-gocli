package ui

import (
	"context"
	"strings"
	"sync"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
)

// EventPages is the one read the feed makes of qits-events: a page of the log, and false when
// the read did not answer. cursor "" is "from the end this order starts at". *api.EventsAPI is
// one.
type EventPages interface {
	Page(ctx context.Context, cursor string, ascending bool, limit int) (api.Node, bool)
}

const (
	// feedInterval: often enough to feel live, rare enough to be free.
	feedInterval = 4 * time.Second

	// feedReadTimeout is a read's own deadline, well under the 30s the phases allow. Nothing waits
	// on this goroutine, but a poll still stuck on a half-open connection is a feed that has
	// stopped without saying so.
	feedReadTimeout = 10 * time.Second

	// feedPage is rows per poll. A busy release train makes tens; the whole log is a browser away.
	feedPage = 50

	// rememberedIDs is the ids kept to recognise a row already shown. Two pages' worth — see
	// poll.
	rememberedIDs = 128

	// maxDescription: prose is bounded here rather than at the display: one event is worth one
	// line.
	maxDescription = 100
)

// subjects are the payload fields that say WHICH thing an event is about: the names, most specific
// first, and last repoId, a technical id, for a service that sends no name beside it. repository is
// after the names because in some events of before it is an id too.
var subjects = []string{"packageName", "repositoryName", "releaseRequestQualifiedId", "repoName", "repository",
	"application", "targetName", "repoId"}

// EventFeed is the platform's events, followed for as long as the boot runs and fed to the
// displays.
//
// The left of the screen says what this program is doing; this is what the PLATFORM says it is
// doing, so an operator can see the cause and the effect at once: a push, then a ci run, then a
// release, then a deployment — announced by the services themselves rather than inferred from the
// phase that is waiting.
//
// IT FOLLOWS A SERVICE THE BOOT ITSELF DEPLOYS, AND REDEPLOYS. qits-events does not exist for the
// first phases, arrives with the seed, and goes away again when the platform deploys its own
// successor. So there is no connect step and no disconnect: every poll is a fresh request, and a
// read that does not answer is simply a poll with nothing in it. Coming and going is silent in
// both directions — an operator watching a bootstrap does not need to be told twice a run that
// the bus is mid-cutover.
//
// THE FEED STARTS AT THE HEAD. First contact asks for the newest row alone and keeps it as the
// watermark, so what shows up is what is happening now. A platform reseeded over a surviving
// database has months of history and none of it is this run's.
//
// NEVER FAILS OR SLOWS THE BOOT. Nothing here can fail: it runs on its own goroutine, every read
// is an answer rather than an error, and a display that panics costs one line.
type EventFeed struct {
	events   EventPages
	ui       Ui
	interval time.Duration
	zone     *time.Location

	shown    []string
	shownIDs map[string]bool

	// cursor is where the last page stopped: <occurredAt>,<id>. "" is "from the beginning".
	cursor string
	// atHead is whether the head has been found. Until it is, every poll is another attempt to
	// find it.
	atHead bool

	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

func newEventFeed(events EventPages, ui Ui, interval time.Duration, zone *time.Location) *EventFeed {
	return &EventFeed{events: events, ui: ui, interval: interval, zone: zone,
		shownIDs: map[string]bool{}}
}

// StartEventFeed is the feed for a run, already following until ctx ends or Close.
// QITS_EVENTS_FEED=0 gives one that does nothing, so the caller has no branch of its own.
//
// authorization is presented on every read: the deployed qits-events refuses a bare one
// (qits-3260, qits-3273). nil presents nothing.
func StartEventFeed(ctx context.Context, cfg config.BootstrapConfig, ui Ui, authorization api.Supplier) *EventFeed {
	events := api.NewEventsAPI(api.NewHTTPTimeout(feedReadTimeout), cfg.EventsURL(), authorization)
	return startEventFeed(ctx, cfg.EventsFeed, events, ui, feedInterval)
}

func startEventFeed(ctx context.Context, enabled bool, events EventPages, ui Ui, interval time.Duration) *EventFeed {
	feed := newEventFeed(events, ui, interval, time.Local)
	if enabled {
		ctx, feed.cancel = context.WithCancel(ctx)
		feed.done = make(chan struct{})
		go feed.loop(ctx)
	}
	return feed
}

func (f *EventFeed) loop(ctx context.Context) {
	defer close(f.done)
	timer := time.NewTicker(f.interval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		f.poll(ctx)
	}
}

// poll is one read, and everything it can go wrong with is nothing.
//
// THE WATERMARK IS THE PAGE'S OWN LAST ROW, NOT nextCursor. That field is null on the last page,
// and for a feed that has caught up the last page is EVERY page — reading it as "nowhere to
// resume" would restart the follow at the head on every poll.
//
// The ids are remembered beside it because the watermark is the only thing that stops a row
// arriving twice: a row this program cannot build a cursor from (no id, no time) leaves the
// watermark where it was, and without the ids that page would scroll past again every four
// seconds for the rest of the boot.
func (f *EventFeed) poll(ctx context.Context) {
	// A courtesy that panics is still only a courtesy. The boot never learns of it.
	defer func() { _ = recover() }()
	if !f.atHead {
		f.findHead(ctx)
		return
	}
	page, ok := f.events.Page(ctx, f.cursor, true, feedPage)
	if !ok {
		return
	}
	for _, event := range page.Path("events").Elements() {
		if !f.remember(api.Text(event, "id")) {
			continue
		}
		f.show(EventLine(event, f.zone))
	}
	f.cursor = LastEventCursor(page, f.cursor)
}

// findHead takes the newest row as the watermark without showing it — the feed is what is
// happening now.
//
// An empty log leaves the watermark empty, and that is right rather than a missing case: reading
// ascending from the beginning of a log with nothing in it yields exactly the rows written after
// this moment.
func (f *EventFeed) findHead(ctx context.Context) {
	head, ok := f.events.Page(ctx, "", false, 1)
	if !ok {
		return
	}
	f.cursor = LastEventCursor(head, "")
	f.atHead = true
}

// show feeds one line, and swallows a display that breaks on it.
func (f *EventFeed) show(line string) {
	// No display is worth a boot, and this one is worth less than the others.
	defer func() { _ = recover() }()
	f.ui.Event(line)
}

// remember is whether this row is new. Blank ids are always new — there is nothing to remember
// them by.
func (f *EventFeed) remember(id string) bool {
	if strings.TrimSpace(id) == "" {
		return true
	}
	if f.shownIDs[id] {
		return false
	}
	f.shownIDs[id] = true
	f.shown = append(f.shown, id)
	for len(f.shown) > rememberedIDs {
		delete(f.shownIDs, f.shown[0])
		f.shown = f.shown[1:]
	}
	return true
}

// LastEventCursor is where this page stops, or fallback when it holds no row that can be resumed
// from. Keeping the old watermark is what makes an unreadable page cost nothing instead of a
// replay. Exported for the consumer pacts (Java: EventFeedReads.lastCursor, with fallback "").
func LastEventCursor(page api.Node, fallback string) string {
	cursor := fallback
	for _, event := range page.Path("events").Elements() {
		at := api.Text(event, "occurredAt")
		id := api.Text(event, "id")
		if strings.TrimSpace(at) != "" && strings.TrimSpace(id) != "" {
			cursor = at + "," + id
		}
	}
	return cursor
}

// EventLine is one event, one line: the local clock, the event's name, and the most telling thing
// its payload carries. Exported for the consumer pacts (Java: EventFeedReads.line, in UTC).
//
// THE PAYLOAD IS A JSON STRING INSIDE THE ENVELOPE AND IS READ DEFENSIVELY. qits-events stores it
// verbatim and parses none of it, so what arrives is whatever a publisher wrote — canonical JSON
// today, and an unparseable string is a display question rather than an error.
//
// packageName comes before the repository fields on purpose: a repository that publishes three
// artifacts announces three releases, and named by their repository they would be the same line
// three times.
func EventLine(event api.Node, zone *time.Location) string {
	name := api.Text(event, "name")
	payload := api.Parse(api.Text(event, "payload"))
	if strings.TrimSpace(name) == "" {
		name = "event"
	}
	line := clock(api.Text(event, "occurredAt"), zone) + " " + name

	if subject := firstOf(payload, subjects); strings.TrimSpace(subject) != "" {
		line += " " + subject
		if version := api.Text(payload, "version"); strings.TrimSpace(version) != "" {
			line += " " + version
		}
		return line
	}
	if description := api.Text(event, "description"); strings.TrimSpace(description) != "" {
		runes := []rune(description)
		if len(runes) > maxDescription {
			description = string(runes[:maxDescription-1]) + "…"
		}
		line += " — " + description
	}
	return line
}

func firstOf(payload api.Node, fields []string) string {
	for _, field := range fields {
		if value := api.Text(payload, field); strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

// clock is the event's own instant on the wall clock of whoever is watching. An event carries the
// time it happened, and a bootstrap is read against the clock on the wall beside the screen.
func clock(occurredAt string, zone *time.Location) string {
	at, err := time.Parse(time.RFC3339Nano, occurredAt)
	if err != nil {
		return "--:--:--"
	}
	return at.In(zone).Format("15:04:05")
}

// Close stops following and waits for the poll goroutine to go.
func (f *EventFeed) Close() {
	f.once.Do(func() {
		if f.cancel != nil {
			f.cancel()
			<-f.done
		}
	})
}
