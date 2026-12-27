package phases

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/estate"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// --- the store, filled once the idp exists (qits-889) -------------------------------------------

// SeedStoreSeedSubtree is what storeSeed uploads: this platform's own group, the whole subtree of
// it.
const SeedStoreSeedSubtree = SeedQitsGroupPath

// storeSeed: THE STORE IS FILLED HERE AND NOWHERE ELSE IN THE BOOT: the whole eu/wohlben/qits
// subtree of the SeedSeedRepoVolume file repository, uploaded into the stack's registry
// (qits-artifacts-goservice since qits-3560) under the commissioned bootstrap-publish credential.
//
// Phase 1 builds and packs every qits artifact a seed build resolves into the volume and publishes
// nothing: no store or mirror runs before the idp, so nothing could commission the credential the
// store's publish door demands ("only CI may publish", user ruling 2026-09-13 — the bootstrap is
// the one exception, and it publishes as qits:ci-run or not at all). What phase 4's release
// replays need from the store is the same set — the libraries at every pinned version, golden
// masters, pacts (a provider replay resolves them), the musl toolchain tarballs — so it is
// uploaded from the volume rather than rebuilt.
//
// ONE container, curl, one PUT per file, the shape `mvn deploy` gives the store's Maven surface
// (MavenRoutes in qits-registries): a dumb path store whose checksums are verified against the
// stored blob and whose maven-metadata.xml is derived per request — a client's metadata PUT is
// accepted and discarded, so this sends none. The bearer rides on every request, PREEMPTIVELY: the
// store answers an uncredentialed PUT with a plain 401 and no challenge, so a client that waits to
// be asked never authenticates.
//
// IDEMPOTENT BY ASKING FIRST. A release path is immutable: identical bytes re-PUT are a 201,
// different bytes a 403 — and a seed jar is rebuilt each run, so its bytes differ. So every file is
// asked for with a HEAD first, and one the store answers 200 for is left alone with its checksums;
// a 404 is uploaded; any other answer stops the phase. That is every rerun, and on a live platform
// it is every released coordinate, which is not this run's to replace. Within a version the POMs
// go last, the order `mvn deploy` uses, because the pom is the marker a presence check reads as
// "published".
//
// In both arms of the plan: a warm rerun uploads whatever the volume still holds that the store
// lacks, which is nothing on a healthy platform.
//
// THEN THE PLATFORM'S GO MODULES (goStoreSeed), which are in no volume, AND ITS NPM PACKAGES
// (npmStoreSeed) out of platform.NpmVolume.
func (s *seedPhases) storeSeed() engine.Phase {
	return engine.Phase{ID: "store-seed", Title: "upload the file repository's qits artifacts into the store",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := s.boot
			b.Docker.EnsureVolume(ctx, SeedSeedRepoVolume, pc.Log)
			authorization, err := b.PublishAuthorization(ctx, pc)
			if err != nil {
				return err
			}
			base := b.Config.ArtifactsURL() + "/maven/maven"
			pc.Status("uploading " + SeedSeedRepoVolume + ":/" + SeedStoreSeedSubtree + " to " + base)
			command, err := seedStoreSeedCommand(base, authorization)
			if err != nil {
				return err
			}
			cid, err := s.createMasked(ctx, pc, command, authorization)
			if err != nil {
				return err
			}
			run := b.Docker.StartAttached(ctx, cid, pc.Log)
			b.Docker.RemoveContainer(context.WithoutCancel(ctx), cid, nil)
			if !run.OK() {
				return errors.New("uploading the file repository into the store failed\n" + run.TailText(20))
			}
			summary := bootLastWords(run)
			if strings.Contains(summary, SeedStoreSeedEmpty) {
				pc.Warn(SeedSeedRepoVolume + " holds nothing under " + SeedStoreSeedSubtree +
					" — the store is left as it is")
			}
			goAuthorization, err := b.PublishAuthorization(ctx, pc)
			if err != nil {
				return err
			}
			goNote, err := s.goStoreSeed(ctx, pc, goAuthorization)
			if err != nil {
				return err
			}
			npmAuthorization, err := b.PublishAuthorization(ctx, pc)
			if err != nil {
				return err
			}
			npmNote, err := s.npmStoreSeed(ctx, pc, npmAuthorization)
			if err != nil {
				return err
			}
			pc.Note(strings.TrimPrefix(summary, "store-seed: ") + "; Go modules: " + goNote +
				"; npm packages: " + npmNote)
			return nil
		}}
}

