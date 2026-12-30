package phases

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/estate"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// The Go modules (qits-4819) and the npm packages (qits-4824) the seed puts into the store, from
// real git repositories — Java: phases.StoreSeedTest, and the store-seed script cases of
// SeedPhasesTest. The h1: sums are what `go mod download -json` (1.27.4) printed for the same
// files.

const seedStoreQits = "qits.qits-dev.eu/"

const seedStoreSums = `qits.qits-dev.eu/qits-events-golden-masters v0.20261220.101 h1:OFUQZhDIJcJQq2Mgi6VzbThQBQAqWJ6FyamzTprH/2c=
qits.qits-dev.eu/qits-events-golden-masters v0.20261220.101/go.mod h1:vZglY6dYjsKyGjnPuDi69UxjZMQqsF21hFLv0YnrvGs=
qits.qits-dev.eu/qits-integrations-golib v0.20261220.102 h1:PY4pa7BvSrt0emEF8at0cAkr3P0DQEcC0gNU2RfahJg=
qits.qits-dev.eu/qits-integrations-golib v0.20261220.102/go.mod h1:xKwKmYfq7XxDlqJm8fs1t5TN5unA3Nghe+b1PtJ38OQ=
qits.qits-dev.eu/qits-integrations-golib/contracts v0.20261220.102 h1:Zhc+1Bw09NJs93InhYSWPqVvB7JILxfJins4N1KbMIs=
qits.qits-dev.eu/qits-integrations-golib/contracts v0.20261220.102/go.mod h1:R18v5mQXSa2MxROHmFIhQBPz6FcMu96tOpIhu9P5PKA=
`

const seedStoreRequires = `module qits.qits-dev.eu/qits-idp-goservice

require (
	qits.qits-dev.eu/qits-events-golden-masters v0.20261220.101
	qits.qits-dev.eu/qits-integrations-golib v0.20261220.102
	qits.qits-dev.eu/qits-integrations-golib/contracts v0.20261220.102
)
`

// seedStoreRun is the Java test's fixture: a boot whose git is real for the checkouts the test
// made, and whose docker records what is copied and created.
type seedStoreRun struct {
	t      *testing.T
	temp   string
	boot   *Boot
	rec    *recorder
	sent   map[string]string // the staged files as docker cp saw them
	script string            // the last upload container's script
	volume map[string][]byte // what the qits-npm-seed volume holds
	http   *seedStorePlatform
}

func seedStoreBoot(t *testing.T) *seedStoreRun {
	return seedStoreBootOn(t, t.TempDir(), "qits-dev.eu")
}

func seedStoreBootOn(t *testing.T, temp, domain string) *seedStoreRun {
	t.Helper()
	r := &seedStoreRun{t: t, temp: temp, rec: &recorder{}, sent: map[string]string{},
		volume: map[string][]byte{}, http: &seedStorePlatform{settings: map[string]string{}}}
	git := proc.NewProcessRunner(testRunLog(t))
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		if argv[0] == "git" {
			// A repository this test has not made has no files.
			if info, err := os.Stat(argv[2]); err == nil && info.IsDir() {
				return git.Run(context.Background(), proc.CmdOf(argv), nil)
			}
			return proctest.OK()
		}
		if seedStoreHas(argv, "run") {
			keys := make([]string, 0, len(r.volume))
			for key := range r.volume {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			return proctest.OK(keys...)
		}
		if seedStoreHas(argv, "cp") {
			from := argv[len(argv)-2]
			if !strings.HasPrefix(from, "cid:") {
				// A directory is what is uploaded, a file a source to build.
				if info, err := os.Stat(from); err == nil && info.IsDir() {
					for k, v := range seedStoreFiles(t, from) {
						r.sent[k] = v
					}
				}
			} else if content, ok := r.volume[strings.Replace(from, "cid:/qits-npm/", "", 1)]; ok {
				if err := os.WriteFile(argv[len(argv)-1], content, 0o644); err != nil {
					t.Fatal(err)
				}
			} else {
				return proctest.Failed("no such file")
			}
		}
		if seedStoreHas(argv, "create") && seedStoreHas(argv, "-c") {
			r.script = argv[len(argv)-1]
			// Where the seed and the deployed store both answer (qits-4839).
			if strings.Contains(r.script, "store-seed: ") && !seedStoreSubsequence(argv, "--network", "qits-private") {
				t.Errorf("the upload container is not on qits-private: %v", argv)
			}
		}
		if seedStoreHas(argv, "start") {
			return proctest.OK("store-seed: 6 uploaded, 0 already held")
		}
		return proctest.OK("cid")
	})
	r.boot = newBootWith(testConfig(t, map[string]string{"QITS_DOMAIN": domain,
		"QITS_PUBLIC_IP": "203.0.113.7"}), testRunLog(t), runner, r.http)
	r.boot.connectPostgres = testPostgres{}.connect
	r.boot.State.BootstrapSecret = "boot"
	r.boot.State.SrcDir = filepath.Join(temp, "src")
	if err := os.MkdirAll(r.boot.State.SrcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// The modules' repositories are looked up among the wrapper's submodules.
	gitmodules, err := os.ReadFile("../estate/testdata/estate/.gitmodules.fixture")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(temp, ".gitmodules"), gitmodules, 0o644); err != nil {
		t.Fatal(err)
	}
	r.boot.State.WrapperDir = temp
	r.boot.deriveEstateFrom(estate.Fixture("../estate/testdata/estate"))
	r.repository("events-goservice", "2026.1220.101", map[string]string{"golden-masters/a.json": "{}\n",
		"main.go": "package main\n"})
	r.repository("integrations-golib", "2026.1220.102", map[string]string{
		"go.mod":           "module qits.qits-dev.eu/qits-integrations-golib\n",
		"lib.go":           "package lib\n",
		"contracts/go.mod": "module qits.qits-dev.eu/qits-integrations-golib/contracts\n",
		"contracts/c.go":   "package contracts\n",
		"testdata/go.mod":  "module x\nrequire qits.qits-dev.eu/qits-none v0.20261220.1\n"})
	return r
}

