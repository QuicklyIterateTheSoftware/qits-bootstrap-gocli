package platform_test

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// The git commands whose flags a boot depends on. What is asserted is the command line, the same
// way the launcher's docker run argv is: a flag dropped here is a rerun that dies at exit 128 in
// the middle of a seed image build.

func TestGitSubmodulesShallowCommand(t *testing.T) {
	cases := []struct {
		name string
		repo string
		urls map[string]string
		want []string
	}{
		// --checkout --force, AND BOTH ARE LOAD-BEARING. Every service repository declares
		// update = merge for its frontend submodule, so without --checkout a rerun whose checkout
		// moved to another release tag asks git to merge two shallow, unrelated histories and gets
		// `refusing to merge unrelated histories`; without --force the previous shallow tree
		// standing at another commit blocks the checkout that replaces it. And --depth 1 stays: a
		// gitlink that is no longer its frontend's branch tip is fetched by sha, which GitHub
		// answers for any reachable commit — measured against a release four days old, so there
		// is no full-fetch fallback to add.
		{"the refresh stands the nested tree at the gitlink whatever was there",
			"/src/qits-githost-service", nil,
			[]string{"git", "-C", "/src/qits-githost-service", "submodule", "update",
				"--init", "--checkout", "--force", "--depth", "1"}},
		{"an empty override map is no override", "/src/x", map[string]string{},
			[]string{"git", "-C", "/src/x", "submodule", "update",
				"--init", "--checkout", "--force", "--depth", "1"}},
		// A TREE CLONED OUT OF THE WRAPPER POINTS ITS ENTRIES BACK AT THE ORG, every -c before the
		// subcommand.
		{"url overrides come before the subcommand", "/src/qits-ci-service",
			map[string]string{"qits-ci-frontend": "https://github.com/QuicklyIterateTheSoftware/qits-ci-frontend.git"},
			[]string{"git", "-C", "/src/qits-ci-service",
				"-c", "submodule.qits-ci-frontend.url=https://github.com/QuicklyIterateTheSoftware/qits-ci-frontend.git",
				"submodule", "update", "--init", "--checkout", "--force", "--depth", "1"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := platform.GitSubmodulesShallowCommand(c.repo, c.urls)
			if !slices.Equal(got, c.want) {
				t.Fatalf("got %q\nwant %q", got, c.want)
			}
			if !dockerTestSequence(got, "--depth", "1") {
				t.Fatal("the refresh is not shallow")
			}
		})
	}
}

// gitTestEnv is no global or system config, so neither the developer's nor CI's settings decide
// the test — and file:// allowed here alone, since git refuses it for submodules by default. Set
// on the process, so the code under test runs under it too.
func gitTestEnv(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git on this machine")
	}
	for key, value := range map[string]string{
		"GIT_CONFIG_GLOBAL":   "/dev/null",
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_CONFIG_COUNT":    "1",
		"GIT_CONFIG_KEY_0":    "protocol.file.allow",
		"GIT_CONFIG_VALUE_0":  "always",
		"GIT_AUTHOR_NAME":     "t",
		"GIT_AUTHOR_EMAIL":    "t@t",
		"GIT_COMMITTER_NAME":  "t",
		"GIT_COMMITTER_EMAIL": "t@t",
	} {
		t.Setenv(key, value)
	}
}

func gitTestRun(t *testing.T, argv ...string) (int, string) {
	t.Helper()
	out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
	if exit, ok := err.(*exec.ExitError); ok {
		return exit.ExitCode(), string(out)
	}
	if err != nil {
		t.Fatal(err)
	}
	return 0, string(out)
}

func gitTest(t *testing.T, in string, args ...string) {
	t.Helper()
	if code, out := gitTestRun(t, append([]string{"git", "-C", in}, args...)...); code != 0 {
		t.Fatalf("git %q: exit %d: %s", args, code, out)
	}
}

func gitTestFileURL(path string) string { return (&url.URL{Scheme: "file", Path: path}).String() }

