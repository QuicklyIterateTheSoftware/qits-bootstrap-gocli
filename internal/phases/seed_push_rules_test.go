package phases

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// EVERYTHING THE BOOTSTRAP PUSHES IS HELD AGAINST THE GIT HOST'S OWN RULES (qits-5916): its package
// internal/refrules, compiled from the sibling's source as it is. The host refused two commits for their
// message, and no test here could know. The history of a repository is not the bootstrap's to word: the
// host takes it unchecked into an empty repository, and later pushes of main bring what it accepted before.

// seedPushSha stands for a commit.
const seedPushSha = "0123456789abcdef0123456789abcdef01234567"

// seedPushMessages is the message of every commit that the bootstrap makes, one for each call of
// CommitAddingFile.
var seedPushMessages = []string{
	platform.GitCommitSubject + pipelineProjectFileMessage(model.WrapperOf("nodes")),
	platform.GitCommitSubject + pipelineBootstrapMessage(seedPushSha),
}

// seedPushRefs is every ref that it pushes, one for each call of Push, with the call's refspec.
var seedPushRefs = map[string]string{
	`commit+":refs/heads/main"`:    "refs/heads/main",
	`commit+":refs/heads/"+branch`: "refs/heads/" + pipelineBootstrapBranch(seedPushSha),
	`"main:refs/heads/main"`:       "refs/heads/main",
	`"refs/tags/"+version`:         "refs/tags/2026.1229.93246",
	"refspec":                      "", // Boot.Push hands on what its callers give
}

// No commit and no push is missing in the two lists.
func TestSeedPushEveryCommitAndPushIsListed(t *testing.T) {
	pushed := regexp.MustCompile(`(?s)\.Push\(ctx, .*?(commit\+":[^,)]*|"main:[^,)]*|"refs/[^,)]*|refspec)[,)]`)
	commits, refs := 0, map[string]bool{}
	files, err := filepath.Glob("../*/*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		text := string(source)
		commits += strings.Count(text, ".CommitAddingFile(ctx")
		found := pushed.FindAllStringSubmatch(text, -1)
		if len(found) != strings.Count(text, ".Push(ctx, ") {
			t.Errorf("%s pushes a refspec that this test cannot read", file)
		}
		for _, one := range found {
			refs[one[1]] = true
			if _, listed := seedPushRefs[one[1]]; !listed {
				t.Errorf("%s pushes %s: add it to seedPushRefs", file, one[1])
			}
		}
		if filepath.Base(file) != "git.go" && (strings.Contains(text, `"commit-tree"`) || strings.Contains(text, `"push", "`)) {
			t.Errorf("%s commits or pushes past platform.Git", file)
		}
	}
	if commits != len(seedPushMessages) || len(refs) != len(seedPushRefs) {
		t.Errorf("%d commits and the refspecs %v, and the lists have %d and %d", commits, refs, len(seedPushMessages), len(seedPushRefs))
	}
}

// seedPushProgram judges with the git host's functions, as its pre-receive hook does for a platform
// service client with the push token.
const seedPushProgram = `package main

import (
	"fmt"
	"os"
	"strings"

	"rules/refrules"
)

func main() {
	scope := refrules.ScopeOf(&refrules.Credential{Roles: []string{refrules.SystemRole}})
	protection := refrules.Protection{Ref: "refs/heads/main", PushToken: "t", TokenBypassAllowed: scope.TokenBypassAllowed()}
	for _, arg := range os.Args[1:] {
		kind, what, _ := strings.Cut(arg, "=")
		if kind == "message" {
			if !refrules.Complies(what, 1) {
				fmt.Printf("the message %q has no accepted form\n", what)
			}
			continue
		}
		commands := []refrules.Command{{Old: strings.Repeat("1", 40), New: strings.Repeat("2", 40), Ref: what}}
		refused := append(refrules.RejectOutsideScope(commands, scope), protection.Check(commands,
			[]string{refrules.TokenOptionPrefix + "t"}, func(refrules.Command) bool { return true })...)
		for _, r := range refused {
			fmt.Println(r.Ref + ": " + r.Reason)
		}
	}
}
`

// pushRules answers what the git host would refuse.
func (r *seedSibRun) pushRules(t *testing.T) error {
	dir := t.TempDir()
	write := func(name, content string) error {
		file := filepath.Join(dir, name)
		return errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, []byte(content), 0o644))
	}
	sources, err := filepath.Glob(filepath.Join(r.b.State.RepoDir(model.Githost), "internal/refrules/*.go"))
	if err != nil || len(sources) == 0 {
		return errors.Join(err, errors.New("the git host has no internal/refrules any more: find where its rules are now"))
	}
	for _, source := range sources {
		if strings.HasSuffix(source, "_test.go") {
			continue
		}
		content, err := os.ReadFile(source)
		if err != nil {
			return err
		}
		if err := write("refrules/"+filepath.Base(source), string(content)); err != nil {
			return err
		}
	}
	if err := errors.Join(write("go.mod", "module rules\n\ngo 1.24\n"), write("main.go", seedPushProgram)); err != nil {
		return err
	}
	judge := func(args ...string) (string, error) {
		command := exec.Command("go", append([]string{"run", "."}, args...)...)
		command.Dir = dir
		command.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=")
		out, err := command.CombinedOutput()
		if err != nil {
			return "", errors.New("the git host's rules do not run: " + err.Error() + "\n" + string(out))
		}
		return strings.TrimSpace(string(out)), nil
	}
	var args []string
	for _, message := range seedPushMessages {
		args = append(args, "message="+message)
	}
	for _, ref := range seedPushRefs {
		if ref != "" {
			args = append(args, "ref="+ref)
		}
	}
	slices.Sort(args)
	refused, err := judge(args...)
	if err != nil {
		return err
	}
	if refused != "" {
		return errors.New("the git host refuses: " + refused)
	}
	// And the program does refuse.
	refused, err = judge("message=The bootstrap releases main at "+seedPushSha, "ref=refs/heads/maintenance/x")
	if err == nil && strings.Count(refused, "\n") != 1 {
		err = errors.New("the git host's rules should refuse two of two, and say: " + refused)
	}
	return err
}