// goStoreSeed is EVERY PLATFORM GO MODULE VERSION THE TRAIN'S RELEASES DOWNLOAD, INTO THE STORE'S
// HOSTED GO REPOSITORY (qits-4819). A release there reads qits.<domain>/… modules from that
// repository and from nowhere else, and only a release fills it. Three services pin each other's
// golden masters, so whichever of them went first found nothing.
//
// THE SET IS goPins, EACH PACKED FROM ITS RELEASE IN THE CHECKOUTS the way qits-release packs it,
// and uploaded only when it hashes to what every go.sum that names it says: a version in the store
// is never replaced. One that cannot be had is a warning and not a failure, because the seed
// platform works without it; the release that needs it stops in the train. SeedSiblingsTest finds
// it before that.
//
// THE STORE TAKES MODULES OF ONE PREFIX ALONE and answers any other a 403. It is told the one all
// of these carry (Boot.SourceNames), whatever the platform's domain is.
//
// It answers the phase's note.
func (s *seedPhases) goStoreSeed(ctx context.Context, pc engine.PhaseContext, authorization string) (note string, err error) {
	b := s.boot
	staged := filepath.Join(b.State.SrcDir, ".exports", "go-modules")
	if _, statErr := os.Lstat(staged); statErr == nil {
		if err := seedDeleteTree(staged); err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(staged, 0o755); err != nil {
		return "", err
	}
	defer func() {
		if cleanup := seedDeleteTree(staged); cleanup != nil && err == nil {
			err = cleanup
		}
	}()
	pins, err := s.goPins(ctx)
	if err != nil {
		return "", err
	}
	packed := 0
	for _, pin := range pins {
		module := pin.Module
		pc.Status("packing " + module.Path + " " + module.Version)
		zip, err := s.goModule(ctx, module, pin.Consumers)
		if err != nil {
			var refused *seedRefusal
			if !errors.As(err, &refused) {
				return "", err
			}
			pc.Warn("not in the store, and a release that downloads it will fail: " + refused.Error())
			continue
		}
		mod := filepath.Join(staged, zip.StorePath()+"mod")
		if err := os.MkdirAll(filepath.Dir(mod), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(mod, zip.GoMod, 0o644); err != nil {
			return "", err
		}
		content, err := zip.Zip()
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(staged, zip.StorePath()+"zip"), content, 0o644); err != nil {
			return "", err
		}
		packed++
	}
	if packed == 0 {
		return "none", nil
	}
	return s.uploadStaged(ctx, pc, staged, strconv.Itoa(packed)+" Go modules", b.Config.ArtifactsURL()+"/go/go", authorization)
}

// seedRefusal is what the Java threw as IllegalStateException inside goModule and npmDocument —
// the failures storeSeed turns into a warning rather than a stop. Any other error (a disk that
// cannot be written) still stops the phase, as the Java's IOException did.
type seedRefusal struct{ message string }

func (r *seedRefusal) Error() string { return r.message }

func seedRefused(message string) error { return &seedRefusal{message: message} }

// uploadStaged sends a directory of files, at the store's own paths, and answers the script's
// counts.
func (s *seedPhases) uploadStaged(ctx context.Context, pc engine.PhaseContext, staged, what, base,
	authorization string) (string, error) {
	b := s.boot
	pc.Status("uploading " + what + " to " + base)
	script, err := seedStagedStoreSeedScript(base, authorization)
	if err != nil {
		return "", err
	}
	argv, err := platform.DockerHostRunArgv(seedTemporary("maven:3.9-eclipse-temurin-25").
		Network(PrivateNetwork).User("root").Entrypoint("sh").
		Args("-c", script).Build())
	if err != nil {
		return "", err
	}
	cid, err := s.createMasked(ctx, pc, argv, authorization)
	if err != nil {
		return "", err
	}
	if err := Must(b.Docker.CopyIn(ctx, staged, cid, SeedStagedStoreSeedDir, 10*time.Minute, pc.Log),
		"copying "+what+" into the container failed"); err != nil {
		return "", err
	}
	run := b.Docker.StartAttached(ctx, cid, pc.Log)
	b.Docker.RemoveContainer(context.WithoutCancel(ctx), cid, nil)
	if !run.OK() {
		return "", errors.New("uploading " + what + " into the store failed\n" + run.TailText(20))
	}
	return strings.TrimPrefix(bootLastWords(run), "store-seed: "), nil
}

// SeedStagedStoreSeedDir is where the upload container holds the staged files, in the store's own
// paths.
const SeedStagedStoreSeedDir = "/staged"

// npmStoreSeed is EVERY @qits NPM VERSION THE TRAIN'S RELEASES INSTALL, INTO THE STORE'S HOSTED NPM
// REPOSITORY (qits-4824), goStoreSeed's twin. `npm ci` installs the exact version of the lock, and
// the train publishes only each library's newest.
//
// THE SET IS npmPins. The packages come out of platform.NpmVolume, built there first when no seed
// client pinned them. Only a tarball with the integrity that every lock names is sent: a version in
// the store is never replaced. One that cannot be had is a warning, for the same reason as a Go
// module.
//
// It answers the phase's note.
func (s *seedPhases) npmStoreSeed(ctx context.Context, pc engine.PhaseContext, authorization string) (note string, err error) {
	b := s.boot
	var lost []string
	pins, err := s.npmPins(ctx, &lost)
	if err != nil {
		return "", err
	}
	sources := s.npmSources(ctx, pins, &lost)
	staged := filepath.Join(b.State.SrcDir, ".exports", "npm-packages")
	if _, statErr := os.Lstat(staged); statErr == nil {
		if err := seedDeleteTree(staged); err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(staged, 0o755); err != nil {
		return "", err
	}
	cid := ""
	defer func() {
		if cid != "" {
			b.Docker.RemoveContainer(context.WithoutCancel(ctx), cid, nil)
		}
		if cleanup := seedDeleteTree(staged); cleanup != nil && err == nil {
			err = cleanup
		}
	}()
	packed := 0
	if len(sources) > 0 {
		if _, err := s.buildNpm(ctx, pc, sources); err != nil {
			lost = append(lost, err.Error())
		}
		// Never started: docker cp reads a volume out of a created container too.
		cid, err = s.create(ctx, pc, seedTemporary(platform.NpmNodeImage).
			Volume(platform.NpmVolume+":"+platform.NpmMount+":ro"))
		if err != nil {
			return "", err
		}
	}
	for _, pkg := range seedNpmPinOrder(pins) {
		if _, sourced := sources[pkg]; !sourced {
			continue
		}
		file := filepath.Join(staged, platform.NpmStorePath(pkg))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return "", err
		}
		if err := Must(b.Docker.CopyOut(ctx, cid, platform.NpmMount+"/"+pkg.File(), file, 10*time.Minute, nil),
			pkg.ID()+" is not in "+platform.NpmVolume); err != nil {
			_ = os.Remove(file)
			lost = append(lost, err.Error())
			continue
		}
		tarball, err := os.ReadFile(file)
		if err != nil {
			return "", err
		}
		document, err := seedNpmDocument(pkg, tarball, pins[pkg])
		if err != nil {
			_ = os.Remove(file)
			lost = append(lost, err.Error())
			continue
		}
		if err := os.WriteFile(file, document, 0o644); err != nil {
			return "", err
		}
		packed++
	}
	for _, why := range lost {
		pc.Warn("not in the store, and a release that installs it will fail: " + why)
	}
	if packed == 0 {
		return "none", nil
	}
	return s.uploadStaged(ctx, pc, staged, strconv.Itoa(packed)+" npm packages", b.Config.ArtifactsURL()+"/npm/npm", authorization)
}

// seedNpmPins is npmPins' answer: each package, with the integrity each lock that pins it names.
// The Java was a TreeMap of TreeMaps; seedNpmPinOrder and seedSortedKeys give its order.
type seedNpmPins map[platform.NpmPkg]map[string]string

// seedNpmPinOrder is the packages in the Java TreeMap's order: by id.
func seedNpmPinOrder(pins seedNpmPins) []platform.NpmPkg {
	order := make([]platform.NpmPkg, 0, len(pins))
	for pkg := range pins {
		order = append(order, pkg)
	}
	sort.Slice(order, func(i, j int) bool { return order[i].ID() < order[j].ID() })
	return order
}

// seedSortedKeys is a map's keys, sorted — a Java TreeMap's keySet.
func seedSortedKeys[V any](entries map[string]V) []string {
	keys := make([]string, 0, len(entries))
	for key := range entries {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// npmPins is EVERY @qits PACKAGE VERSION A package-lock.json OR pnpm-lock.yaml OF THE TRAIN INSTALLS, with the
// integrity each such lock names: the locks on each hosted repository's main, and those of its
// submodules at the commits main records. A release builds both.
//
// lost gets the locks that cannot be read.
func (s *seedPhases) npmPins(ctx context.Context, lost *[]string) (seedNpmPins, error) {
	b := s.boot
	e, err := b.Estate(ctx)
	if err != nil {
		return nil, err
	}
	pins := seedNpmPins{}
	for _, name := range e.Repos() {
		repo := b.State.RepoDir(name)
		s.npmPinsAt(ctx, name, "main", model.Repo(name), pins, lost)
		gitmodules, found := b.Git.FileAt(ctx, repo, "main", estate.GitModulesFile)
		if !found {
			continue
		}
		for _, entry := range platform.PinnedVersionsSubmodulesIn(gitmodules) {
			submodule, path := entry.Key, entry.Value
			source, known := model.SourceNameOf(submodule)
			commit, linked := b.Git.GitlinkAt(ctx, repo, "main", path)
			if known && linked {
				s.npmPinsAt(ctx, source, commit, model.Repo(name)+"/"+path, pins, lost)
			}
		}
	}
	return pins, nil
}

func (s *seedPhases) npmPinsAt(ctx context.Context, name, ref, origin string, pins seedNpmPins, lost *[]string) {
	b := s.boot
	repo := b.State.RepoDir(name)
	paths, err := b.Git.PackageLocksAt(ctx, repo, ref)
	if err != nil {
		*lost = append(*lost, "the @qits packages "+origin+" pins: "+err.Error())
		return
	}
	pnpm, err := b.Git.PnpmLocksAt(ctx, repo, ref)
	if err != nil {
		*lost = append(*lost, "the @qits packages "+origin+" pins: "+err.Error())
		return
	}
	for i, path := range append(paths, pnpm...) {
		lock := origin + "/" + path
		text, _ := b.Git.FileAtLines(ctx, repo, ref, path, 200_000)
		var integrities []platform.NpmPin
		if i < len(paths) {
			integrities, err = platform.NpmPackageLockIntegrities(text, lock)
		} else {
			integrities, err = platform.NpmPnpmLockIntegrities(text)
		}
		if err != nil {
			*lost = append(*lost, "the @qits packages "+lock+" pins: "+err.Error())
			continue
		}
		for _, pin := range integrities {
			if pins[pin.Pkg] == nil {
				pins[pin.Pkg] = map[string]string{}
			}
			pins[pin.Pkg][lock] = pin.Integrity
		}
	}
}

// npmSources is where each pinned package is built from, with what its build needs.
func (s *seedPhases) npmSources(ctx context.Context, pins seedNpmPins, lost *[]string) map[platform.NpmPkg]seedNpmSource {
	sources := map[platform.NpmPkg]seedNpmSource{}
	for _, pkg := range seedNpmPinOrder(pins) {
		closure, err := s.npmClosure(ctx, map[platform.NpmPkg]string{
			pkg: strings.Join(seedSortedKeys(pins[pkg]), ", ")})
		if err != nil {
			*lost = append(*lost, err.Error())
			continue
		}
		for pkg, source := range closure {
			sources[pkg] = source
		}
	}
	return sources
}

// seedNpmDocument is what the store is sent for one built package. locks is the integrity each
// lock that pins it names; the error (a seedRefusal) is the tarball not being what one of them
// names.
func seedNpmDocument(pkg platform.NpmPkg, tarball []byte, locks map[string]string) ([]byte, error) {
	built := platform.NpmIntegrity(tarball)
	for _, lock := range seedSortedKeys(locks) {
		integrity := locks[lock]
		if built != integrity {
			wants := integrity
			if integrity == "" {
				wants = "nothing it can be checked against"
			}
			return nil, seedRefused(pkg.ID() + ": built from its release it is " + built + ", and " + lock +
				" wants " + wants)
		}
	}
	document, err := platform.NpmPublishDocument(pkg, tarball)
	if err != nil {
		return nil, seedRefused(err.Error())
	}
	return document, nil
}

// seedGoPinEntry is one entry of goPins: a module version, and the go.sum entries of each
// repository that pins it, by the go.mod that does.
type seedGoPinEntry struct {
	Module    model.GoModule
	Consumers map[string]model.GoSums
}

// goPins is EVERY PLATFORM GO MODULE VERSION A HOSTED REPOSITORY PINS AT THE REF THE TRAIN
// RELEASES, its main, with the go.sum entries of each repository that pins it. In the order the
// modules are first named (the Java LinkedHashMap); each module's consumers are a TreeMap, so read
// them through seedSortedKeys.
func (s *seedPhases) goPins(ctx context.Context) ([]seedGoPinEntry, error) {
	files, err := s.goMods(ctx)
	if err != nil {
		return nil, err
	}
	var pins []seedGoPinEntry
	index := map[model.GoModule]int{}
	for _, file := range files {
		for _, pin := range model.GoPins(file.GoMod, file.GoSum) {
			at, seen := index[pin.Module]
			if !seen {
				at = len(pins)
				index[pin.Module] = at
				pins = append(pins, seedGoPinEntry{Module: pin.Module, Consumers: map[string]model.GoSums{}})
			}
			pins[at].Consumers[file.Origin] = pin.Sums
		}
	}
	return pins, nil
}

// seedSumsText is a GoSums as the Java record printed it: Sums[zip=…, goMod=…], null for none.
func seedSumsText(sums model.GoSums) string {
	orNull := func(value string) string {
		if value == "" {
			return "null"
		}
		return value
	}
	return "Sums[zip=" + orNull(sums.Zip) + ", goMod=" + orNull(sums.GoMod) + "]"
}

// goModule is one module version, packed from its release. consumers is what each go.sum that
// names it says it hashes to. The error names the module, who pins it and what is wrong; it is a
// seedRefusal unless the disk failed.
func (s *seedPhases) goModule(ctx context.Context, module model.GoModule, consumers map[string]model.GoSums) (*platform.GoModuleZip, error) {
	b := s.boot
	pinned := " (pinned by " + strings.Join(seedSortedKeys(consumers), ", ") + ")"
	archive, err := os.CreateTemp("", "qits-go-module-*.zip")
	if err != nil {
		return nil, err
	}
	_ = archive.Close()
	defer os.Remove(archive.Name())
	refused := func(message string) error { return seedRefused(message + pinned) }
	source, err := s.goSource(ctx, module)
	if err != nil {
		return nil, refused(err.Error())
	}
	from := model.Repo(source.Repository) + " " + source.Ref
	directory := "."
	if _, golden := model.GoldenMastersProvider(module); golden {
		directory = "golden-masters"
	} else if module.Dir != "" {
		directory = module.Dir[1:]
	}
	if err := Must(b.Git.ArchiveZip(ctx, b.State.RepoDir(source.Repository), source.Ref, directory, archive.Name(), nil),
		module.Path+" "+module.Version+": "+from+" has no "+directory); err != nil {
		return nil, refused(err.Error())
	}
	zip, err := platform.PackGoModuleZip(module, archive.Name())
	// Only an archive without the module is a refusal. One that cannot be read is the Java's
	// IOException out of GoModuleZip.pack, which no catch of goStoreSeed takes: the phase stops.
	var notHeld *platform.GoModuleZipRefusal
	if errors.As(err, &notHeld) {
		return nil, refused(err.Error())
	}
	if err != nil {
		return nil, err
	}
	sums := zip.Sums()
	for _, consumer := range seedSortedKeys(consumers) {
		wanted := consumers[consumer]
		if wanted.Zip != "" && wanted.Zip != sums.Zip || wanted.GoMod != "" && wanted.GoMod != sums.GoMod {
			return nil, refused(module.Path + " " + module.Version + ": packed from " + from + " it is " +
				seedSumsText(sums) + ", and the go.sum of " + consumer + " wants " + seedSumsText(wanted))
		}
	}
	return zip, nil
}

// SeedStoreSeedEmpty is what the upload script says when the volume has nothing to give.
const SeedStoreSeedEmpty = "nothing under " + SeedStoreSeedSubtree

// seedStoreSeedCommand is the container: the volume read-only, the script, and qits-private — the
// seed store is on it and on qits-net, the deployed one of a rerun on it alone (qits-4839).
func seedStoreSeedCommand(base, authorization string) ([]string, error) {
	script, err := seedStoreSeedScript(base, authorization)
	if err != nil {
		return nil, err
	}
	return platform.DockerHostRunArgv(seedTemporary("maven:3.9-eclipse-temurin-25").
		Network(PrivateNetwork).User("root").Entrypoint("sh").
		Volume(SeedSeedRepoVolume+":/repo:ro").
		Args("-c", script).Build())
}

// seedStoreSeedScript is the upload, as a POSIX shell script. The header goes into a file curl
// reads with `-H @file`, so the bearer is on no command line inside the container either.
//
// base is the store's Maven repository, <artifactsUrl>/maven/maven; authorization the
// Authorization value every request presents.
func seedStoreSeedScript(base, authorization string) (string, error) {
	checksums := "md5 sha1 sha256 sha512"
	skip := " ! -name 'maven-metadata*'"
	for _, sum := range strings.Split(checksums, " ") {
		skip += " ! -name '*." + sum + "'"
	}
	skip += " ! -name '*.lastUpdated' ! -name '_remote.repositories'"
	return seedUploadScript(base, authorization, checksums, "cd /repo\n"+
		"if [ ! -d "+SeedStoreSeedSubtree+" ]; then echo 'store-seed: "+
		SeedStoreSeedEmpty+"'; exit 0; fi\n"+
		// Poms last, as mvn deploy orders them: the pom is the published marker.
		"find "+SeedStoreSeedSubtree+" -type f"+skip+" ! -name '*.pom' | sort"+
		" > /tmp/files\n"+
		"find "+SeedStoreSeedSubtree+" -type f -name '*.pom' | sort >> /tmp/files\n")
}

// seedStagedStoreSeedScript is the staged files' upload. Sorted, a Go .mod goes before its .zip.
func seedStagedStoreSeedScript(base, authorization string) (string, error) {
	return seedUploadScript(base, authorization, "", "cd "+SeedStagedStoreSeedDir+"\n"+
		"find . -type f | sed 's|^\\./||' | sort > /tmp/files\n")
}

// seedUploadScript is all uploads: listing changes into the directory and writes the files to
// send, in order, to /tmp/files. An npm package is asked for as its tarball, at
// <package>/-/<file>, and its publish document is sent to <package>.
func seedUploadScript(base, authorization, checksums, listing string) (string, error) {
	if strings.TrimSpace(authorization) == "" {
		return "", errors.New("the store is never published to bare")
	}
	return "set -eu\n" +
		"base='" + base + "'\n" +
		"cat > /tmp/auth <<'AUTH'\n" +
		"Authorization: " + authorization + "\n" +
		"AUTH\n" +
		listing +
		"put() {\n" +
		"  curl -sS --fail-with-body -o /tmp/answer -T \"$1\" -H @/tmp/auth" +
		" \"$base/${1%%/-/*}\" || { echo \"PUT $1 was refused: $(cat /tmp/answer 2>/dev/null)\"" +
		" >&2; exit 1; }\n" +
		"}\n" +
		"uploaded=0\n" +
		"held=0\n" +
		"while IFS= read -r f; do\n" +
		"  code=$(curl -sS -o /dev/null -w '%{http_code}' -I -H @/tmp/auth \"$base/$f\"" +
		" || true)\n" +
		"  case \"$code\" in\n" +
		"    200) held=$((held + 1)); continue ;;\n" +
		"    404) ;;\n" +
		"    *) echo \"asking the store for $f answered $code\" >&2; exit 1 ;;\n" +
		"  esac\n" +
		"  put \"$f\"\n" +
		"  for sum in " + checksums + "; do\n" +
		"    if [ -f \"$f.$sum\" ]; then put \"$f.$sum\"; fi\n" +
		"  done\n" +
		"  uploaded=$((uploaded + 1))\n" +
		"done < /tmp/files\n" +
		"echo \"store-seed: $uploaded uploaded, $held already held\"\n", nil
}
