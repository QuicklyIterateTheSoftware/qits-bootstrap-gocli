//go:build port_seed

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
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// --- the seed clients and the @qits packages they pin -------------------------------------------

// seedNpmSource is ONE @qits PACKAGE THIS BOOT BUILDS, AND WHERE ITS SOURCE IS: the release of
// Producer at Ref — its tag, or its `release(<version>):` commit where the tag is gone
// (platform.Git.ReleaseRef). Java: SeedPhases.NpmSource.
type seedNpmSource struct {
	Pkg      platform.NpmPkg
	Producer string
	Ref      string
	// Needs is the @qits packages its own lock installs; none for golden masters.
	Needs []platform.NpmPkg
	// Npmrc is a jslib's scratch .npmrc; "" for golden masters.
	Npmrc string
	// Manifest is a golden-masters package's package.json; "" for a jslib.
	Manifest string
}

// Build is the package as platform.NpmPackagesScript builds it.
func (s seedNpmSource) Build() platform.NpmBuild {
	return platform.NpmBuild{Pkg: s.Pkg, Needs: s.Needs, Npmrc: s.Npmrc, Manifest: s.Manifest}
}

// Directory is what the source archive holds: the whole tree, or the provider's golden masters.
func (s seedNpmSource) Directory() string {
	// A jslib's source is its own tree; a golden-masters package carries its manifest.
	if s.Manifest == "" {
		return "."
	}
	return "golden-masters"
}

// seedSortedPkgs is the packages in the Java Pkg order: by id.
func seedSortedPkgs[V any](pkgs map[platform.NpmPkg]V) []platform.NpmPkg {
	keys := make([]platform.NpmPkg, 0, len(pkgs))
	for pkg := range pkgs {
		keys = append(keys, pkg)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].ID() < keys[j].ID() })
	return keys
}

// npmSeed is the phase seed-npm-packages: EVERY @qits PACKAGE A SEED CLIENT PINS, built from its
// release into the qits-npm-seed volume — before the first seed image with a client (qits-889).
//
// The pins are each seed client's committed package-lock.json at the webui gitlink its service's
// checkout records — what `npm ci` installs — closed over each jslib's own pnpm-lock.yaml at its
// release: @qits/angular and providers' golden masters. Every package is built at the release its
// VERSION names, because that is how the platform publishes them: a jslib's release step builds
// the tag and refuses a manifest whose version is not $QITS_VERSION (qits-ci
// release-archetypes/npm-library.yml), and a golden-masters package is the provider's
// golden-masters/ published under the provider's $QITS_VERSION
// (CiReleaseComposer.publishContractsAndDocs).
//
// A PIN THIS BOOT CANNOT BUILD STOPS THE PHASE, BY NAME — an unknown @qits package, a version with
// neither a tag nor a release commit, a release without the tree. A frontend built against
// anything else would not be the release's bundle, and the alternative the seed used to take, a
// placeholder page, is what this replaces.
//
// ONE CONTAINER, GOLDEN MASTERS FIRST, EACH JSLIB AFTER WHAT IT INSTALLS, and a package the volume
// already holds is not built again: its source is an immutable release.
func (s *seedPhases) npmSeed() engine.Phase {
	return engine.Phase{ID: "seed-npm-packages", Title: "build the @qits packages the seed clients pin",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := s.boot
			pinnedBy := map[platform.NpmPkg]string{}
			for _, name := range model.SeedClients() {
				repo := b.State.RepoDir(name)
				pc.Status("reading the client lock of " + model.Repo(name))
				urls, err := s.orgSubmoduleURLs(name, repo)
				if err != nil {
					return err
				}
				if err := Must(b.Git.SubmodulesShallow(ctx, repo, urls, pc.Log),
					"submodule checkout of "+model.Repo(name)+" failed"); err != nil {
					return err
				}
				pins, err := s.clientPins(ctx, name, repo)
				if err != nil {
					return err
				}
				for _, pin := range pins {
					if by, ok := pinnedBy[pin]; ok {
						pinnedBy[pin] = by + ", " + model.Repo(name)
					} else {
						pinnedBy[pin] = model.Repo(name)
					}
				}
			}
			sources, err := s.npmClosure(ctx, pinnedBy)
			if err != nil {
				return err
			}
			built, err := s.buildNpm(ctx, pc, sources)
			if err != nil {
				return err
			}
			if built == 0 {
				return engine.Skip(platform.NpmVolume + " holds all " + strconv.Itoa(len(sources)))
			}
			pc.Note(strconv.Itoa(built) + " of " + strconv.Itoa(len(sources)) + " built")
			return nil
		}}
}

