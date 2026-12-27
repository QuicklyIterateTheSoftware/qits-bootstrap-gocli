package phases

// THE StoreSeedTest CASES THAT SPAN THE SEED AND THE PIPELINE PHASES: the npm half reads
// npmClosure and buildNpm, the prefix half the seed stack's tokens and
// (*pipelinePhases).deploymentSettings.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

const seedStorePrefixRow = `{"value":"qits.qits-dev.eu","secret":false}`

func (r *seedStoreRun) writeSettings() {
	r.t.Helper()
	r.boot.State.PgSuperuserPassword = "pg"
	if err := newPipelinePhases(r.boot).deploymentSettings().Action(context.Background(), r.rec); err != nil {
		r.t.Fatal(err)
	}
}

// stack is every environment variable of the stack file, as "<service> <name>".
func (r *seedStoreRun) stack() map[string]string {
	r.t.Helper()
	declaration := filepath.Join(r.boot.State.RepoDir(model.Githost), platform.GithostDeclarationPath)
	if err := os.MkdirAll(filepath.Dir(declaration), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(declaration, []byte("resources: postgresql:db, postgresql:eventstream:qits_e, "+
		"idp:client\nvolumes: private:data:/data\n"), 0o644); err != nil {
		r.t.Fatal(err)
	}
	tokens, err := newSeedPhases(r.boot).tokens(context.Background())
	if err != nil {
		r.t.Fatal(err)
	}
	var compose struct {
		Services map[string]struct {
			Environment map[string]any `yaml:"environment"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(platform.ComposeTemplate(tokens)), &compose); err != nil {
		r.t.Fatal(err)
	}
	environment := map[string]string{}
	for name, service := range compose.Services {
		for variable, value := range service.Environment {
			environment[name+" "+variable] = fmt.Sprint(value)
		}
	}
	if len(environment) == 0 {
		r.t.Fatal("the stack has no environment")
	}
	return environment
}

// seedStoreTold is the entries that tell a service a Go module prefix.
func seedStoreTold(places map[string]string) map[string]string {
	told := map[string]string{}
	for place, value := range places {
		if strings.Contains(place, "GO_MODULE_PREFIX") || strings.Contains(place, "GO_PREFIXES") {
			told[place] = value
		}
	}
	return told
}

// ON ANOTHER DOMAIN THAN THE SOURCES', THEIR PREFIX REACHES THE STORE AND EVERY SERVICE THAT HAS TO
// KNOW IT (qits-4823): the seed stack's four, and the deployer's rows of all six.
func TestStoreSeedThePrefixOfTheSourcesReachesEveryServiceOfAnotherDomain(t *testing.T) {
	r := seedStoreBootOn(t, t.TempDir(), "example.org")
	r.repository("idp", "2026.1220.103", map[string]string{"go.mod": seedStoreRequires, "go.sum": seedStoreSums})

	r.seed()
	r.writeSettings()

	if sent := r.sentKeys(); len(sent) != 6 {
		t.Fatalf("sent %v\n%s", sent, strings.Join(r.rec.logs, "\n"))
	}
	for _, file := range r.sentKeys() {
		if !strings.HasPrefix(file, seedStoreQits) {
			t.Fatalf("sent %s", file)
		}
	}
	if warned := r.warned(); len(warned) > 0 {
		t.Fatalf("warned %v", warned)
	}
	if got, want := seedStoreTold(r.stack()), map[string]string{
		"prod-qits-artifacts-goservice QITS_GO_MODULE_PREFIX":  "qits.qits-dev.eu",
		"prod-qits-system-go QITS_GO_MODULE_PREFIX":            "qits.qits-dev.eu",
		"prod-qits-workspaces-goservice QITS_GO_MODULE_PREFIX": "qits.qits-dev.eu",
	}; !reflect.DeepEqual(got, want) {
		t.Errorf("the stack tells %v", got)
	}
	if got, want := seedStoreTold(r.http.settings), map[string]string{
		"qits-artifacts-goservice/prod/QITS_GO_MODULE_PREFIX":                   seedStorePrefixRow,
		"qits-release/prod/QITS_GO_MODULE_PREFIX":                               seedStorePrefixRow,
		"qits-system-go/prod/QITS_GO_MODULE_PREFIX":                             seedStorePrefixRow,
		"qits-workspaces-goservice/prod/QITS_GO_MODULE_PREFIX":                  seedStorePrefixRow,
		"qits-maintenance-goservice/prod/QITS_MAINTENANCE_INTERNAL_GO_PREFIXES": seedStorePrefixRow,
	}; !reflect.DeepEqual(got, want) {
		t.Errorf("the settings tell %v", got)
	}
}

// On the sources' own domain every service derives the prefix, so none is told it.
func TestStoreSeedNobodyIsToldThePrefixOnTheSourcesOwnDomain(t *testing.T) {
	r := seedStoreBoot(t)

	r.writeSettings()

	if len(r.http.settings) == 0 {
		t.Fatal("no settings were written")
	}
	if told := seedStoreTold(r.http.settings); len(told) > 0 {
		t.Errorf("the settings tell %v", told)
	}
	if told := seedStoreTold(r.stack()); len(told) > 0 {
		t.Errorf("the stack tells %v", told)
	}
}

// angular is a release of the library, with its tarball in the volume. Answers the integrity.
func (r *seedStoreRun) angular(version string) string {
	r.t.Helper()
	r.repository("integrations-angular-jslib", version, map[string]string{"pnpm-lock.yaml": "packages:\n",
		"package.json": `{"name":"@qits/angular","version":"` + version + `","license":"MIT"}`})
	tarball := filepath.Join(r.temp, "angular.tgz")
	r.git("integrations-angular-jslib", "archive", "--format=tar.gz", "--prefix=package/", "-o", tarball, version)
	content, err := os.ReadFile(tarball)
	if err != nil {
		r.t.Fatal(err)
	}
	r.volume["qits-angular-"+version+".tgz"] = content
	return platform.NpmIntegrity(content)
}

func seedStoreLock(name, version, integrity string) string {
	return `{"packages":{"":{},"node_modules/@qits/` + name + `":{"version":"` + version +
		`","integrity":"` + integrity + `"}}}`
}

func seedStorePnpmLock(name, version, integrity string) string {
	return "lockfileVersion: '9.0'\n\npackages:\n\n  '@qits/" + name + "@" + version + "':\n    resolution: {integrity: " + integrity + "}\n"
}

// submodule is a checkout whose main records a submodule at webui.
func (r *seedStoreRun) submodule(name, submodule, commit string) {
	r.repository(name, "2026.1222.100", map[string]string{".gitmodules": "[submodule \"" + submodule +
		"\"]\n\tpath = webui\n\turl = ../" + submodule + ".git\n"})
	r.git(name, "update-index", "--add", "--cacheinfo", "160000,"+commit+",webui")
	r.commit(name)
}

// Two versions of one package: main's lock pins one, and the commit a service's submodule stands
// at pins the other. Each is sent as `npm publish` sends it, less the latest tag, and
// qits-landing-app's pin is not: the train does not release it.
func TestStoreSeedEveryPinnedPackageIsSentWithTheIntegrityOfItsLocks(t *testing.T) {
	r := seedStoreBoot(t)
	old := r.angular("2026.1222.191233")
	current := r.angular("2026.1222.200000")
	r.repository("idp-frontend", "2026.1222.1", map[string]string{"package-lock.json": seedStoreLock("angular", "2026.1222.191233", old)})
	pinned := r.git("idp-frontend", "rev-parse", "HEAD")
	r.repository("idp-frontend", "2026.1222.2", map[string]string{"package-lock.json": seedStoreLock("angular", "2026.1222.200000", current)})
	r.submodule("idp", "qits-idp-frontend", pinned)
	r.repository("landing-app", "2026.1222.3", map[string]string{"package-lock.json": seedStoreLock("events-golden-masters", "2026.1220.101", "sha512-x")})

	r.seed()

	if warned := r.warned(); len(warned) > 0 {
		t.Fatalf("warned %v", warned)
	}
	if !strings.HasSuffix(r.note(), "; npm packages: 6 uploaded, 0 already held") {
		t.Fatalf("note %q", r.note())
	}
	if !strings.Contains(r.script, "/artifacts/npm/npm'\n") {
		t.Fatalf("script %q", r.script)
	}
	if got, want := r.sentKeys(), []string{"@qits/angular/-/angular-2026.1222.191233.tgz",
		"@qits/angular/-/angular-2026.1222.200000.tgz"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("sent %v", got)
	}
	var document struct {
		Name     string                     `json:"name"`
		DistTags map[string]json.RawMessage `json:"dist-tags"`
		Versions map[string]struct {
			License string `json:"license"`
			Dist    struct {
				Integrity string `json:"integrity"`
			} `json:"dist"`
		} `json:"versions"`
		Attachments map[string]struct {
			Data string `json:"data"`
		} `json:"_attachments"`
	}
	if err := json.Unmarshal([]byte(r.sent["@qits/angular/-/angular-2026.1222.191233.tgz"]), &document); err != nil {
		t.Fatal(err)
	}
	if document.Name != "@qits/angular" {
		t.Errorf("name %q", document.Name)
	}
	if len(document.DistTags) != 1 || document.DistTags["bootstrap"] == nil {
		t.Errorf("dist-tags %v", document.DistTags)
	}
	version := document.Versions["2026.1222.191233"]
	if version.License != "MIT" || version.Dist.Integrity != old {
		t.Errorf("version %+v", version)
	}
	data, err := base64.StdEncoding.DecodeString(document.Attachments["@qits/angular-2026.1222.191233.tgz"].Data)
	if err != nil || !bytes.Equal(data, r.volume["qits-angular-2026.1222.191233.tgz"]) {
		t.Errorf("the attachment is not the tarball: %v", err)
	}
	if _, err := os.Stat(filepath.Join(r.boot.State.SrcDir, ".exports/npm-packages")); !os.IsNotExist(err) {
		t.Fatalf("the staged packages are left behind: %v", err)
	}
}

// A repository that locks with pnpm pins its packages too (qits-5494). Beside a package-lock.json
// its pnpm-lock.yaml counts for nothing.
func TestStoreSeedAPackageAPnpmLockPinsIsSent(t *testing.T) {
	r := seedStoreBoot(t)
	good := r.angular("2026.1222.1")
	r.angular("2026.1222.2")
	r.repository("idp-frontend", "2026.1222.4", map[string]string{
		"pnpm-lock.yaml":      seedStorePnpmLock("angular", "2026.1222.1", good),
		"a/package-lock.json": seedStoreLock("angular", "2026.1222.1", good),
		"a/pnpm-lock.yaml":    seedStorePnpmLock("gone", "2026.1222.1", good),
		"b/pnpm-lock.yaml":    seedStorePnpmLock("angular", "2026.1222.2", "sha512-other")})

	r.seed()

	if got := r.sentKeys(); !reflect.DeepEqual(got, []string{"@qits/angular/-/angular-2026.1222.1.tgz"}) {
		t.Fatalf("sent %v\n%s", got, strings.Join(r.rec.logs, "\n"))
	}
	if warned := r.warned(); len(warned) != 1 || !seedStoreAny(warned, "qits-idp-frontend/b/pnpm-lock.yaml wants sha512-other") {
		t.Errorf("warned %v", warned)
	}
}

// What nobody provides, or comes out as other bytes, is named with who pins it.
func TestStoreSeedAPackageNobodyProvidesIsNamedAndNotSent(t *testing.T) {
	r := seedStoreBoot(t)
	good := r.angular("2026.1222.1")
	r.angular("2026.1222.2")
	unbuilt := r.angular("2026.1222.3")
	delete(r.volume, "qits-angular-2026.1222.3.tgz")
	r.repository("idp-frontend", "2026.1222.4", map[string]string{
		"package-lock.json":   seedStoreLock("angular", "2026.1222.1", good),
		"a/package-lock.json": seedStoreLock("angular", "2026.1222.2", "sha512-other"),
		"b/package-lock.json": seedStoreLock("angular", "2026.1222.3", unbuilt),
		"c/package-lock.json": seedStoreLock("angular", "2026.1222.9", good),
		"d/package-lock.json": seedStoreLock("gone", "2026.1222.1", good),
		"e/package-lock.json": "{}"})
	r.submodule("idp", "qits-idp-frontend", "1234567890123456789012345678901234567890")

	r.seed()

	if got := r.sentKeys(); !reflect.DeepEqual(got, []string{"@qits/angular/-/angular-2026.1222.1.tgz"}) {
		t.Fatalf("sent %v\n%s", got, strings.Join(r.rec.logs, "\n"))
	}
	warned := r.warned()
	if len(warned) != 6 {
		t.Errorf("warned %d: %v", len(warned), warned)
	}
	for _, wanted := range []string{
		"@qits/angular@2026.1222.2: built from its release it is sha512-",
		"qits-idp-frontend/a/package-lock.json wants sha512-other",
		"@qits/angular@2026.1222.3 is not in qits-npm-seed",
		"@qits/angular@2026.1222.9 (pinned by qits-idp-frontend/c/package-lock.json) cannot",
		"@qits/gone@2026.1222.1 (pinned by qits-idp-frontend/d/package-lock.json) cannot",
		"qits-idp-frontend/e/package-lock.json has no `packages` map",
		"the @qits packages qits-idp-goservice/webui pins: cannot list the files",
	} {
		if !seedStoreAny(warned, wanted) {
			t.Errorf("no warning holds %q", wanted)
		}
	}
}
