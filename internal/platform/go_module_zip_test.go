package platform

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// The Java GoModuleZip has no test of its own: SeedSiblingsTest compares its sums with the
// consumers' go.sum. These hold the Go port to the go command's own sums and to the packing
// rules.

// goModuleZipTestArchive writes files as git archive --format=zip lays them out: no prefix.
func goModuleZipTestArchive(t *testing.T, files map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "archive.zip")
	var out bytes.Buffer
	writer := zip.NewWriter(&out)
	for _, name := range goModuleZipSorted(goModuleZipTestBytes(files)) {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(files[name])); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func goModuleZipTestBytes(files map[string]string) map[string][]byte {
	out := map[string][]byte{}
	for name, content := range files {
		out[name] = []byte(content)
	}
	return out
}

// The h1: sums are the go command's: gopkg.in/yaml.v3 v3.0.1, repacked out of the module cache
// the way git archive lays a module out, sums to what this module's own go.sum holds for it.
func TestGoModuleZipTheSumsAreTheGoCommands(t *testing.T) {
	cache, err := exec.Command("go", "env", "GOMODCACHE").Output()
	if err != nil {
		t.Skip("no go command:", err)
	}
	published := filepath.Join(strings.TrimSpace(string(cache)), "cache/download/gopkg.in/yaml.v3/@v/v3.0.1.zip")
	reader, err := zip.OpenReader(published)
	if err != nil {
		t.Skip("gopkg.in/yaml.v3 v3.0.1 is not in the module cache:", err)
	}
	defer reader.Close()
	files := map[string]string{}
	for _, entry := range reader.File {
		in, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(in)
		in.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[strings.TrimPrefix(entry.Name, "gopkg.in/yaml.v3@v3.0.1/")] = string(content)
	}

	packed, err := PackGoModuleZip(model.GoModule{Path: "gopkg.in/yaml.v3", Version: "v3.0.1",
		Repository: "yaml.v3"}, goModuleZipTestArchive(t, files))
	if err != nil {
		t.Fatal(err)
	}

	if got, want := packed.Sums(), (model.GoSums{Zip: "h1:fxVm/GzAzEWqLHuvctI91KS9hhNmmWOoWu0XTYJS7CA=",
		GoMod: "h1:K4uyk7z7BCEPqu6E+C64Yfv1cQ7kz7rIZviUmN+EgEM="}); got != want {
		t.Errorf("sums = %+v, want %+v", got, want)
	}
	if got := packed.StorePath(); got != "gopkg.in/yaml.v3/@v/v3.0.1." {
		t.Error(got)
	}
}

// A module in a directory is that directory: a nested module and a vendored package are no part
// of it, and the zip names every file under path@version/, the same bytes every time.
func TestGoModuleZipAModuleIsItsDirectoryLessNestedModulesAndVendor(t *testing.T) {
	module := model.GoModule{Path: "qits.example.org/qits-x-golib/sub", Version: "v0.20261204.1",
		Repository: "qits-x-golib", Dir: "/sub"}
	archive := goModuleZipTestArchive(t, map[string]string{
		"go.mod":                 "module qits.example.org/qits-x-golib\n",
		"sub/go.mod":             "module qits.example.org/qits-x-golib/sub\n",
		"sub/a.go":               "package sub\n",
		"sub/inner/go.mod":       "module qits.example.org/qits-x-golib/sub/inner\n",
		"sub/inner/b.go":         "package inner\n",
		"sub/vendor/x/y/c.go":    "package y\n",
		"sub/vendor/modules.txt": "",
	})

	packed, err := PackGoModuleZip(module, archive)
	if err != nil {
		t.Fatal(err)
	}

	var names []string
	for name := range packed.Files {
		names = append(names, name)
	}
	slices.Sort(names)
	if want := []string{"a.go", "go.mod", "vendor/modules.txt"}; !slices.Equal(names, want) {
		t.Errorf("files = %v, want %v", names, want)
	}
	if string(packed.GoMod) != "module qits.example.org/qits-x-golib/sub\n" {
		t.Errorf("go.mod = %q", packed.GoMod)
	}
	first, err := packed.Zip()
	if err != nil {
		t.Fatal(err)
	}
	second, _ := packed.Zip()
	if !bytes.Equal(first, second) {
		t.Error("the same files are not the same bytes")
	}
	reader, err := zip.NewReader(bytes.NewReader(first), int64(len(first)))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range reader.File {
		if !strings.HasPrefix(entry.Name, "qits.example.org/qits-x-golib/sub@v0.20261204.1/") {
			t.Errorf("entry %s", entry.Name)
		}
	}
}

// A golden-masters module is what qits-release publishes: the whole archive (the provider's tree
// at its release) with the packager's go.mod and goldenmasters.go; and a module without a go.mod
// is refused.
func TestGoModuleZipAGoldenMastersModuleIsPackedAsThePackagerPublishesIt(t *testing.T) {
	module := model.GoModule{Path: "qits.wohlben.eu/qits-idp-golden-masters", Version: "v0.20261205.183906",
		Repository: "qits-idp-golden-masters"}
	packed, err := PackGoModuleZip(module, goModuleZipTestArchive(t, map[string]string{
		"golden-masters/a.json": "{}",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if string(packed.Files["go.mod"]) != model.GoldenMastersGoMod(module.Path) ||
		string(packed.Files["goldenmasters.go"]) != model.GoldenMastersSource(module) ||
		string(packed.Files["golden-masters/a.json"]) != "{}" {
		t.Errorf("files = %v", packed.Files)
	}

	_, err = PackGoModuleZip(model.GoModule{Path: "qits.example.org/qits-x-golib/sub", Version: "v0.20261204.1",
		Repository: "qits-x-golib", Dir: "/sub"}, goModuleZipTestArchive(t, map[string]string{"sub/a.go": ""}))
	if err == nil || err.Error() != "its release has no sub/go.mod" {
		t.Errorf("err = %v", err)
	}
}

// An archive without the module is a refusal, the Java's IllegalStateException; one that cannot be
// read is any other error, the Java's IOException.
func TestPackGoModuleZipPartsARefusalFromAnUnreadableArchive(t *testing.T) {
	module := model.GoModule{Path: "qits.qits-dev.eu/qits-integrations-golib", Version: "v0.20261220.102",
		Repository: "qits-integrations-golib"}
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.zip")
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	entry, _ := w.Create("lib.go")
	_, _ = entry.Write([]byte("package lib\n"))
	_ = w.Close()
	if err := os.WriteFile(empty, out.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	var refusal *GoModuleZipRefusal
	if _, err := PackGoModuleZip(module, empty); !errors.As(err, &refusal) || err.Error() != "its release has no go.mod" {
		t.Errorf("no go.mod: %v", err)
	}
	garbage := filepath.Join(dir, "garbage.zip")
	if err := os.WriteFile(garbage, []byte("no zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := PackGoModuleZip(module, garbage); err == nil || errors.As(err, &refusal) {
		t.Errorf("unreadable: %v", err)
	}
}