// AND IT WORKS AGAINST REAL GIT: a relative ../fe.git in a tree cloned from a local path names a
// directory that does not exist, and fails; overridden with a remote url — file:// here, standing
// in for the org — the nested tree is checked out at its gitlink.
func TestGitARelativeUrlInALocalCloneIsPointedBackAtTheRemote(t *testing.T) {
	gitTestEnv(t)
	temp := t.TempDir()
	fe := filepath.Join(temp, "fe")
	gitTest(t, temp, "init", "-q", "-b", "main", fe)
	os.WriteFile(filepath.Join(fe, "index.html"), []byte("fe"), 0o644)
	gitTest(t, fe, "add", "index.html")
	gitTest(t, fe, "commit", "-qm", "fe")
	service := filepath.Join(temp, "service")
	gitTest(t, temp, "init", "-q", "-b", "main", service)
	gitTest(t, service, "submodule", "add", "-q", gitTestFileURL(fe), "webui")
	gitTest(t, service, "config", "-f", ".gitmodules", "submodule.webui.url", "../fe.git")
	gitTest(t, service, "add", ".")
	gitTest(t, service, "commit", "-qm", "service")
	clone := filepath.Join(temp, "src")
	gitTest(t, temp, "clone", "-q", service, clone)

	if code, _ := gitTestRun(t, platform.GitSubmodulesShallowCommand(clone, nil)...); code == 0 {
		t.Fatal("a relative url in a local clone resolved")
	}
	code, out := gitTestRun(t, platform.GitSubmodulesShallowCommand(clone,
		map[string]string{"webui": gitTestFileURL(fe)})...)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	if data, _ := os.ReadFile(filepath.Join(clone, "webui/index.html")); string(data) != "fe" {
		t.Fatalf("webui/index.html = %q", data)
	}
}

// THE BOOTSTRAP BRANCH'S COMMIT (qits-4061): one commit on main that adds BOOTSTRAP.md and nothing
// else, written without touching the working tree or the index, and the same commit on every run.
func TestGitTheBootstrapCommitAddsOneFileOnMainAndIsTheSameEveryRun(t *testing.T) {
	gitTestEnv(t)
	temp := t.TempDir()
	repo := filepath.Join(temp, "repo")
	gitTest(t, temp, "init", "-q", "-b", "main", repo)
	os.MkdirAll(filepath.Join(repo, ".config/qits"), 0o755)
	os.WriteFile(filepath.Join(repo, ".config/qits/release.yml"), []byte("release: {}\n"), 0o644)
	os.WriteFile(filepath.Join(repo, "pom.xml"), []byte("<project/>\n"), 0o644)
	gitTest(t, repo, "add", ".")
	gitTest(t, repo, "commit", "-qm", "main")
	_, mainOut := gitTestRun(t, "git", "-C", repo, "rev-parse", "HEAD")
	main := strings.TrimSpace(mainOut)
	log, err := proc.OpenRunLog(filepath.Join(temp, "run.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	git := platform.NewGit(proc.NewProcessRunner(log))
	ctx := context.Background()

	commit, err := git.CommitAddingFile(ctx, repo, main, "BOOTSTRAP.md", "released\n", "boot\n")
	if err != nil {
		t.Fatal(err)
	}

	if !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(commit) {
		t.Fatalf("commit %q", commit)
	}
	if again, err := git.CommitAddingFile(ctx, repo, main, "BOOTSTRAP.md", "released\n", "boot\n"); err != nil || again != commit {
		t.Fatalf("a second run made %q (%v), want %q", again, err, commit)
	}
	if _, subject := gitTestRun(t, "git", "-C", repo, "log", "-1", "--format=%s", commit); subject != "chore(platform): boot\n" {
		t.Fatalf("subject %q", subject)
	}
	if _, parent := gitTestRun(t, "git", "-C", repo, "rev-parse", commit+"^"); strings.TrimSpace(parent) != main {
		t.Fatalf("parent %q, want %q", parent, main)
	}
	if _, diff := gitTestRun(t, "git", "-C", repo, "diff-tree", "--no-commit-id", "--name-status", "-r",
		main, commit); strings.TrimSpace(diff) != "A\tBOOTSTRAP.md" {
		t.Fatalf("diff %q", diff)
	}
	if _, file := gitTestRun(t, "git", "-C", repo, "show", commit+":BOOTSTRAP.md"); file != "released\n" {
		t.Fatalf("file %q", file)
	}
	// The checkout is as it was: main checked out, nothing staged, no new file.
	if _, status := gitTestRun(t, "git", "-C", repo, "status", "--porcelain"); status != "" {
		t.Fatalf("status %q", status)
	}
	if _, err := os.Stat(filepath.Join(repo, "BOOTSTRAP.md")); err == nil {
		t.Fatal("BOOTSTRAP.md was written into the working tree")
	}
}

// A CLONE THAT WAS KILLED IS NO CHECKOUT (qits-4838): it stands beside its place, and the next try
// begins without it.
func TestGitAKilledCloneIsNotTakenForACheckout(t *testing.T) {
	temp := t.TempDir()
	target := filepath.Join(temp, "qits-dns-service")
	killed := true
	git := platform.NewGit(proctest.NewScripted(func(argv []string) proc.ProcessResult {
		// What git leaves behind when it is killed, and what it makes when it is not.
		into := argv[len(argv)-1]
		if _, err := os.Stat(into); err == nil {
			t.Errorf("%s exists before the clone", into)
		}
		os.MkdirAll(filepath.Join(into, ".git/objects"), 0o755)
		name := "whole"
		if killed {
			name = "half"
		}
		os.WriteFile(filepath.Join(into, name), nil, 0o644)
		if killed {
			return proc.ProcessResult{ExitCode: -1, TimedOut: true}
		}
		return proc.ProcessResult{}
	}))
	ctx := context.Background()

	if result, err := git.Clone(ctx, "https://git.example.test/x.git", target, nil); err != nil || result.OK() {
		t.Fatalf("a killed clone answered %+v, %v", result, err)
	}
	if git.IsCheckout(target) {
		t.Fatal("a killed clone is a checkout")
	}

	killed = false
	if result, err := git.Clone(ctx, "https://git.example.test/x.git", target, nil); err != nil || !result.OK() {
		t.Fatalf("the clone answered %+v, %v", result, err)
	}
	if !git.IsCheckout(target) {
		t.Fatal("the clone is no checkout")
	}
	if _, err := os.Stat(filepath.Join(target, "whole")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(target, "half")); err == nil {
		t.Fatal("the killed clone's leftovers are in the checkout")
	}
	entries, _ := os.ReadDir(temp)
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".cloning") {
			t.Fatalf("%s left behind", entry.Name())
		}
	}
}

