package estate

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// DirectoryRepositoryFiles is one repository's files as a directory on disk — a working tree, or
// one repository of the testdata/estate fixture — for CheckoutProjectSource.
//
// The working tree, not a commit. order --wrapper <dir> asks what the checkout in front of it
// declares, edits included, and the fixture is a copy of exactly that. The boot itself would read
// the revision it builds (RefRepositoryFiles); this form is for reading a tree a person points
// at.
//
// Paths walks the tree and leaves out .git, node_modules, target and every directory that is a
// nested checkout (it holds a .git of its own): a submodule's files are not its parent's, and the
// manifest reader reads a gitlink only as a gitlink. The gitlinks come from the caller, because a
// directory cannot say which commit its parent records.
//
// A suffix, for the fixture. The estate fixture stores every file as <name>.fixture —
// pom.xml.fixture, never pom.xml — because a recursive grep --include=pom.xml over this
// repository (qits-ci's QA, release and golden-recordings steps run one to decide which -D flags
// to pass) would otherwise read the estate's manifests as this repository's own, and hand
// surefire properties the CLI's strict config refuses. With a suffix, Read adds it and Paths
// lists only files that carry it, with it taken off. (The Go port keeps the suffix so the
// fixture stays a byte-for-byte copy of the Java one, and so go tooling never mistakes a stored
// go.mod for a module of this repository.)
type DirectoryRepositoryFiles struct {
	root     string
	gitlinks func() (map[string]string, error)
	suffix   string

	once  sync.Once
	paths []string
	err   error
}

// FixtureSuffix is what the estate fixture appends to every file it stores.
const FixtureSuffix = ".fixture"

// skippedDirectories are directories that are never a repository's own declarations.
var skippedDirectories = map[string]bool{".git": true, "node_modules": true, "target": true}

// NewDirectoryRepositoryFiles is a directory read under its files' own names when suffix is
// empty, or under their names less suffix (FixtureSuffix for the estate fixture). gitlinks maps
// submodule path to recorded sha and is asked each time Gitlinks is.
func NewDirectoryRepositoryFiles(root string, gitlinks func() (map[string]string, error), suffix string) *DirectoryRepositoryFiles {
	return &DirectoryRepositoryFiles{root: filepath.Clean(root), gitlinks: gitlinks, suffix: suffix}
}

// Read is the file at path, false when there is none, or when the path leaves the root.
func (d *DirectoryRepositoryFiles) Read(path string) (string, bool, error) {
	file := filepath.Clean(filepath.Join(d.root, filepath.FromSlash(path+d.suffix)))
	if file != d.root && !strings.HasPrefix(file, d.root+string(filepath.Separator)) {
		return "", false, nil
	}
	info, err := os.Stat(file)
	if err != nil || !info.Mode().IsRegular() {
		return "", false, nil
	}
	content, err := os.ReadFile(file)
	if err != nil {
		return "", false, fmt.Errorf("cannot read %s: %w", file, err)
	}
	return string(content), true, nil
}

// Paths is every file below the root, sorted, walked once.
func (d *DirectoryRepositoryFiles) Paths() ([]string, error) {
	d.once.Do(func() { d.paths, d.err = d.walk() })
	return d.paths, d.err
}

// Gitlinks asks the caller's gitlinks.
func (d *DirectoryRepositoryFiles) Gitlinks() (map[string]string, error) {
	return d.gitlinks()
}

func (d *DirectoryRepositoryFiles) walk() ([]string, error) {
	info, err := os.Stat(d.root)
	if err != nil || !info.IsDir() {
		return nil, nil
	}
	var found []string
	err = filepath.WalkDir(d.root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path == d.root {
				return nil
			}
			if skippedDirectories[entry.Name()] {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(path, ".git")); err == nil {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			// A symbolic link is not followed, as Java's walkFileTree did not follow one: it is
			// no regular file of the tree.
			return nil
		}
		relative, err := filepath.Rel(d.root, path)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		if strings.HasSuffix(relative, d.suffix) {
			found = append(found, relative[:len(relative)-len(d.suffix)])
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("cannot list %s: %w", d.root, err)
	}
	filtered := found[:0]
	for _, path := range found {
		if path != ".git" {
			filtered = append(filtered, path)
		}
	}
	sort.Strings(filtered)
	return filtered, nil
}
