package estate

import (
	"sync"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/graph"
)

// RefSources is the part of PinnedVersions.Sources RefRepositoryFiles reads: the checkouts, each
// addressed by its model name, read at a ref with git show. The PinnedVersions port implements it.
type RefSources interface {
	// At is one file out of one ref; false when the ref or the file is not there.
	At(name, ref, path string) (string, bool)

	// Dockerfiles is the Dockerfiles of one ref — the root's and docker/'s — as paths.
	Dockerfiles(name, ref string) []string

	// Gitlink is the commit one submodule path is recorded at in a ref; false when there is none.
	Gitlink(name, ref, path string) (string, bool)
}

// RefRepositoryFiles is one repository's files at ONE ref of its checkout, read through
// RefSources — the same git show <ref>:<path> the pin closure reads, so a derivation over this
// form reads the revision the boot builds. It is the form Boot would hand CheckoutProjectSource
// (Boot.checkouts() at PinnedVersions.HEAD); nothing calls it yet.
//
// The listing is the part Sources has no question for, and it is not needed whole: the manifest
// reader takes only the ROOT's files and docker/'s Dockerfiles from Paths, and reads a reactor
// module's pom by path. So the listing is the root files that reader looks for — each one
// included only when it reads — plus Sources.dockerfiles.
//
// Two limits are inherited, and they are stated rather than hidden. Sources.at answers nothing
// for a file past its capture limit (twenty thousand lines), so a lock longer than that is absent
// here and its repository's npm pins carry no version — they drop out rather than guess (the root
// package.json is then read lockless, by name, see Lockless). And Boot's Sources.dockerfiles lists
// only names starting Dockerfile, so a node.Dockerfile is not listed; widening that listing would
// change what the pin closure reads, which is a behaviour change of its own.
type RefRepositoryFiles struct {
	sources RefSources
	name    string
	ref     string

	mu   sync.Mutex
	read map[string]refRead
}

type refRead struct {
	content string
	ok      bool
}

// refRootFiles is the root files the manifest reader looks for by name. (The Java comment says
// pnpm-lock.yaml was a literal because the library pin it built against had no PNPM_LOCK constant
// yet; the Go reader reads it, so it is listed by the reader's own constant.)
var refRootFiles = []string{"pom.xml", "package.json", graph.PackageLockFile, graph.PnpmLockFile,
	graph.GitmodulesPath}

// NewRefRepositoryFiles reads the checkout sources addresses by the model name name, every answer
// at ref.
func NewRefRepositoryFiles(sources RefSources, name, ref string) *RefRepositoryFiles {
	return &RefRepositoryFiles{sources: sources, name: name, ref: ref, read: map[string]refRead{}}
}

// Read is one file at the ref, asked of the sources at most once.
func (r *RefRepositoryFiles) Read(path string) (string, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	answer, known := r.read[path]
	if !known {
		content, ok := r.sources.At(r.name, r.ref, path)
		answer = refRead{content, ok}
		r.read[path] = answer
	}
	return answer.content, answer.ok, nil
}

// Paths is the root files that read, then the ref's Dockerfiles.
func (r *RefRepositoryFiles) Paths() ([]string, error) {
	var paths []string
	for _, file := range refRootFiles {
		if _, ok, _ := r.Read(file); ok {
			paths = append(paths, file)
		}
	}
	return append(paths, r.sources.Dockerfiles(r.name, r.ref)...), nil
}

// Gitlinks is the sha the ref records at each path its .gitmodules declares.
func (r *RefRepositoryFiles) Gitlinks() (map[string]string, error) {
	gitlinks := map[string]string{}
	content, _, _ := r.Read(graph.GitmodulesPath)
	for _, module := range graph.ParseGitmodules(content) {
		if sha, ok := r.sources.Gitlink(r.name, r.ref, module.Path); ok {
			gitlinks[module.Path] = sha
		}
	}
	return gitlinks, nil
}