// buildNpm builds the packages the volume does not hold, in one container, and says how many.
func (s *seedPhases) buildNpm(ctx context.Context, pc engine.PhaseContext,
	sources map[platform.NpmPkg]seedNpmSource) (int, error) {
	b := s.boot
	needs := map[platform.NpmPkg][]platform.NpmPkg{}
	for pkg, source := range sources {
		needs[pkg] = source.Needs
	}
	order, err := platform.NpmBuildOrder(needs)
	if err != nil {
		return 0, err
	}
	b.Docker.EnsureVolume(ctx, platform.NpmVolume, pc.Log)
	files := make([]string, 0, len(order))
	for _, pkg := range order {
		files = append(files, pkg.File())
	}
	held, err := s.npmHolds(ctx, files, false)
	if err != nil {
		return 0, err
	}
	var wanted []seedNpmSource
	for _, pkg := range order {
		source := sources[pkg]
		there := seedContains(held, pkg.File())
		state := "to build"
		if there {
			state = "held"
		}
		pc.Log("  " + pkg.ID() + " (" + model.Repo(source.Producer) + " " + source.Ref + ") — " +
			platform.NpmVolume + ": " + state)
		if !there {
			wanted = append(wanted, source)
		}
	}
	if len(wanted) == 0 {
		return 0, nil
	}
	builds := make([]platform.NpmBuild, 0, len(wanted))
	for _, source := range wanted {
		builds = append(builds, source.Build())
	}
	script, err := platform.NpmPackagesScript(builds)
	if err != nil {
		return 0, err
	}
	cid, err := s.create(ctx, pc, seedTemporary(platform.NpmNodeImage).
		User("root").Entrypoint("sh").
		Volume(platform.NpmVolume+":"+platform.NpmMount).
		Args("-c", script))
	if err != nil {
		return 0, err
	}
	exports := filepath.Join(b.State.SrcDir, ".exports")
	if err := os.MkdirAll(exports, 0o755); err != nil {
		return 0, err
	}
	for _, source := range wanted {
		if err := s.copyNpmSource(ctx, pc, source, cid, exports); err != nil {
			return 0, err
		}
	}
	pc.Status("building " + strconv.Itoa(len(wanted)) + " @qits package(s)")
	if err := s.startAndReap(ctx, pc, cid, "building the @qits packages failed"); err != nil {
		return 0, err
	}
	return len(wanted), nil
}

// copyNpmSource is one package's source archived and copied into the build container, the archive
// removed whatever happened — the loop body of buildNpm's try/finally.
func (s *seedPhases) copyNpmSource(ctx context.Context, pc engine.PhaseContext, source seedNpmSource,
	cid, exports string) error {
	b := s.boot
	tar := filepath.Join(exports, source.Pkg.File()+".tar")
	defer os.Remove(tar)
	if err := Must(b.Git.Archive(ctx, b.State.RepoDir(source.Producer), source.Ref, source.Directory(), tar, pc.Log),
		"archiving "+model.Repo(source.Producer)+" "+source.Ref+" failed"); err != nil {
		return err
	}
	return Must(b.Docker.CopyIn(ctx, tar, cid, platform.NpmArchive(source.Pkg), 10*time.Minute, pc.Log),
		"copying "+source.Pkg.ID()+" in failed")
}