// seedStorePlatform is the idp that commissions the publishing credential, and the deployer's
// settings door.
type seedStorePlatform struct {
	settings map[string]string
}

func (p *seedStorePlatform) Get(context.Context, string, map[string]string) api.Response {
	return api.Response{Status: 200, Body: ""}
}
func (p *seedStorePlatform) Head(context.Context, string, map[string]string) api.Response {
	return api.Response{Status: 200, Body: ""}
}
func (p *seedStorePlatform) Delete(context.Context, string, map[string]string) api.Response {
	return api.Response{Status: 204}
}
func (p *seedStorePlatform) PostForm(context.Context, string, string, string, map[string]string) api.Response {
	return api.Response{Status: 200, Body: `{"access_token":"minted","expires_in":3600}`}
}
func (p *seedStorePlatform) PostJSON(context.Context, string, string, map[string]string) api.Response {
	return api.Response{Status: 201, Body: `{"clientId":"dyn-publish","secret":"issued"}`}
}
func (p *seedStorePlatform) PatchJSON(context.Context, string, string, map[string]string) api.Response {
	return api.Response{Status: 200, Body: "{}"}
}
func (p *seedStorePlatform) PutJSON(_ context.Context, url, json string, _ map[string]string) api.Response {
	p.settings[url[strings.Index(url, "/settings/")+len("/settings/"):]] = json
	return api.Response{Status: 200, Body: "{}"}
}
func (p *seedStorePlatform) PutFile(context.Context, string, string, time.Duration, map[string]string) api.Response {
	return api.Response{Status: 200, Body: "{}"}
}

func (r *seedStoreRun) seed() {
	r.t.Helper()
	if err := newSeedPhases(r.boot).storeSeed().Action(context.Background(), r.rec); err != nil {
		r.t.Fatalf("store-seed: %v\n%s", err, strings.Join(r.rec.logs, "\n"))
	}
}

func (r *seedStoreRun) note() string {
	if len(r.rec.notes) == 0 {
		return ""
	}
	return r.rec.notes[len(r.rec.notes)-1]
}

func (r *seedStoreRun) warned() []string {
	var warned []string
	for _, line := range r.rec.logs {
		if strings.HasPrefix(line, "!!") {
			warned = append(warned, line)
		}
	}
	return warned
}

