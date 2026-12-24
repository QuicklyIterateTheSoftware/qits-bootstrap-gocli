package model

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The platform's Go modules a Go seed image resolves (qits-3155): GoSeedTest.

func mustGoModules(t *testing.T, goMod string) []GoModule {
	t.Helper()
	modules, err := GoModules(goMod)
	if err != nil {
		t.Fatal(err)
	}
	return modules
}

// Every platform module the go.mod requires, direct or indirect, found by its shape and never by
// this run's domain; third-party modules are none of the seed's business.
func TestGoSeedThePlatformModulesAreFoundByTheirShape(t *testing.T) {
	modules := mustGoModules(t, `module qits.example.org/qits-githost-goservice

go 1.27.0

require qits.example.org/qits-eventstream-golib v0.20261204.201138

require (
	github.com/jackc/pgx/v5 v5.13.0
	qits.example.org/qits-integrations-golib/contracts v0.20260905.81632 // indirect
	qits.example.org/qits-eventstream-golib v0.20261204.201138
)
`)
	want := []GoModule{
		{"qits.example.org/qits-eventstream-golib", "v0.20261204.201138", "qits-eventstream-golib", ""},
		{"qits.example.org/qits-integrations-golib/contracts", "v0.20260905.81632", "qits-integrations-golib", "/contracts"},
	}
	if !reflect.DeepEqual(modules, want) {
		t.Fatalf("modules = %v", modules)
	}
	if got := goseedText(modules[1].Release()); got != "2026.905.81632" {
		t.Errorf("release = %s", got)
	}
	if got := goseedText(modules[1].Tree()); got != "go/qits-integrations-golib@2026.905.81632" {
		t.Errorf("tree = %s", got)
	}
	if got := goseedText(modules[1].Seen("/qits-m2")); got != "/qits-m2/go/qits-integrations-golib@2026.905.81632/contracts" {
		t.Errorf("seen = %s", got)
	}
}

// A module the go.mod replaces with a directory of its own is not downloaded (qits-4819).
func TestGoSeedALocallyReplacedModuleIsNoPin(t *testing.T) {
	modules := mustGoModules(t, `module qits.example.org/qits-gateway-service/contracts

require (
	qits.example.org/qits-gateway-service v0.0.0
	qits.example.org/qits-integrations-golib v0.20260905.81632
)

replace qits.example.org/qits-gateway-service => ../
`)
	if len(modules) != 1 || modules[0].Repository != "qits-integrations-golib" {
		t.Fatalf("modules = %v", modules)
	}
}

// What a build downloads is more than its go.mod requires (qits-4819): go.sum also names the
// older versions whose go.mod alone the module graph reads.
func TestGoSeedThePinsAreWhatGoModAndGoSumName(t *testing.T) {
	pins := GoPins(`module qits.example.org/qits-dns-service

require qits.example.org/qits-system-golib v0.20261223.24612
`, `github.com/jackc/pgx/v5 v5.13.0 h1:third=
qits.example.org/qits-system-golib v0.20261222.232125/go.mod h1:oldmod=
qits.example.org/qits-system-golib v0.20261223.24612 h1:zip=
qits.example.org/qits-system-golib v0.20261223.24612/go.mod h1:mod=
`)
	if len(pins) != 2 {
		t.Fatalf("pins = %v", pins)
	}
	sums := map[GoSums]bool{}
	releases := map[string]bool{}
	for _, pin := range pins {
		sums[pin.Sums] = true
		releases[goseedText(pin.Module.Release())] = true
	}
	if !sums[GoSums{"h1:zip=", "h1:mod="}] || !sums[GoSums{"", "h1:oldmod="}] {
		t.Errorf("sums = %v", sums)
	}
	if !releases["2026.1223.24612"] || !releases["2026.1222.232125"] {
		t.Errorf("releases = %v", releases)
	}
}

// The owner ruling's mapping, backwards: month and day padded, the time not.
func TestGoSeedAGoVersionNamesItsCalverRelease(t *testing.T) {
	for goVersion, want := range map[string]string{
		"v0.20261204.81632": "2026.1204.81632",
		"v0.20260905.1":     "2026.905.1",
	} {
		if got, err := Calver(goVersion); err != nil || got != want {
			t.Errorf("Calver(%s) = %s, %v", goVersion, got, err)
		}
	}
	if _, err := Calver("v1.2.3"); err == nil || !strings.Contains(err.Error(), "v0.YYYYMMDD") {
		t.Errorf("Calver(v1.2.3) = %v", err)
	}
	if _, err := GoModules("require qits.example.org/qits-x v1.2.3\n"); err == nil {
		t.Error("a platform module at no platform release is refused")
	}
	if got := ReleaseOrSelf("v1.2.3"); got != "v1.2.3" {
		t.Errorf("ReleaseOrSelf = %s", got)
	}
}

// A golden-masters module is packed from its provider (qits-3256): qits-dns and the Go git host
// pin qits-events-golden-masters and qits-idp-golden-masters, which no repository is called. The
// provider is the model name the coordinate names, as for the maven coordinate; a library module
// has none.
func TestGoSeedAGoldenMastersModulesSourceIsItsProvider(t *testing.T) {
	modules := mustGoModules(t, `module qits.wohlben.eu/qits-dns-service

require (
	qits.wohlben.eu/qits-events-golden-masters v0.20261205.183202
	qits.wohlben.eu/qits-eventstream-golib v0.20261207.115706
)
`)
	if provider, ok := GoldenMastersProvider(modules[0]); !ok || provider != "events" {
		t.Errorf("provider = %s, %v", provider, ok)
	}
	if _, ok := GoldenMastersProvider(modules[1]); ok {
		t.Error("a library module has no provider")
	}
	if got := goseedText(modules[0].Tree()); got != "go/qits-events-golden-masters@2026.1205.183202" {
		t.Errorf("tree = %s", got)
	}
}