// npmClosure is THE PINS CLOSED OVER THE JSLIBS' OWN LOCKS, EACH WITH ITS SOURCE FOUND — or the
// phase stops naming the first pin that cannot be built and who pins it.
//
// roots is each pin and who pins it; they are visited in id order, as the Java's sorted map gave
// them.
func (s *seedPhases) npmClosure(ctx context.Context, roots map[platform.NpmPkg]string) (map[platform.NpmPkg]seedNpmSource, error) {
	b := s.boot
	e, err := b.Estate(ctx)
	if err != nil {
		return nil, err
	}
	pinnedBy := map[platform.NpmPkg]string{}
	for pkg, by := range roots {
		pinnedBy[pkg] = by
	}
	found := map[platform.NpmPkg]seedNpmSource{}
	pending := seedSortedPkgs(roots)
	for len(pending) > 0 {
		pkg := pending[0]
		pending = pending[1:]
		if _, done := found[pkg]; done {
			continue
		}
		why := pkg.ID() + " (pinned by " + pinnedBy[pkg] + ")"
		producer, known := platform.NpmProducer(pkg.Name, e)
		if !known {
			return nil, errors.New(why + " cannot be built: it is neither a jslib a " +
				"release publishes (" + strings.Join(platform.NpmJslibs(e), ", ") +
				") nor the golden masters of a repository this boot clones")
		}
		repo := b.State.RepoDir(producer)
		ref, released := b.Git.ReleaseRef(ctx, repo, pkg.Version)
		if !released {
			return nil, errors.New(why + " cannot be built: " +
				model.Repo(producer) + " has neither the tag " + pkg.Version +
				" nor a release(" + pkg.Version + "): commit in " + repo + ", and a " +
				"seed client is built from its release or not at all")
		}
		if platform.NpmKindOf(pkg.Name) == platform.NpmJslib {
			lock, readable := b.Git.FileAtLines(ctx, repo, ref, "pnpm-lock.yaml", 200_000)
			if !readable {
				return nil, errors.New(why + " cannot be built: " +
					model.Repo(producer) + " at " + ref + " has no readable " +
					"pnpm-lock.yaml, and its build installs with --frozen-lockfile")
			}
			needs, err := platform.NpmPnpmLockPins(lock)
			if err != nil {
				return nil, err
			}
			committed, _ := b.Git.FileAt(ctx, repo, ref, ".npmrc")
			npmrc, err := platform.NpmRefuseServers(platform.NpmScratchNpmrc(committed),
				model.Repo(producer)+" "+ref)
			if err != nil {
				return nil, err
			}
			found[pkg] = seedNpmSource{Pkg: pkg, Producer: producer, Ref: ref, Needs: needs, Npmrc: npmrc}
			for _, need := range needs {
				if _, ok := pinnedBy[need]; !ok {
					pinnedBy[need] = pkg.ID()
				}
				pending = append(pending, need)
			}
		} else {
			if len(b.Git.NamesAt(ctx, repo, ref, "golden-masters")) == 0 {
				return nil, errors.New(why + " cannot be built: " +
					model.Repo(producer) + " at " + ref + " has no " +
					"golden-masters/ to pack")
			}
			releaseYml, _ := b.Git.FileAt(ctx, repo, ref, SeedReleaseYml)
			application := seedContractApplication(releaseYml, model.Application(producer))
			found[pkg] = seedNpmSource{Pkg: pkg, Producer: producer, Ref: ref,
				Manifest: platform.NpmGoldenMastersManifest(pkg, application)}
		}
	}
	return found, nil
}

// clientPins is the @qits packages one seed client's committed lock installs — read at the
// webui's HEAD, the gitlink submodulesShallow stood it at. A client with no lock cannot be built
// the way its Dockerfile asks (`npm ci`), and stops the phase.
func (s *seedPhases) clientPins(ctx context.Context, name, repo string) ([]platform.NpmPkg, error) {
	webui := filepath.Join(repo, model.SeedWebuiPath(name))
	origin := model.Repo(name) + "/" + model.SeedWebuiPath(name) + "/package-lock.json"
	lock, readable := s.boot.Git.FileAtLines(ctx, webui, "HEAD", "package-lock.json", 200_000)
	if !readable {
		return nil, errors.New(origin + " cannot be read at the webui gitlink, so " +
			"qits/" + name + "'s client cannot be built — `npm ci` needs it")
	}
	return platform.NpmPackageLockPins(lock, origin)
}

