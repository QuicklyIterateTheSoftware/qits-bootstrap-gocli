package phases

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// WHETHER THE PUBLIC COPIES HOLD A RELEASE'S TAG (qits-4831). A bare machine clones from there and
// not from the platform's git host, which the siblings of TestSeedSiblings come from. A repository
// that cannot be read without a login is named and not a failure here: the sources phase stops on
// it by itself. When none can be read, nothing was checked, and that is a failure. Java: the test
// helper PublicTags.

// publicTagsSource is the tags of a repository by its name, and false when it cannot be read.
type publicTagsSource func(repository string) (map[string]bool, bool)

// publicTagsWanted is one tag somebody needs, and for what.
type publicTagsWanted struct {
	Repository string
	Tag        string
	Why        string
}

// publicTagsMissing is every wanted tag that is missing, in words.
func publicTagsMissing(wanted []publicTagsWanted, source publicTagsSource) ([]string, error) {
	type answer struct {
		tags     map[string]bool
		readable bool
	}
	read := map[string]answer{}
	var order []string
	var missing []string
	for _, one := range wanted {
		tags, seen := read[one.Repository]
		if !seen {
			t, ok := source(one.Repository)
			tags = answer{t, ok}
			read[one.Repository] = tags
			order = append(order, one.Repository)
		}
		if tags.readable && !tags.tags[one.Tag] {
			missing = append(missing, one.Repository+" has no tag "+one.Tag+" ("+one.Why+")")
		}
	}
	anyRead := false
	for _, repository := range order {
		if read[repository].readable {
			anyRead = true
		} else {
			fmt.Println("        not checked: " + repository + " cannot be read without a login")
		}
	}
	if !anyRead {
		return nil, fmt.Errorf("none of %v could be read", order)
	}
	return missing, nil
}

var publicTagsRef = regexp.MustCompile(`^.*refs/tags/`)

// publicTagsLsRemote is what `git ls-remote` answers, with no credential of this machine.
func publicTagsLsRemote(url string) (map[string]bool, bool) {
	for attempt := 0; attempt < 3; attempt++ {
		git := exec.Command("git", "-c", "credential.helper=", "ls-remote", "--tags", "--refs", url)
		git.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		answer, err := git.Output()
		if err == nil {
			tags := map[string]bool{}
			for _, line := range strings.Split(strings.TrimRight(string(answer), "\n"), "\n") {
				if line != "" {
					tags[publicTagsRef.ReplaceAllString(line, "")] = true
				}
			}
			return tags, true
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			panic("git does not run: " + err.Error())
		}
	}
	return nil, false
}

// publicTagsSorted is the consumers of a pin in a stable order.
func publicTagsSorted[V any](consumers map[string]V) []string {
	keys := make([]string, 0, len(consumers))
	for key := range consumers {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

var (
	publicTagsEvents  = publicTagsWanted{"events", "2026.1212.95021", "pinned by a/go.mod"}
	publicTagsToggles = publicTagsWanted{"toggles", "2026.1222.194610", "pinned by b/go.mod"}
)

func publicTagsOf(tags ...string) publicTagsSource {
	return func(string) (map[string]bool, bool) {
		set := map[string]bool{}
		for _, tag := range tags {
			set[tag] = true
		}
		return set, true
	}
}

func TestPublicTagsAMissingTagIsNamedWithWhoNeedsIt(t *testing.T) {
	missing, err := publicTagsMissing([]publicTagsWanted{publicTagsEvents}, publicTagsOf("2026.1223.61331"))
	if err != nil || len(missing) != 1 || missing[0] != "events has no tag 2026.1212.95021 (pinned by a/go.mod)" {
		t.Errorf("missing = %q, %v", missing, err)
	}
	missing, err = publicTagsMissing([]publicTagsWanted{publicTagsEvents}, publicTagsOf("2026.1212.95021"))
	if err != nil || len(missing) != 0 {
		t.Errorf("missing = %q, %v", missing, err)
	}
}

func TestPublicTagsAnUnreadableRepositoryIsLeftOutButNotAllOfThem(t *testing.T) {
	readable := map[string]map[string]bool{"events": {"2026.1212.95021": true}}
	source := func(repository string) (map[string]bool, bool) {
		tags, ok := readable[repository]
		return tags, ok
	}

	missing, err := publicTagsMissing([]publicTagsWanted{publicTagsEvents, publicTagsToggles}, source)
	if err != nil || len(missing) != 0 {
		t.Errorf("missing = %q, %v", missing, err)
	}
	_, err = publicTagsMissing([]publicTagsWanted{publicTagsToggles},
		func(string) (map[string]bool, bool) { return nil, false })
	if err == nil || !strings.Contains(err.Error(), "could be read") {
		t.Errorf("err = %v", err)
	}
}

func TestPublicTagsGitReadsTheTagsAndRefusesWhatIsNoRepository(t *testing.T) {
	dir := t.TempDir()
	for _, command := range [][]string{{"git", "init", "-q", "."},
		{"git", "-c", "user.name=t", "-c", "user.email=t@example.test", "commit", "-q", "--allow-empty", "-m", "x"},
		{"git", "tag", "2026.1.1"}} {
		run := exec.Command(command[0], command[1:]...)
		run.Dir = dir
		if out, err := run.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v %s", command, err, out)
		}
	}

	tags, ok := publicTagsLsRemote(dir)
	if !ok || len(tags) != 1 || !tags["2026.1.1"] {
		t.Errorf("tags = %v, %v", tags, ok)
	}
	if tags, ok := publicTagsLsRemote(filepath.Join(dir, "none")); ok {
		t.Errorf("no repository answered %v", tags)
	}
}