// Real git, into an empty directory: git's own words for a missing repository are a refusal.
func TestGitACloneIsMovedIntoPlaceAndAMissingRepositoryIsRefused(t *testing.T) {
	gitTestEnv(t)
	temp := t.TempDir()
	origin := filepath.Join(temp, "origin")
	gitTest(t, temp, "init", "-q", "-b", "main", origin)
	os.WriteFile(filepath.Join(origin, "a"), []byte("a"), 0o644)
	gitTest(t, origin, "add", ".")
	gitTest(t, origin, "commit", "-qm", "a")
	target := filepath.Join(temp, "target")
	os.Mkdir(target, 0o755)
	log, err := proc.OpenRunLog(filepath.Join(temp, "run.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	git := platform.NewGit(proc.NewProcessRunner(log))
	ctx := context.Background()

	if result, err := git.Clone(ctx, origin, target, nil); err != nil || !result.OK() {
		t.Fatalf("clone: %+v, %v", result, err)
	}
	if data, _ := os.ReadFile(filepath.Join(target, "a")); string(data) != "a" {
		t.Fatalf("a = %q", data)
	}
	if _, status := gitTestRun(t, "git", "-C", target, "status", "--porcelain"); status != "" {
		t.Fatalf("status %q", status)
	}

	missing, err := git.Clone(ctx, filepath.Join(temp, "none"), filepath.Join(temp, "t2"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if missing.OK() || !platform.GitRefused(missing) {
		t.Fatalf("a missing repository answered %+v", missing)
	}
}

// A RELEASE WHOSE TAG IS GONE IS FOUND BY ITS RELEASE COMMIT — the subject the release wrote, at
// its START: a bump that quotes a release in passing is not that release.
func TestGitAReleaseCommitIsTheOneWhoseSubjectStartsWithIt(t *testing.T) {
	cases := []struct {
		lines []string
		want  string
		found bool
	}{
		{[]string{
			"0123abcd bump(qits-1): 1 dependencies after release(2026.1028.12758): x",
			"6dbeb40a release(2026.1028.12758): qits-1690: a rolled-back deployment",
			"9999aaaa release(2026.1028.12758): a second one is never read"}, "6dbeb40a", true},
		{[]string{"6dbeb40a release(2026.1028.1275): near miss"}, "", false},
	}
	for _, c := range cases {
		if got, found := platform.GitReleaseCommitIn(c.lines, "2026.1028.12758"); got != c.want || found != c.found {
			t.Errorf("GitReleaseCommitIn(%q) = %q, %v", c.lines, got, found)
		}
	}
	// Fixed strings, every ref: the parentheses are no regex group, and a commit off main is still
	// the release's.
	want := []string{"log", "--all", "--format=%H %s", "--fixed-strings", "--grep=release(2026.1028.12758):"}
	if got := platform.GitReleaseCommitSearch("2026.1028.12758"); !slices.Equal(got, want) {
		t.Fatalf("got %q", got)
	}
}

// One directory of one ref, as a tar file, and no checkout: git archive -o.
func TestGitAnArchiveIsOneDirectoryAtOneRef(t *testing.T) {
	want := []string{"git", "-C", "/src/qits-ci-frontend", "archive", "--format=tar",
		"-o", "/src/.exports/x.tar", "2026.1021.191659", "--", "pacts"}
	if got := platform.GitArchiveCommand("/src/qits-ci-frontend", "2026.1021.191659", "pacts",
		"/src/.exports/x.tar"); !slices.Equal(got, want) {
		t.Fatalf("got %q", got)
	}
}