// seedClient BUILDS ONE SEED CLIENT INTO THE PLACE ITS DOCKERFILE READS: the webui's committed
// tree (`git archive HEAD`, so nothing of a previous run rides along) in a throwaway container,
// against the volume's tarballs, the bundle copied out to model.SeedUIPath. The checkout is never
// written but for that path, which is untracked: package.json, the lock and the .npmrc are
// retargeted in the container's copy only.
func (s *seedPhases) seedClient(ctx context.Context, pc engine.PhaseContext, name, repo string) error {
	b := s.boot
	webuiPath := model.SeedWebuiPath(name)
	webui := filepath.Join(repo, webuiPath)
	origin := model.Repo(name) + "/" + webuiPath
	pins, err := s.clientPins(ctx, name, repo)
	if err != nil {
		return err
	}
	files := make([]string, 0, len(pins))
	for _, pin := range pins {
		files = append(files, pin.File())
	}
	held, err := s.npmHolds(ctx, files, true)
	if err != nil {
		return err
	}
	var missing []string
	for _, pin := range pins {
		if !seedContains(held, pin.File()) {
			missing = append(missing, pin.ID())
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		return errors.New("qits/" + name + "'s client cannot be built: its lock " +
			"pins " + strings.Join(missing, ", ") + ", which the " + platform.NpmVolume +
			" volume does not hold. seed-npm-packages builds every @qits package a " +
			"seed client pins, so it did not run, or read another lock than " + origin)
	}
	sha := b.Git.Head(ctx, webui)
	committed, _ := b.Git.FileAt(ctx, webui, "HEAD", ".npmrc")
	npmrc, err := platform.NpmRefuseServers(platform.NpmScratchNpmrc(committed), origin)
	if err != nil {
		return err
	}
	bundle := model.SeedBundlePath(name)
	pc.Status("building the client of qits/" + name + " at " + seedShortSha(sha))
	script, err := platform.NpmFrontendScript(model.Repo(name)+"@"+sha, bundle, pins, npmrc)
	if err != nil {
		return err
	}
	cid, err := s.create(ctx, pc, seedTemporary(platform.NpmNodeImage).
		User("root").Entrypoint("sh").
		Volume(platform.NpmVolume+":"+platform.NpmMount).
		Args("-c", script))
	if err != nil {
		return err
	}
	if err := s.buildClientIn(ctx, pc, name, repo, webui, origin, sha, cid); err != nil {
		return err
	}
	pc.Log("  client " + origin + " @ " + seedShortSha(sha) + " -> " + model.SeedUIPath(name))
	return nil
}

// buildClientIn is seedClient's try block: the tree in, the build, the bundle out — and the
// container removed whatever happened.
func (s *seedPhases) buildClientIn(ctx context.Context, pc engine.PhaseContext,
	name, repo, webui, origin, sha, cid string) error {
	b := s.boot
	defer b.Docker.RemoveContainer(context.WithoutCancel(ctx), cid, nil)
	exports := filepath.Join(b.State.SrcDir, ".exports")
	if err := os.MkdirAll(exports, 0o755); err != nil {
		return err
	}
	tar := filepath.Join(exports, model.Repo(name)+"-webui.tar")
	err := func() error {
		defer os.Remove(tar)
		if err := Must(b.Git.Archive(ctx, webui, "HEAD", ".", tar, pc.Log),
			"archiving "+origin+" failed"); err != nil {
			return err
		}
		return Must(b.Docker.CopyIn(ctx, tar, cid, platform.NpmFrontendArchive, 10*time.Minute, pc.Log),
			"copying "+origin+" in failed")
	}()
	if err != nil {
		return err
	}
	built := b.Docker.StartAttached(ctx, cid, pc.Log)
	if !built.OK() {
		return errors.New("building the client of qits/" + name + " (" +
			origin + " at " + seedShortSha(sha) + ") failed\n" + built.TailText(20))
	}
	ui := filepath.Join(repo, model.SeedUIPath(name))
	if err := seedDeleteTree(ui); err != nil {
		return err
	}
	if err := os.MkdirAll(ui, 0o755); err != nil {
		return err
	}
	return Must(b.Docker.CopyOut(ctx, cid, platform.NpmFrontendOut+"/.", ui, 10*time.Minute, pc.Log),
		"copying the client of qits/"+name+" out failed")
}

// npmHolds is which tarballs the npm volume holds. strict: a probe that could not run stops the
// phase rather than answering "none" — a client preflight that read a docker failure as every
// package missing would name the wrong problem; the package phase only rebuilds.
func (s *seedPhases) npmHolds(ctx context.Context, files []string, strict bool) ([]string, error) {
	if len(files) == 0 {
		return nil, nil
	}
	result := s.boot.Docker.Run(ctx, proc.CmdOf(platform.NpmProbeCommand(files)).
		WithCaptureLimit(len(files)+100), nil)
	if !result.OK() {
		if strict {
			return nil, errors.New("asking the " + platform.NpmVolume + " volume for " +
				strconv.Itoa(len(files)) + " packages failed\n" + result.TailText(20))
		}
		return nil, nil
	}
	return seedNonBlankLines(result), nil
}

// seedDeleteTree is a directory and everything under it, gone; nothing when it is not there. A
// link is removed, never followed.
func seedDeleteTree(dir string) error {
	if _, err := os.Lstat(dir); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	return os.RemoveAll(dir)
}
