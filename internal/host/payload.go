// Package host is the host half: the same program, started outside a container, putting itself
// inside one — the launcher, the payload image it builds and the `docker run` it composes, and the
// checks only the host can answer. Java: eu.wohlben.qits.cli.bootstrap.host.
package host

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
)

// The image the phases run in, addressed BY ITS CONTENT.
//
// The tag is a digest of everything docker/Dockerfile.bootstrap reads, so the same checkout always
// names the same image and a rerun finds it already built. Change a source file and the tag changes
// with it, so a stale image cannot be run by mistake either.
//
// The repository is qits-bootstrap, deliberately not qits/bootstrap. unwrap's image sweep removes
// everything under qits/, and this is the image the running unwrap is executing from — docker
// refuses to remove it, the sweep reports a failure, and a clean unwrap ends with a warning and
// exit 1. Keeping the payload out of that pattern is also what makes the unwrap-then-bootstrap
// cycle fast: the image the next bootstrap needs is still there.

// Repository is not qits/…: see above.
const Repository = "qits-bootstrap"

// Dockerfile is relative to the build context, which is this CLI's own checkout.
const Dockerfile = "docker/Dockerfile.bootstrap"

// Content is what the image is made of, and therefore what the tag is a digest of. It is the
// Dockerfile's COPY list plus the Dockerfile itself, and the two have to stay in step: a path
// copied but not hashed is a change that does not rebuild, and a path hashed but not copied is a
// rebuild that changes nothing.
//
// The Go payload's inputs: the module files and the two source trees. The builder is a pinned
// golang image, so no host toolchain is part of this recovery path. Unlike the Java CLI's
// src/main, internal/ holds the tests beside the code, so a test-only edit is a new image.
var Content = []string{Dockerfile, "docker/cold-build.sh", "go.mod", "go.sum", "cmd", "internal"}

// PayloadReference is the image reference to build and to run: qits-bootstrap:<content digest>.
// Java: PayloadImage.reference.
func PayloadReference(context string) (string, error) {
	tag, err := PayloadTag(context)
	if err != nil {
		return "", err
	}
	return Repository + ":" + tag, nil
}

// PayloadTag is a digest of the build's inputs, short enough to read in a `docker images` listing.
//
// The path is hashed beside the bytes, so moving a file changes the tag; the file list is sorted,
// because a directory walk's order is the filesystem's and not a fact about the content.
func PayloadTag(context string) (string, error) {
	var files []string
	for _, entry := range Content {
		path := filepath.Join(context, entry)
		info, err := os.Stat(path)
		switch {
		case err == nil && info.IsDir():
			walkErr := filepath.WalkDir(path, func(file string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if d.Type().IsRegular() {
					files = append(files, file)
				}
				return nil
			})
			if walkErr != nil {
				return "", walkErr
			}
		case err == nil && info.Mode().IsRegular():
			files = append(files, path)
		default:
			// The one honest failure here: the context is not this CLI's checkout.
			return "", fmt.Errorf("%s is not a qits-bootstrap-gocli checkout — it has no %s, so the "+
				"payload image cannot be built from it", context, entry)
		}
	}
	relative := func(file string) string {
		rel, _ := filepath.Rel(context, file)
		return filepath.ToSlash(rel)
	}
	sort.Slice(files, func(i, j int) bool { return relative(files[i]) < relative(files[j]) })

	sha := sha256.New()
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			return "", err
		}
		sha.Write([]byte(relative(file)))
		sha.Write([]byte{0})
		sha.Write(data)
		sha.Write([]byte{0})
	}
	return hex.EncodeToString(sha.Sum(nil))[:12], nil
}

// copiedSources is the Dockerfile's COPY sources, without the --from= copies between stages, each
// with its trailing slash taken off — what PayloadImageTest read the real Dockerfile for.
func copiedSources(dockerfile []byte) []string {
	var copied []string
	for _, line := range bytes.Split(dockerfile, []byte("\n")) {
		text := string(bytes.TrimSpace(line))
		if !bytes.HasPrefix([]byte(text), []byte("COPY ")) || bytes.Contains([]byte(text), []byte("--from=")) {
			continue
		}
		fields := bytes.Fields([]byte(text))
		// Every source of the line, not only the first: `COPY go.mod go.sum ./` copies two.
		for _, source := range fields[1 : len(fields)-1] {
			copied = append(copied, string(bytes.TrimSuffix(source, []byte("/"))))
		}
	}
	return copied
}