func (r *seedStoreRun) sentKeys() []string {
	keys := make([]string, 0, len(r.sent))
	for key := range r.sent {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// repository is one more released commit on main of a checkout.
func (r *seedStoreRun) repository(name, release string, files map[string]string) {
	r.t.Helper()
	repo := r.boot.State.RepoDir(name)
	for path, content := range files {
		target := filepath.Join(repo, path)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
			r.t.Fatal(err)
		}
	}
	r.git(name, "init", "-q", "-b", "main")
	r.git(name, "add", ".")
	r.commit(name)
	r.git(name, "tag", release)
}

func (r *seedStoreRun) commit(name string) {
	r.git(name, "-c", "user.name=t", "-c", "user.email=t@example.org", "commit", "-qm", "x")
}

func (r *seedStoreRun) git(name string, arguments ...string) string {
	r.t.Helper()
	command := exec.Command("git", append([]string{"-C", r.boot.State.RepoDir(name)}, arguments...)...)
	out, err := command.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", arguments, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *seedStoreRun) deleteCheckouts() {
	r.t.Helper()
	entries, err := os.ReadDir(r.boot.State.SrcDir)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(r.boot.State.SrcDir, entry.Name())); err != nil {
			r.t.Fatal(err)
		}
	}
}

func seedStoreHas(argv []string, word string) bool {
	for _, a := range argv {
		if a == word {
			return true
		}
	}
	return false
}

func seedStoreSubsequence(argv []string, words ...string) bool {
	at := 0
	for _, a := range argv {
		if at < len(words) && a == words[at] {
			at++
		}
	}
	return at == len(words)
}