// The copy script: a library is its release tree; a golden-masters module is what qits-release
// publishes — go.mod, the goldenmasters package that embeds the tree, and the provider's
// golden-masters/, which must be there.
func TestGoSeedAGoldenMastersModuleIsBuiltTheWayThePackagerPublishesIt(t *testing.T) {
	modules := mustGoModules(t, "require qits.wohlben.eu/qits-idp-golden-masters v0.20261205.183906\n"+
		"require qits.wohlben.eu/qits-integrations-golib v0.20261207.115625\n")

	golden := goseedText(InstallScript(modules[0], "/staged"))
	tree := "/repo/go/qits-idp-golden-masters@2026.1205.183906"
	for _, want := range []string{
		"rm -rf " + tree + "\n",
		"test -d /staged/golden-masters || { echo " +
			"'qits.wohlben.eu/qits-idp-golden-masters v0.20261205.183906: the release" +
			" of its provider has no golden-masters/' >&2; exit 1; }\n",
		"cp -a /staged/golden-masters " + tree + "/golden-masters\n",
		"cat > " + tree + "/go.mod <<'QITS_GO_EOF'\n" +
			"module qits.wohlben.eu/qits-idp-golden-masters\n\ngo 1.18\nQITS_GO_EOF\n",
		"cat > " + tree + "/goldenmasters.go <<'QITS_GO_EOF'\n",
		"package goldenmasters\n",
		"//go:embed all:golden-masters\nvar FS embed.FS\nQITS_GO_EOF\n",
	} {
		if !strings.Contains(golden, want) {
			t.Errorf("the script lacks %q:\n%s", want, golden)
		}
	}
	if got := goseedText(InstallScript(modules[1], "/staged")); got != "rm -rf /repo/go/qits-integrations-golib@2026.1207.115625\n"+
		"cp -a /staged /repo/go/qits-integrations-golib@2026.1207.115625\n" {
		t.Errorf("library script = %q", got)
	}
}

// The script runs, two golden-masters modules in a row: a quote in one module's lines must not
// swallow the next module (it did once, through an apostrophe in the refusal).
func TestGoSeedTheCopyScriptInstallsEveryModule(t *testing.T) {
	dir := t.TempDir()
	modules := mustGoModules(t, "require qits.wohlben.eu/qits-events-golden-masters v0.20261205.183202\n"+
		"require qits.wohlben.eu/qits-idp-golden-masters v0.20261205.183906\n")
	script := "set -eu\n"
	for _, module := range modules {
		staged := filepath.Join(dir, "staged-"+module.Repository)
		if err := os.MkdirAll(filepath.Join(staged, "golden-masters"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(staged, "golden-masters/a.json"), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		script += goseedText(InstallScript(module, staged))
	}
	output, err := exec.Command("sh", "-c",
		strings.ReplaceAll(script, "/repo/", filepath.Join(dir, "repo")+"/")).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	for _, module := range modules {
		tree := filepath.Join(dir, "repo", goseedText(module.Tree()))
		goMod, err := os.ReadFile(filepath.Join(tree, "go.mod"))
		if err != nil || string(goMod) != "module "+module.Path+"\n\ngo 1.18\n" {
			t.Errorf("go.mod = %q, %v", goMod, err)
		}
		for _, file := range []string{"goldenmasters.go", "golden-masters/a.json"} {
			if _, err := os.Stat(filepath.Join(tree, file)); err != nil {
				t.Error(err)
			}
		}
	}
}

// A provider release without golden-masters/ stops the copy, naming the module.
func TestGoSeedAProviderWithoutGoldenMastersStopsTheCopy(t *testing.T) {
	dir := t.TempDir()
	module := mustGoModules(t, "require qits.wohlben.eu/qits-idp-golden-masters v0.20261205.183906\n")[0]
	cmd := exec.Command("sh", "-c", "set -eu\n"+strings.ReplaceAll(
		goseedText(InstallScript(module, filepath.Join(dir, "empty"))), "/repo/", filepath.Join(dir, "repo")+"/"))
	output, err := cmd.CombinedOutput()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
		t.Fatalf("exit = %v: %s", err, output)
	}
	if !strings.Contains(string(output), "qits.wohlben.eu/qits-idp-golden-masters v0.20261205.183906: "+
		"the release of its provider has no golden-masters/") {
		t.Errorf("output = %s", output)
	}
}

func TestGoSeedPrefixesAreTheDomainsAGoModSpells(t *testing.T) {
	got := GoPrefixes("module qits.wohlben.eu/qits-dns-service\n\nrequire qits.example.org/qits-system-golib v0.20261223.24612\n", "")
	if !reflect.DeepEqual(got, []string{"qits.example.org", "qits.wohlben.eu"}) {
		t.Errorf("prefixes = %v", got)
	}
	if got := DeclaredModuleName("qits.wohlben.eu/qits-eventstream-golib/outbox"); got != "qits-eventstream-golib/outbox" {
		t.Errorf("declared = %s", got)
	}
}

// goseedText is a text that may fail, as the text itself or the error, so the comparison fails
// naming it.
func goseedText(text string, err error) string {
	if err != nil {
		return "error: " + err.Error()
	}
	return text
}
