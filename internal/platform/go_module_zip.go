package platform

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// GoModuleZip is one platform Go module version as qits-release publishes it (qits-4819): the
// files of internal/publish in qits-release-service, stageGo for a library and stageContract for
// golden masters. A consumer's go.sum holds the sum of the files, not of the zip's own bytes, so a
// zip packed here from the release's source passes for the one the release published, and Sums
// says whether it does.
type GoModuleZip struct {
	Module model.GoModule
	// GoMod is the .mod the store serves.
	GoMod []byte
	// Files is every file of the module, by its path in it.
	Files map[string][]byte
}

// goModuleZipVendor is a vendored package, which is no part of the module.
var goModuleZipVendor = regexp.MustCompile(`^(?:.*/)?vendor/.*/.*$`)

// GoModuleZipRefusal is an archive that does not hold the module: the Java's
// IllegalStateException, which store-seed warns about and passes by. Every other error of
// PackGoModuleZip is the archive unreadable — the Java's IOException — and stops the phase.
type GoModuleZipRefusal struct{ Message string }

func (r *GoModuleZipRefusal) Error() string { return r.Message }

// PackGoModuleZip is the module out of a git archive --format=zip of its directory. It is a
// *GoModuleZipRefusal when the archive does not hold the module, and any other error when it
// cannot be read.
func PackGoModuleZip(module model.GoModule, archive string) (*GoModuleZip, error) {
	_, goldenMasters := model.GoldenMastersProvider(module)
	root := ""
	if !goldenMasters && module.Dir != "" {
		root = module.Dir[1:] + "/"
	}
	reader, err := zip.OpenReader(archive)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	files := map[string][]byte{}
	for _, entry := range reader.File {
		if entry.FileInfo().IsDir() || !strings.HasPrefix(entry.Name, root) {
			continue
		}
		content, err := goModuleZipRead(entry)
		if err != nil {
			return nil, err
		}
		files[entry.Name[len(root):]] = content
	}
	if goldenMasters {
		files["go.mod"] = []byte(model.GoldenMastersGoMod(module.Path))
		files["goldenmasters.go"] = []byte(model.GoldenMastersSource(module))
	} else {
		// A directory with its own go.mod is another module, and a vendored package is no part of
		// this one.
		var nested []string
		for name := range files {
			if strings.HasSuffix(name, "/go.mod") {
				nested = append(nested, name[:len(name)-len("go.mod")])
			}
		}
		for name := range files {
			drop := goModuleZipVendor.MatchString(name)
			for _, dir := range nested {
				drop = drop || strings.HasPrefix(name, dir)
			}
			if drop {
				delete(files, name)
			}
		}
	}
	goMod, ok := files["go.mod"]
	if !ok {
		return nil, &GoModuleZipRefusal{Message: fmt.Sprintf("its release has no %sgo.mod", root)}
	}
	return &GoModuleZip{Module: module, GoMod: goMod, Files: files}, nil
}

func goModuleZipRead(entry *zip.File) ([]byte, error) {
	in, err := entry.Open()
	if err != nil {
		return nil, err
	}
	defer in.Close()
	return io.ReadAll(in)
}

// Sums is what go.sum holds for this version.
func (z *GoModuleZip) Sums() model.GoSums {
	named := map[string][]byte{}
	for name, content := range z.Files {
		named[z.prefix()+name] = content
	}
	return model.GoSums{Zip: goModuleZipHash1(named), GoMod: goModuleZipHash1(map[string][]byte{"go.mod": z.GoMod})}
}

// Zip is the zip. The same files are the same bytes, so a rerun sends what the store already
// holds.
func (z *GoModuleZip) Zip() ([]byte, error) {
	var out bytes.Buffer
	writer := zip.NewWriter(&out)
	for _, name := range goModuleZipSorted(z.Files) {
		header := &zip.FileHeader{Name: z.prefix() + name, Method: zip.Deflate,
			Modified: time.Date(1980, 1, 1, 0, 0, 0, 0, time.Local)}
		entry, err := writer.CreateHeader(header)
		if err != nil {
			return nil, err
		}
		if _, err := entry.Write(z.Files[name]); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// StorePath is where the store serves the version, less the mod or zip at the end.
func (z *GoModuleZip) StorePath() string {
	return z.Module.Path + "/@v/" + z.Module.Version + "."
}

func (z *GoModuleZip) prefix() string {
	return z.Module.Path + "@" + z.Module.Version + "/"
}

// goModuleZipHash1 is Go's h1: sum (golang.org/x/mod/sumdb/dirhash.Hash1).
func goModuleZipHash1(files map[string][]byte) string {
	var lines strings.Builder
	for _, name := range goModuleZipSorted(files) {
		sum := sha256.Sum256(files[name])
		lines.WriteString(hex.EncodeToString(sum[:]) + "  " + name + "\n")
	}
	sum := sha256.Sum256([]byte(lines.String()))
	return "h1:" + base64.StdEncoding.EncodeToString(sum[:])
}

func goModuleZipSorted(files map[string][]byte) []string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