func seedStoreFiles(t *testing.T, directory string) map[string]string {
	files := map[string]string{}
	err := filepath.Walk(directory, func(path string, info os.FileInfo, err error) error {
		if err != nil || !info.Mode().IsRegular() {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		relative, _ := filepath.Rel(directory, path)
		files[relative] = string(content)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// Golden masters, a library and the module in its subdirectory, each a .mod and a .zip at the
// path the store serves it from, hashing to what the consumer's go.sum says. The library's zip
// leaves the nested module out, and testdata pins nothing.
func TestStoreSeedEveryPinnedModuleIsPackedAsItsGoSumHoldsIt(t *testing.T) {
	r := seedStoreBoot(t)
	r.repository("idp", "2026.1220.103", map[string]string{"go.mod": seedStoreRequires, "go.sum": seedStoreSums})

	r.seed()

	if !strings.HasSuffix(r.note(), "; Go modules: 6 uploaded, 0 already held; npm packages: none") {
		t.Fatalf("note %q\n%s", r.note(), strings.Join(r.rec.logs, "\n"))
	}
	want := []string{
		seedStoreQits + "qits-events-golden-masters/@v/v0.20261220.101.mod",
		seedStoreQits + "qits-events-golden-masters/@v/v0.20261220.101.zip",
		seedStoreQits + "qits-integrations-golib/@v/v0.20261220.102.mod",
		seedStoreQits + "qits-integrations-golib/@v/v0.20261220.102.zip",
		seedStoreQits + "qits-integrations-golib/contracts/@v/v0.20261220.102.mod",
		seedStoreQits + "qits-integrations-golib/contracts/@v/v0.20261220.102.zip",
	}
	if got := r.sentKeys(); !reflect.DeepEqual(got, want) {
		t.Fatalf("sent %v", got)
	}
	if warned := r.warned(); len(warned) > 0 {
		t.Fatalf("warned %v", warned)
	}
	if !strings.Contains(r.script, "/artifacts/go/go'\n") {
		t.Fatalf("script %q", r.script)
	}
	if _, err := os.Stat(filepath.Join(r.boot.State.SrcDir, ".exports/go-modules")); !os.IsNotExist(err) {
		t.Fatalf("the staged modules are left behind: %v", err)
	}
}

// What nobody provides is named with who pins it, and the boot goes on with the rest.
func TestStoreSeedAModuleNobodyProvidesIsNamedAndNotSent(t *testing.T) {
	r := seedStoreBoot(t)
	gone := seedStoreQits + "qits-integrations-golib v0.20261221.1"
	retired := seedStoreQits + "qits-gone-golden-masters v0.20261220.1"
	r.repository("idp", "2026.1220.103", map[string]string{"go.mod": seedStoreRequires,
		"go.sum": strings.ReplaceAll(seedStoreSums, "OFUQ", "AAAA") + gone + "/go.mod h1:x=\n" +
			retired + " h1:y=\n"})

	r.seed()

	sent := r.sentKeys()
	if len(sent) != 4 {
		t.Fatalf("sent %v", sent)
	}
	for _, file := range sent {
		if strings.Contains(file, "golden-masters") {
			t.Fatalf("sent %v", sent)
		}
	}
	warned := r.warned()
	if len(warned) != 3 {
		t.Fatalf("warned %v", warned)
	}
	for _, line := range warned {
		if !strings.HasSuffix(line, "(pinned by qits-idp-goservice/go.mod)") {
			t.Fatalf("not named with who pins it: %q", line)
		}
	}
	for _, wanted := range [][2]string{{gone, "has neither the tag 2026.1221.1"},
		{retired, "which this boot does not clone"},
		{"qits-events-golden-masters", "the go.sum of qits-idp-goservice/go.mod wants"}} {
		if !seedStoreAny(warned, wanted[0], wanted[1]) {
			t.Errorf("no warning holds %q and %q: %v", wanted[0], wanted[1], warned)
		}
	}
}

func seedStoreAny(lines []string, parts ...string) bool {
	for _, line := range lines {
		all := true
		for _, part := range parts {
			all = all && strings.Contains(line, part)
		}
		if all {
			return true
		}
	}
	return false
}

// Two prefixes stop the boot with the files of each, whether a name or a pin carries one.
func TestStoreSeedFilesThatDisagreeOnThePrefixStopTheBootByName(t *testing.T) {
	r := seedStoreBoot(t)
	r.repository("idp", "2026.1220.103", map[string]string{"go.mod": "module qits.example.org/qits-idp\n"})
	r.repository("projects-goservice", "2026.1220.104", map[string]string{
		"go.mod": "module qits.qits-dev.eu/qits-projects-goservice\n",
		"go.sum": "qits.example.net/qits-x v0.20261220.1/go.mod h1:x=\n"})

	_, err := r.boot.SourceNames(context.Background())
	if err == nil {
		t.Fatal("no refusal")
	}
	for _, part := range []string{"qits.example.org in qits-idp-goservice/go.mod;",
		"qits.example.net in qits-projects-goservice/go.mod;"} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("%q lacks %q", err, part)
		}
	}
	if end := "qits.qits-dev.eu in qits-integrations-golib/contracts/go.mod, " +
		"qits-integrations-golib/go.mod, qits-projects-goservice/go.mod"; !strings.HasSuffix(err.Error(), end) {
		t.Errorf("%q does not end with %q", err, end)
	}
}

// Sources without a platform module, and a prefix the services refuse, stop the boot.
func TestStoreSeedSourcesThatNameNoUsablePrefixStopTheBoot(t *testing.T) {
	cases := []struct {
		name  string // Java test
		goMod string // the idp's go.mod, "" for no checkout at all
		wants []string
	}{
		{"sourcesWithoutAPlatformModuleStopTheBoot", "", []string{"no go.mod", "qits.<domain>/<repository>"}},
		// The three services refuse to start on a prefix of another shape.
		{"aPrefixTheServicesRefuseStopsTheBoot", "module qits.Example.org/qits-idp\n", []string{"'qits.Example.org'"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := seedStoreBoot(t)
			r.deleteCheckouts()
			if c.goMod != "" {
				r.repository("idp", "2026.1220.103", map[string]string{"go.mod": c.goMod})
			}
			_, err := r.boot.SourceNames(context.Background())
			if err == nil {
				t.Fatal("no refusal")
			}
			for _, want := range c.wants {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%q lacks %q", err, want)
				}
			}
		})
	}
}

// seedStoreUpload runs the upload of four files, two of them held, against a fake curl, and
// answers the urls it sent to.
func seedStoreUpload(t *testing.T, names ...string) []string {
	t.Helper()
	temp := t.TempDir()
	staged := filepath.Join(temp, "staged")
	for _, file := range names {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(staged, file)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(staged, file), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	log := filepath.Join(temp, "curl.log")
	bin := seedStoreFakeCurl(t, temp, `#!/bin/sh
for a in "$@"; do url=$a; done
case "$*" in
  *" -I "*) case "$url" in */held/*) printf 200 ;; *) printf 404 ;; esac ;;
  *) echo "$url" >> `+log+` ;;
esac
`)
	script, err := seedStagedStoreSeedScript("https://store/go/go", "Bearer t")
	if err != nil {
		t.Fatal(err)
	}
	script = strings.ReplaceAll(script, "/tmp/", temp+"/")
	script = strings.ReplaceAll(script, "cd "+SeedStagedStoreSeedDir+"\n", "cd "+staged+"\n")
	out := seedStoreSh(t, bin, script)
	if !strings.Contains(out, "store-seed: 2 uploaded, 2 already held") {
		t.Fatalf("out %q", out)
	}
	content, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(content), "\n"), "\n")
}

