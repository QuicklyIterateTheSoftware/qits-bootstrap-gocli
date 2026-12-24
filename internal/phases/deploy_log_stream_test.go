package phases

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// Turning timestamped docker logs reads into the deployer's fresh lines about one repository. The
// since-boundary is inclusive on docker's side, so the stamp comparison here is what keeps a line
// from being shown twice. Java: DeployLogStreamTest.

var deployLogStreamSince = time.Date(2026, 8, 10, 5, 34, 0, 0, time.UTC)

func TestDeployLogStreamFresh(t *testing.T) {
	esc := "\x1b"
	for _, c := range []struct {
		name        string
		read        []string
		application string
		want        []string
	}{
		{"relays only lines about the repository stamped after since", []string{
			"2026-08-10T05:33:59.000000000Z old: Deployed qits-observability early",
			"2026-08-10T05:34:02.058000000Z Registered qits-observability in environment prod",
			"2026-08-10T05:34:08.263000000Z Deployed qits-observability@dfdbfb4 into prod",
			"2026-08-10T05:34:09.000000000Z Failed to export TraceRequestMarshaler",
		}, "qits-observability", []string{
			"Registered qits-observability in environment prod",
			"Deployed qits-observability@dfdbfb4 into prod",
		}},
		{"a line at the boundary is not new", []string{"2026-08-10T05:34:00.000000000Z Registered qits-ci again"},
			"qits-ci", nil},
		{"a line without a stamp is left alone", []string{"no stamp here at all", "short"}, "qits-ci", nil},
		{"strips ansi the way every other line is stripped", []string{
			"2026-08-10T05:34:05.000000000Z " + esc + "[31mFAILED" + esc + "[0m qits-ci deploy",
		}, "qits-ci", []string{"FAILED qits-ci deploy"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := deployLogStreamFresh(c.read, deployLogStreamSince, c.application); !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestDeployLogStreamLastStamp(t *testing.T) {
	for _, c := range []struct {
		name string
		read []string
		want time.Time
	}{
		{"a line without a stamp is left alone", []string{"no stamp here at all", "short"}, deployLogStreamSince},
		{"the boundary advances past noise so it is never read twice", []string{
			"2026-08-10T05:34:05.000000000Z Failed to export TraceRequestMarshaler",
			"2026-08-10T05:34:07.000000000Z Registered qits-ci in environment prod",
		}, time.Date(2026, 8, 10, 5, 34, 7, 0, time.UTC)},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := deployLogStreamLastStamp(c.read, deployLogStreamSince); !got.Equal(c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

type deployLogStreamFakeDocker struct {
	running []string
	logs    map[string][]string
	asked   []string
}

func (d *deployLogStreamFakeDocker) RunningNames(context.Context) []string { return d.running }

func (d *deployLogStreamFakeDocker) LogsSince(_ context.Context, container, since string) []string {
	d.asked = append(d.asked, container+" "+since)
	return d.logs[container]
}

// Not in the Java tests: follow finds the deployer by alias or by the hand-off's prefix, relays
// with the prefix, and moves its boundary.
func TestDeployLogStreamFollow(t *testing.T) {
	docker := &deployLogStreamFakeDocker{
		running: []string{"prod-qits-idp", "qits-pd-7f3a"},
		logs: map[string][]string{"qits-pd-7f3a": {
			"2026-08-10T05:34:02Z Registered qits-ci in environment prod",
			"2026-08-10T05:34:03Z Registered qits-idp in environment prod",
		}},
	}
	var pc recorder
	stream := newDeployLogStream(docker, &pc, "qits-ci", "prod-qits-deployments", "qits-pd-")
	stream.since = deployLogStreamSince
	stream.follow(context.Background())
	if want := []string{"  pd| Registered qits-ci in environment prod"}; !reflect.DeepEqual(pc.logs, want) {
		t.Errorf("logs %q, want %q", pc.logs, want)
	}
	if want := []string{"qits-pd-7f3a 2026-08-10T05:34:00Z"}; !reflect.DeepEqual(docker.asked, want) {
		t.Errorf("asked %q, want %q", docker.asked, want)
	}
	if !stream.since.Equal(time.Date(2026, 8, 10, 5, 34, 3, 0, time.UTC)) {
		t.Errorf("since %v", stream.since)
	}

	docker.running = []string{"prod-qits-idp"}
	stream.follow(context.Background())
	if len(docker.asked) != 1 {
		t.Errorf("a deployer that is not running was read: %q", docker.asked)
	}
}
