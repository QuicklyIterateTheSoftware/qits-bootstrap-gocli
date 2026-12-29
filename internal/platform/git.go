package platform

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// Git is the host's git. Same binary the user runs, same checkouts, same credentials.
// Java: platform.Git.
type Git struct {
	runner proc.Runner
}

// NewGit runs git through runner.
func NewGit(runner proc.Runner) *Git { return &Git{runner: runner} }

// IsCheckout is whether dir holds a .git.
func (g *Git) IsCheckout(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// Clone is CLONED BESIDE to AND MOVED THERE ONCE GIT IS DONE (qits-4838): git removes a failed
// clone itself, but one that was killed leaves its .git, and IsCheckout takes that for a
// checkout. No terminal prompt: a repository that wants a login is a refusal, and never a question
// nobody sees.
//
// The error is this side failing to put the clone in place (Java: UncheckedIOException); git's own
// failure is the result.
func (g *Git) Clone(ctx context.Context, from, to string, out func(string)) (proc.ProcessResult, error) {
	into := filepath.Join(filepath.Dir(to), filepath.Base(to)+".cloning")
	fail := func(err error) (proc.ProcessResult, error) {
		return proc.ProcessResult{}, fmt.Errorf("cannot put the clone of %s at %s: %w", from, to, err)
	}
	if err := os.RemoveAll(into); err != nil {
		return fail(err)
	}
	if err := os.Remove(to); err != nil && !errors.Is(err, fs.ErrNotExist) {
		// A mount point, or a directory that is not empty — which git then refuses.
		into = to
	}
	result := g.runner.Run(ctx, proc.NewCmd("git", "clone", "--branch", "main",
		"--single-branch", from, into).WithEnv("GIT_TERMINAL_PROMPT", "0").
		WithTimeout(30*time.Minute), out)
	if result.OK() && into != to {
		if err := os.Rename(into, to); err != nil {
			return fail(err)
		}
	}
	return result, nil
}

// gitRefused is what git says when trying again changes nothing: no such repository or branch,
// no access.
var gitRefused = regexp.MustCompile(`(?i)not found|does not exist` +
	`|does not appear to be a git repository|could not read Username` +
	`|could not read Password|Authentication failed|Permission denied|access denied` +
	`|Host key verification failed|returned error: 40[134]`)

// gitLocal is the same for what is wrong on this side: no room, or a history that moved.
var gitLocal = regexp.MustCompile(`(?i)No space left|already exists|fast-forward` +
	`|would be overwritten|not a git repository|unmerged`)

// GitRefused is whether the remote refused a clone or a pull, rather than the network losing it.
func GitRefused(result proc.ProcessResult) bool {
	return gitRefused.MatchString(result.TailText(20))
}

// GitWorthRetrying is whether a failed clone or pull may work on the next try.
func GitWorthRetrying(result proc.ProcessResult) bool {
	return !GitRefused(result) && !gitLocal.MatchString(result.TailText(20))
}

// PullFastForward is `pull --ff-only --tags`. --tags IS LOAD-BEARING, NOT A NICETY. The release
// replay reads the version to replay off the newest tag reachable from main, and a plain pull
// moves the BRANCH without the tags — measured: a refresh that carried the release commit but not
// its tag made the replay faithfully re-release the previous version, republishing an old image
// and driving a consumer's pin backwards through the follow-bumps.
func (g *Git) PullFastForward(ctx context.Context, repo string, out func(string)) proc.ProcessResult {
	return g.in(ctx, repo, out, "pull", "--ff-only", "--tags")
}

// IsDetached is whether this checkout stands on no branch. A restoring boot leaves every source
// tree detached at its release tag, and `git pull` on a detached HEAD fails — so the refresh asks
// this before it pulls, rather than reading the failure as an untrustworthy source and stopping
// the boot.
func (g *Git) IsDetached(ctx context.Context, repo string) bool {
	return !g.in(ctx, repo, nil, "symbolic-ref", "-q", "HEAD").OK()
}

// CheckoutBranch puts the checkout back on a branch. -f because this tree is the bootstrap's own
// — seed builds copy the client they build into it and the pipeline overlay commits to it — so a
// modified file here is this program's leftover and never a person's work.
func (g *Git) CheckoutBranch(ctx context.Context, repo, branch string, out func(string)) proc.ProcessResult {
	return g.in(ctx, repo, out, "checkout", "-f", branch)
}

// CheckoutDetached stands the checkout at one commit, on no branch. THE BOOT'S IDENTITY is applied
// with this: the seed images, the seed publishes and the deployed successors are all built from
// the tree it leaves, so a repository's release tag becomes the one version this boot means by
// it.
func (g *Git) CheckoutDetached(ctx context.Context, repo, ref string, out func(string)) proc.ProcessResult {
	return g.in(ctx, repo, out, "checkout", "-f", "--detach", ref)
}

// SubmodulesShallow STANDS EVERY NESTED CHECKOUT EXACTLY AT ITS GITLINK, WHATEVER .gitmodules ASKS
// FOR AND WHATEVER WAS THERE BEFORE. Every service repository declares update = merge for its
// service/src/main/webui frontend, which is right for a person following a branch and wrong for a
// seed build: on a rerun whose checkout moved to another release tag, git tried to MERGE the new
// gitlink into the previous shallow clone and died on `refusing to merge unrelated histories` —
// two shallow trees have none in common — taking seed-image-githost with it at exit 128, measured
// on 2026-09-05.
//
// So --checkout overrides the declared strategy and --force discards whatever the nested tree
// holds. Nothing of this run's is lost by either: the seed copies the client it built into dist/
// AFTER this, and that path is untracked, so a forced checkout leaves it alone — measured too.
// --depth 1 still reaches a gitlink that is no longer a branch tip: git asks the remote for the
// sha itself, which GitHub answers for any reachable commit.
func (g *Git) SubmodulesShallow(ctx context.Context, repo string, urls map[string]string,
	out func(string)) proc.ProcessResult {
	return g.runner.Run(ctx, proc.CmdOf(GitSubmodulesShallowCommand(repo, urls)).
		WithTimeout(30*time.Minute), out)
}

// GitSubmodulesShallowCommand is the command, in one place, so the flags that make a rerun
// survivable are provable — with some entries' urls overridden for this one command (qits-2516);
// nil or empty for none.
//
// A RELATIVE URL DOES NOT SURVIVE A CLONE FROM A LOCAL PATH. ../<name>.git is resolved against
// the clone's origin, and for a repository cloned out of the operator's wrapper that is
// <wrapper>/components/<component>/<name>.git — a directory that does not exist, because git
// strips no .git from a local path. So each entry is pointed back at its twin in the org, which
// is where the absolute url resolved before, and which answers for the gitlink whatever the
// wrapper's own checkout of that frontend is pinned at. No override, no -c — a repository cloned
// from the org gets exactly the command it always did.
//
// urls is entry name to the url that entry is cloned from.
func GitSubmodulesShallowCommand(repo string, urls map[string]string) []string {
	command := []string{"git", "-C", repo}
	entries := make([]string, 0, len(urls))
	for entry := range urls {
		entries = append(entries, entry)
	}
	sort.Strings(entries)
	for _, entry := range entries {
		command = append(command, "-c", "submodule."+entry+".url="+urls[entry])
	}
	return append(command, "submodule", "update", "--init", "--checkout", "--force", "--depth", "1")
}

// Head is `rev-parse HEAD`.
func (g *Git) Head(ctx context.Context, repo string) string {
	return g.in(ctx, repo, nil, "rev-parse", "HEAD").Trimmed()
}

// ShortHead is `rev-parse --short HEAD`.
func (g *Git) ShortHead(ctx context.Context, repo string) string {
	return g.in(ctx, repo, nil, "rev-parse", "--short", "HEAD").Trimmed()
}

// ShortRef is `rev-parse --short <ref>`.
func (g *Git) ShortRef(ctx context.Context, repo, ref string) string {
	return g.in(ctx, repo, nil, "rev-parse", "--short", ref).Trimmed()
}

// DescribeTag is the newest release tag reachable from a ref, or "" when the repo has never
// released.
func (g *Git) DescribeTag(ctx context.Context, repo, ref string) string {
	result := g.in(ctx, repo, nil, "describe", "--tags", "--abbrev=0", ref)
	if result.OK() {
		return result.Trimmed()
	}
	return ""
}

// TagsNewestFirst is the tags reachable from a ref, NEWEST VERSION FIRST — git's own version sort,
// which is the order qits-ci collapses a multi-tag push by, so both sides of the platform mean the
// same thing by "the newest tag".
//
// Not DescribeTag, which answers the nearest tag in HISTORY: a release cut on an older commit and
// tagged later is nearer while being older, and the deploy ref must follow the newest RELEASE
// rather than the newest ancestor. --merged keeps it to this history — a tag on a side branch is
// not a release of main.
//
// The list is bounded by the capture limit, which costs nothing: the caller wants the first entry
// and the sort has already put it there.
func (g *Git) TagsNewestFirst(ctx context.Context, repo, ref string) []string {
	return gitStrippedLines(g.in(ctx, repo, nil, "tag", "--list", "--sort=-v:refname", "--merged", ref))
}

// FileAt is ONE FILE OUT OF ONE REF, WITHOUT TOUCHING THE WORKING TREE — false when the ref or the
// file is not there, which is the honest answer for a tag the clone never fetched and for a
// repository that carries no pom at all.
//
// This is how the pin closure is read (PinnedVersions): a restoring boot stands every checkout at
// its release tag, so HEAD:pom.xml is that tag's pom, and each pinned version is read at its own
// tag beside it. The capture limit is raised because a root pom is hundreds of lines and a
// truncated one would parse into a WRONG answer rather than a failure.
func (g *Git) FileAt(ctx context.Context, repo, ref, path string) (string, bool) {
	return g.FileAtLines(ctx, repo, ref, path, 20_000)
}

// FileAtLines is the same, for a file that can outgrow twenty thousand lines — a pnpm lock is
// eleven thousand today. Still false rather than a truncated file.
func (g *Git) FileAtLines(ctx context.Context, repo, ref, path string, lines int) (string, bool) {
	result := g.runner.Run(ctx, proc.NewCmd("git", "-C", repo, "show", ref+":"+path).
		WithCaptureLimit(lines), nil)
	if result.OK() && !result.Truncated {
		return result.Out(), true
	}
	return "", false
}

// NamesAt is THE NAMES DIRECTLY INSIDE ONE DIRECTORY OF A REF, empty when the directory is not
// there. Two small listings beat one recursive one: a repository's whole tree overruns the capture
// limit, and what the pin closure wants is the Dockerfiles at the root and under docker/ and
// nothing else.
//
// directory is the directory inside the ref, or "" for the root.
func (g *Git) NamesAt(ctx context.Context, repo, ref, directory string) []string {
	target := ref
	if strings.TrimSpace(directory) != "" {
		target = ref + ":" + directory
	}
	return gitStrippedLines(g.in(ctx, repo, nil, "ls-tree", "--name-only", target))
}

// GitlinkAt is THE COMMIT ONE SUBMODULE PATH IS RECORDED AT IN A REF, or false when the path is not
// a gitlink there. It is how a release tag's frontend commit is found: ls-tree prints
// `160000 commit <sha>\t<path>` for one.
func (g *Git) GitlinkAt(ctx context.Context, repo, ref, path string) (string, bool) {
	result := g.in(ctx, repo, nil, "ls-tree", ref, path)
	if !result.OK() {
		return "", false
	}
	for _, line := range result.Captured {
		parts := strings.Fields(line)
		if len(parts) >= 3 && parts[1] == "commit" {
			return parts[2], true
		}
	}
	return "", false
}

// WorktreeAdd is a second working tree of one ref, for copying somewhere the checkout itself
// cannot go. The seed publishes several versions of a library per boot and each needs its own tree
// in the maven container; the checkout holds one.
//
// A worktree rather than `git archive` because it needs git alone — no tar on the host, no binary
// stream through a process pipe. The .git it leaves is a text file pointing at a path the
// container does not have, and nothing these builds run reads it: none of the seed libraries
// carries a git-commit-id or buildnumber plugin.
func (g *Git) WorktreeAdd(ctx context.Context, repo, ref, into string, out func(string)) proc.ProcessResult {
	return g.in(ctx, repo, out, "worktree", "add", "--detach", "--force", into, ref)
}

// WorktreeRemove is its removal. Best effort: a leftover tree costs disk, not correctness.
func (g *Git) WorktreeRemove(ctx context.Context, repo, tree string, out func(string)) proc.ProcessResult {
	return g.in(ctx, repo, out, "worktree", "remove", "--force", tree)
}

// WorktreePrune forgets worktrees whose directory is gone. A run killed between the export and the
// copy leaves git holding a registration for a path nothing occupies, and `worktree add` then
// refuses the same path on the next run.
func (g *Git) WorktreePrune(ctx context.Context, repo string, out func(string)) proc.ProcessResult {
	return g.in(ctx, repo, out, "worktree", "prune")
}

// ReleaseRef is THE COMMIT A RELEASE VERSION WAS CUT FROM: ITS TAG, OR — WHEN THE TAG IS GONE —
// THE `release(<version>): …` COMMIT THE RELEASE WROTE. A contract package is published under the
// consumer's $QITS_VERSION, which is a tag name, so the tag is the answer nearly always. Not
// always: measured on 2026-10-30, four pinned pact versions name no tag in their consumer's
// repository, local or remote (qits-projects-service 2026.1028.12758 among them), while the
// release commit is on main with the pact in it. The release commit is the one the tag would have
// named — every surviving tag points at its `release(<tag>):` commit — so it is the same bytes,
// found in the local clone. False when neither exists.
func (g *Git) ReleaseRef(ctx context.Context, repo, version string) (string, bool) {
	if g.in(ctx, repo, nil, "rev-parse", "-q", "--verify", "refs/tags/"+version+"^{commit}").OK() {
		return version, true
	}
	log := g.in(ctx, repo, nil, GitReleaseCommitSearch(version)...)
	if !log.OK() {
		return "", false
	}
	return GitReleaseCommitIn(log.Captured, version)
}

// GitReleaseCommitSearch is the `git log` arguments ReleaseRef searches with, after -C <repo>.
func GitReleaseCommitSearch(version string) []string {
	return []string{"log", "--all", "--format=%H %s", "--fixed-strings",
		"--grep=release(" + version + "):"}
}

// GitReleaseCommitIn is the first `<sha> <subject>` line whose subject BEGINS with
// `release(<version>):` — the grep matches the text anywhere in the message, and a bump that
// quotes a release in its body is not that release.
func GitReleaseCommitIn(lines []string, version string) (string, bool) {
	subject := "release(" + version + "):"
	for _, line := range lines {
		sha, rest, ok := strings.Cut(strings.TrimSpace(line), " ")
		if ok && strings.HasPrefix(rest, subject) {
			return sha, true
		}
	}
	return "", false
}

// Archive is `git archive` of one directory at one ref into a tar file — the bytes of a tree at a
// commit, with no worktree and no checkout. A contract jar is packed from one directory of a tag
// (golden-masters/, pacts/), so a worktree of the whole repository per pin would be a full
// checkout for a few JSON files.
func (g *Git) Archive(ctx context.Context, repo, ref, directory, into string, out func(string)) proc.ProcessResult {
	return g.runner.Run(ctx, proc.CmdOf(GitArchiveCommand(repo, ref, directory, into)).
		WithTimeout(10*time.Minute), out)
}

// gitImageFiles is the files that name the images of a build or a release step, at any depth,
// less test inputs.
var gitImageFiles = []string{":(glob)**/Dockerfile",
	":(glob)**/*.Dockerfile", ":(glob)**/Dockerfile.*", ":(glob)**/*compose*.y*ml",
	":(glob).config/qits/**", ":(exclude,glob)**/testdata/**",
	":(exclude,glob)**/src/test/**"}

// ImageLinesAt is every line of one ref's Dockerfiles, compose files and .config/qits that
// matches, as <path>:<line>. The error is git failing to read the ref.
func (g *Git) ImageLinesAt(ctx context.Context, repo, ref, extendedRegex string) ([]string, error) {
	command := append([]string{"git", "-C", repo, "grep", "-I",
		"--no-color", "--no-line-number", "-E", "-e", extendedRegex, ref, "--"}, gitImageFiles...)
	result := g.runner.Run(ctx, proc.CmdOf(command), nil)
	// 1 without a word is "no line matches".
	if result.Truncated || !result.OK() && !(result.ExitCode == 1 && len(result.Captured) == 0) {
		return nil, fmt.Errorf("cannot read the image pins of %s %s: %s", filepath.Base(repo), ref,
			result.TailText(3))
	}
	lines := make([]string, 0, len(result.Captured))
	for _, line := range result.Captured {
		if len(line) > len(ref) {
			line = line[len(ref)+1:]
		}
		lines = append(lines, line)
	}
	return lines, nil
}

// ArchiveZip is the same as Archive, as a zip, which the standard library reads.
func (g *Git) ArchiveZip(ctx context.Context, repo, ref, directory, into string, out func(string)) proc.ProcessResult {
	return g.runner.Run(ctx, proc.NewCmd("git", "-C", repo, "archive", "--format=zip",
		"-o", into, ref, "--", directory).WithTimeout(10*time.Minute), out)
}

// GoModsAt is every go.mod of one ref, as paths, less the directories a release's Go steps pass
// by. The error is git failing to list the ref whole.
func (g *Git) GoModsAt(ctx context.Context, repo, ref string) ([]string, error) {
	return g.filesNamed(ctx, repo, ref, "go.mod")
}

// PackageLocksAt is the same for every package-lock.json.
func (g *Git) PackageLocksAt(ctx context.Context, repo, ref string) ([]string, error) {
	return g.filesNamed(ctx, repo, ref, "package-lock.json")
}

// PnpmLocksAt is the same for every pnpm-lock.yaml with no package-lock.json beside it, which would
// win.
func (g *Git) PnpmLocksAt(ctx context.Context, repo, ref string) ([]string, error) {
	npm, err := g.PackageLocksAt(ctx, repo, ref)
	if err != nil {
		return nil, err
	}
	locks, err := g.filesNamed(ctx, repo, ref, "pnpm-lock.yaml")
	return slices.DeleteFunc(locks, func(lock string) bool {
		return slices.Contains(npm, strings.TrimSuffix(lock, "pnpm-lock.yaml")+"package-lock.json")
	}), err
}

func (g *Git) filesNamed(ctx context.Context, repo, ref, name string) ([]string, error) {
	result := g.runner.Run(ctx, proc.NewCmd("git", "-C", repo, "ls-tree", "-r",
		"--name-only", ref).WithCaptureLimit(200_000), nil)
	if !result.OK() || result.Truncated {
		return nil, fmt.Errorf("cannot list the files of %s %s: %s", filepath.Base(repo), ref,
			result.TailText(3))
	}
	files := []string{}
next:
	for _, line := range result.Captured {
		path := strings.TrimSpace(line)
		if path != name && !strings.HasSuffix(path, "/"+name) {
			continue
		}
		for _, segment := range strings.Split(path, "/") {
			switch segment {
			case "node_modules", "target", "vendor", "testdata":
				continue next
			}
		}
		files = append(files, path)
	}
	return files, nil
}

// GitArchiveCommand is Archive's argv.
func GitArchiveCommand(repo, ref, directory, into string) []string {
	return []string{"git", "-C", repo, "archive", "--format=tar", "-o", into, ref, "--", directory}
}

// CommitOf is the COMMIT a ref names, peeled. An annotated tag's ref names a tag object, and a
// branch has to point at a commit — `rev-list -n 1` answers the commit for either shape.
func (g *Git) CommitOf(ctx context.Context, repo, ref string) string {
	result := g.in(ctx, repo, nil, "rev-list", "-n", "1", ref)
	if result.OK() {
		return result.Trimmed()
	}
	return ""
}

// CloneWithBearer is main of a repository at the platform git host, without a working tree. The bearer is
// for this one command and is not written into the clone.
func (g *Git) CloneWithBearer(ctx context.Context, url, to, bearer string, out func(string)) proc.ProcessResult {
	return g.runner.Run(ctx, proc.NewCmd("git", "-c", "http.extraHeader=Authorization: Bearer "+bearer, "clone",
		"--quiet", "--no-checkout", "--no-tags", "--single-branch", "--branch", "main", url, to).
		WithEnv("GIT_TERMINAL_PROMPT", "0").WithTimeout(10*time.Minute).Mask(bearer), out)
}

// Push is a push to the platform git host. options are push options; qits.token is the
// bootstrap's standing exception to "release is the only door into main". The error is a bearer
// this program may not present (Java: IllegalArgumentException).
func (g *Git) Push(ctx context.Context, repo, url string, options []string, refspec, pushToken,
	bearer string, out func(string)) (proc.ProcessResult, error) {
	if strings.TrimSpace(bearer) == "" || strings.ContainsAny(bearer, "\r\n") {
		return proc.ProcessResult{}, errors.New("A qits-githost bearer is required")
	}
	command := []string{"git", "-C", repo, "-c", "http.extraHeader=Authorization: Bearer " + bearer, "push"}
	for _, option := range options {
		command = append(command, "-o", option)
	}
	command = append(command, url, refspec)
	return g.runner.Run(ctx, proc.CmdOf(command).WithTimeout(60*time.Minute).Mask(pushToken).Mask(bearer), out), nil
}

const (
	// GitCommitName and GitCommitEmail are the author and committer of CommitAddingFile.
	GitCommitName  = "qits-bootstrap"
	GitCommitEmail = "qits-bootstrap@qits.invalid"
	// GitCommitSubject begins every message of CommitAddingFile. The git host refuses a commit whose first
	// line has none of its forms, and this is the one for the platform's own commits (qits-5916).
	GitCommitSubject = "chore(platform): "
)

// CommitAddingFile is ONE COMMIT ON TOP OF base THAT ADDS ONE FILE, WRITTEN WITHOUT TOUCHING THE
// WORKING TREE OR THE CHECKOUT'S OWN INDEX (qits-4061): the train's bootstrap/<sha> branch. A
// temporary index is filled from base, the file is added, and commit-tree writes the commit.
// Author and committer are fixed, and both dates are base's committer date, so the same base
// always gives the same commit and a rerun pushes nothing new.
//
// Its message is GitCommitSubject and what.
//
// It answers the new commit's sha, or the git step that failed.
func (g *Git) CommitAddingFile(ctx context.Context, repo, base, path, content, what string) (string, error) {
	date, err := gitMust(g.in(ctx, repo, nil, "show", "-s", "--format=%ct %cz", base),
		"reading the date of "+base)
	if err != nil {
		return "", err
	}
	blob, err := gitMust(g.runner.Run(ctx, proc.NewCmd("git", "-C", repo, "hash-object", "-w",
		"--stdin").WithStdin(content), nil), "writing "+path)
	if err != nil {
		return "", err
	}
	scratch, err := os.MkdirTemp("", "qits-bootstrap-index-")
	if err != nil {
		return "", fmt.Errorf("no scratch index for the commit on %s: %w", base, err)
	}
	// A scratch directory left in the temp dir costs nothing.
	defer os.RemoveAll(scratch)
	index := filepath.Join(scratch, "index")
	if err := gitRan(g.runner.Run(ctx, proc.NewCmd("git", "-C", repo, "read-tree", base).
		WithEnv("GIT_INDEX_FILE", index), nil), "reading the tree of "+base); err != nil {
		return "", err
	}
	if err := gitRan(g.runner.Run(ctx, proc.NewCmd("git", "-C", repo, "update-index", "--add",
		"--cacheinfo", "100644,"+blob+","+path).WithEnv("GIT_INDEX_FILE", index), nil),
		"adding "+path); err != nil {
		return "", err
	}
	tree, err := gitMust(g.runner.Run(ctx, proc.NewCmd("git", "-C", repo, "write-tree").
		WithEnv("GIT_INDEX_FILE", index), nil), "writing the tree")
	if err != nil {
		return "", err
	}
	return gitMust(g.runner.Run(ctx, proc.NewCmd("git", "-C", repo, "-c",
		"commit.gpgsign=false", "commit-tree", tree, "-p", base, "-m", GitCommitSubject+what).
		WithEnv("GIT_AUTHOR_NAME", GitCommitName).WithEnv("GIT_AUTHOR_EMAIL", GitCommitEmail).
		WithEnv("GIT_AUTHOR_DATE", date).WithEnv("GIT_COMMITTER_NAME", GitCommitName).
		WithEnv("GIT_COMMITTER_EMAIL", GitCommitEmail).WithEnv("GIT_COMMITTER_DATE", date),
		nil), "writing the commit")
}

func gitRan(result proc.ProcessResult, what string) error {
	if !result.OK() {
		return errors.New(what + " failed (exit " + strconv.Itoa(result.ExitCode) + "): " +
			strings.Join(result.Tail, " "))
	}
	return nil
}

// gitMust is the output of a step that has to print something.
func gitMust(result proc.ProcessResult, what string) (string, error) {
	if !result.OK() || result.Trimmed() == "" {
		return "", errors.New(what + " failed (exit " + strconv.Itoa(result.ExitCode) + "): " +
			strings.Join(result.Tail, " "))
	}
	return result.Trimmed(), nil
}

// Available is whether `git --version` answers.
func (g *Git) Available(ctx context.Context) bool {
	return g.runner.Run(ctx, proc.NewCmd("git", "--version"), nil).OK()
}

func (g *Git) in(ctx context.Context, repo string, out func(string), args ...string) proc.ProcessResult {
	return g.runner.Run(ctx, proc.CmdOf(append([]string{"git", "-C", repo}, args...)), out)
}

// gitStrippedLines is a listing's lines, stripped, less blanks — and nothing for a failed one.
func gitStrippedLines(result proc.ProcessResult) []string {
	lines := []string{}
	if !result.OK() {
		return lines
	}
	for _, line := range result.Captured {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}