func seedStoreFakeCurl(t *testing.T, temp, body string) string {
	t.Helper()
	bin := filepath.Join(temp, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "curl"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// seedStoreSh runs a script with bin first on PATH, failing the test unless it exits 0.
func seedStoreSh(t *testing.T, bin, script string) string {
	t.Helper()
	command := exec.Command("sh", "-c", script)
	if bin != "" {
		command.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	}
	out, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return string(out)
}

// The script, run against a fake curl: a held file is left alone, so a rerun is harmless. And an
// npm package is asked for as its tarball and published at its name.
func TestStoreSeedTheUploadLeavesWhatTheStoreHolds(t *testing.T) {
	cases := []struct {
		name  string
		files []string
		want  []string
	}{
		{"theUploadLeavesWhatTheStoreHolds",
			[]string{"held/@v/v1.mod", "held/@v/v1.zip", "b/@v/v1.mod", "b/@v/v1.zip"},
			[]string{"https://store/go/go/b/@v/v1.mod", "https://store/go/go/b/@v/v1.zip"}},
		{"anNpmPackageIsPublishedAtItsName",
			[]string{"@qits/held/-/held-1.tgz", "@qits/held/-/x-1.tgz", "@qits/b/-/b-1.tgz", "@qits/b/-/b-2.tgz"},
			[]string{"https://store/go/go/@qits/b", "https://store/go/go/@qits/b"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := seedStoreUpload(t, c.files...); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("sent to %v", got)
			}
		})
	}
	if _, err := seedStagedStoreSeedScript("https://store/go/go", ""); err == nil ||
		!strings.Contains(err.Error(), "never published to bare") {
		t.Fatalf("a bare upload: %v", err)
	}
}

const seedStoreMaven = "http://prod-qits-artifacts-goservice:8080/artifacts/maven/maven"

// THE STORE SEED UPLOADS THE SUBTREE UNDER THE BEARER, PREEMPTIVELY, ON EVERY REQUEST. Asked for
// first with a HEAD, so a coordinate the store holds is never written again (immutable release
// paths answer different bytes with a 403); metadata never sent (the store derives it and discards
// a client's); checksums with their file; poms last. Java: SeedPhasesTest.
func TestStoreSeedTheStoreSeedScriptUploadsTheSubtreeUnderTheBearer(t *testing.T) {
	script, err := seedStoreSeedScript(seedStoreMaven, "Bearer publish-token")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(script, "set -eu\n") {
		t.Fatalf("script %q", script)
	}
	for _, part := range []string{
		"base='" + seedStoreMaven + "'\n",
		"cat > /tmp/auth <<'AUTH'\nAuthorization: Bearer publish-token\nAUTH\n",
		"cd /repo\n",
		"find eu/wohlben/qits -type f ! -name 'maven-metadata*'",
		"! -name '*.sha1'",
		"find eu/wohlben/qits -type f -name '*.pom' | sort >> /tmp/files",
		// Every request presents the header file: the HEAD and each PUT.
		"-I -H @/tmp/auth \"$base/$f\"",
		"-T \"$1\" -H @/tmp/auth \"$base/${1%%/-/*}\"",
		// Held is left alone, absent is uploaded, anything else stops the phase.
		"200) held=$((held + 1)); continue ;;",
		"404) ;;",
		"asking the store for $f answered $code\" >&2; exit 1",
		"for sum in md5 sha1 sha256 sha512; do",
	} {
		if !strings.Contains(script, part) {
			t.Errorf("the script lacks %q", part)
		}
	}
	// The bearer is in the header file and nowhere on a command line.
	if n := strings.Count(script, "publish-token"); n != 1 {
		t.Errorf("the token is on %d lines", n)
	}
	// Non-poms before poms: the pom is what a presence check reads as published.
	if strings.Index(script, "! -name '*.pom' | sort > /tmp/files") >= strings.Index(script, "-name '*.pom' | sort >> /tmp/files") {
		t.Error("the poms are not last")
	}
}

// No credential is no script: the store is never published to bare.
func TestStoreSeedTheStoreSeedRefusesToBuildABareUpload(t *testing.T) {
	for _, authorization := range []string{"", " "} {
		if _, err := seedStoreSeedScript(seedStoreMaven, authorization); err == nil ||
			!strings.Contains(err.Error(), "never published to bare") {
			t.Errorf("%q: %v", authorization, err)
		}
	}
}

// The container: on qits-private, where the seed and the deployed store both answer.
func TestStoreSeedTheStoreSeedContainerReadsTheVolumeOnQitsPrivate(t *testing.T) {
	create, err := seedStoreSeedCommand(seedStoreMaven, "Bearer t")
	if err != nil {
		t.Fatal(err)
	}
	if !seedStoreSubsequence(create, "docker", "create", "--network", "qits-private") ||
		!seedStoreSubsequence(create, "-v", "qits-maven-seed:/repo:ro") || seedStoreHas(create, "qits-maven-cache:/cache") {
		t.Fatalf("create %v", create)
	}
	script, _ := seedStoreSeedScript(seedStoreMaven, "Bearer t")
	if create[len(create)-1] != script {
		t.Fatalf("the last word is not the script: %q", create[len(create)-1])
	}
}

// THE SCRIPT, RUN. A fake curl answers HEAD 200 for one held jar and 404 for the rest: the held one
// and its checksum are not PUT, the absent ones are — with their checksums, poms last — and
// metadata is never sent.
func TestStoreSeedTheStoreSeedScriptSkipsHeldFilesAndUploadsTheRest(t *testing.T) {
	temp := t.TempDir()
	write := func(path, content string) {
		full := filepath.Join(temp, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("repo/eu/wohlben/qits/qits-a/1/qits-a-1.jar", "a")
	write("repo/eu/wohlben/qits/qits-a/1/qits-a-1.jar.sha1", "s")
	write("repo/eu/wohlben/qits/qits-a/1/qits-a-1.pom", "p")
	write("repo/eu/wohlben/qits/qits-a/1/qits-a-1.pom.md5", "m")
	write("repo/eu/wohlben/qits/qits-a/maven-metadata.xml", "x")
	write("repo/eu/wohlben/qits/qits-b/2/qits-b-2.jar", "b")
	write("repo/eu/wohlben/qits/qits-b/2/qits-b-2.jar.sha1", "s")
	log := filepath.Join(temp, "curl.log")
	bin := seedStoreFakeCurl(t, temp, `#!/bin/sh
url=""; put=""; head=""
for a in "$@"; do
  case "$a" in http*) url="$a" ;; -I) head=1 ;; esac
done
prev=""
for a in "$@"; do [ "$prev" = "-T" ] && put="$a"; prev="$a"; done
if [ -n "$head" ]; then
  echo "HEAD $url" >> `+log+`
  case "$url" in *qits-b-2.jar) printf 200 ;; *) printf 404 ;; esac
else
  echo "PUT $put" >> `+log+`
fi
`)
	script, err := seedStoreSeedScript(seedStoreMaven, "Bearer t")
	if err != nil {
		t.Fatal(err)
	}
	script = strings.ReplaceAll(script, "/tmp/", temp+"/")
	script = strings.ReplaceAll(script, "cd /repo\n", "cd "+filepath.Join(temp, "repo")+"\n")

	out := seedStoreSh(t, bin, script)

	if !strings.Contains(out, "store-seed: 2 uploaded, 1 already held") {
		t.Fatalf("out %q", out)
	}
	content, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var puts []string
	for _, line := range strings.Split(string(content), "\n") {
		if strings.HasPrefix(line, "PUT ") {
			puts = append(puts, line)
		}
	}
	want := []string{
		"PUT eu/wohlben/qits/qits-a/1/qits-a-1.jar",
		"PUT eu/wohlben/qits/qits-a/1/qits-a-1.jar.sha1",
		"PUT eu/wohlben/qits/qits-a/1/qits-a-1.pom",
		"PUT eu/wohlben/qits/qits-a/1/qits-a-1.pom.md5",
	}
	if !reflect.DeepEqual(puts, want) {
		t.Fatalf("puts %v", puts)
	}
	if strings.Contains(string(content), "maven-metadata") {
		t.Fatal("metadata was sent")
	}
}

// An empty volume is said, not failed: there is nothing to upload.
func TestStoreSeedTheStoreSeedScriptSaysSoWhenTheVolumeIsEmpty(t *testing.T) {
	temp := t.TempDir()
	empty := filepath.Join(temp, "empty")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	script, err := seedStoreSeedScript(seedStoreMaven, "Bearer t")
	if err != nil {
		t.Fatal(err)
	}
	script = strings.ReplaceAll(script, "/tmp/", temp+"/")
	script = strings.ReplaceAll(script, "cd /repo\n", "cd "+empty+"\n")

	if out := seedStoreSh(t, "", script); !strings.Contains(out, SeedStoreSeedEmpty) {
		t.Fatalf("out %q", out)
	}
}
