//go:build port_seed

package phases

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-integrations-golib/docker"
)

// seedVolumeContexts is the one named context a seed build of the platform's jars and modules
// reads: the qits-maven-seed volume.
func seedVolumeContexts() map[string]string {
	return map[string]string{platform.SeedM2Context: SeedSeedRepoVolume}
}

// pinnedReleaseImages is QITS-RELEASE'S IMAGE AT EACH OLDER RELEASE THE TRAIN PINS (qits-4828),
// built from that release's tag: the seed image is the newest release, and under the older number
// it would be a tag that is not what it says and that nobody can replace. images-publish pushes
// it.
func (s *seedPhases) pinnedReleaseImages() engine.Phase {
	return engine.Phase{ID: "seed-image-release-pinned",
		Title: "build qits-release at the older releases the train's Dockerfiles pin",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := s.boot
			versions, err := s.pinnedReleases(ctx)
			if err != nil {
				return err
			}
			var built []string
			for _, version := range versions {
				image := seedImage(SeedReleaseImage, version)
				if b.Docker.ImageExists(ctx, image) {
					pc.Log("  " + image + ": held")
				} else {
					if err := s.inTree(ctx, pc, model.Release, version, func(tree string) error {
						modules, err := seedGoSeedModules(tree)
						if err != nil {
							return err
						}
						if err := s.goSources(ctx, pc, modules); err != nil {
							return err
						}
						pc.Status("Go build of " + image)
						dockerfile, err := seedSeedImageDockerfile(model.Release, tree)
						if err != nil {
							return err
						}
						return Must(b.Docker.BuildFromStdin(ctx, image, dockerfile, tree, nil,
							seedVolumeContexts(), pc.Log), "the build of "+image+" failed")
					}); err != nil {
						return err
					}
					built = append(built, version)
				}
				if err := s.tagPublic(ctx, pc, SeedReleaseImage, version); err != nil {
					return err
				}
			}
			if len(built) == 0 {
				if len(versions) == 0 {
					return engine.Skip("the train pins no older qits-release")
				}
				return engine.Skip("held: " + strings.Join(versions, ", "))
			}
			pc.Note(strings.Join(built, ", "))
			return nil
		}}
}

// inTree is exportTree, then work on the tree, then removeTree whatever work answered: the Java
// try/finally around every build from a release tree.
func (s *seedPhases) inTree(ctx context.Context, pc engine.PhaseContext, name, version string,
	work func(tree string) error) error {
	tree, err := s.exportTree(ctx, pc, name, version)
	if err != nil {
		return err
	}
	defer s.removeTree(ctx, name, tree)
	return work(tree)
}

// tagPublic tags <repository>:<version> under its publicName.
func (s *seedPhases) tagPublic(ctx context.Context, pc engine.PhaseContext, repository, version string) error {
	public, err := s.publicName(repository, version)
	if err != nil {
		return err
	}
	return s.tag(ctx, pc, seedImage(repository, version), []string{public})
}

// mirrorNodeImages is THE NODE MIRROR'S IMAGE AT THE VERSION qits-system PINS (qits-4827), built
// from that release's tag as the Java qits binary is (qitsCliSeed): a static musl native build out
// of the qits-maven-seed volume. This host's runner pulls it from the new store as soon as its
// target offers release memory, and no release step starts before the mirror serves.
// images-publish pushes it.
func (s *seedPhases) mirrorNodeImages() engine.Phase {
	return engine.Phase{ID: "seed-image-mirror-node", Title: "build the node mirror qits-system pins",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := s.boot
			versions, err := s.mirrorNodeVersions(ctx)
			if err != nil {
				return err
			}
			var built []string
			for _, version := range versions {
				image := seedImage(SeedMirrorNodeImage, version)
				if b.Docker.ImageExists(ctx, image) {
					pc.Log("  " + image + ": held")
				} else {
					origin := model.Repo(SeedMirrorNodeDaemon) + "@" + version + "/docker/Dockerfile"
					if err := s.inTree(ctx, pc, SeedMirrorNodeDaemon, version, func(tree string) error {
						content, err := os.ReadFile(filepath.Join(tree, "docker/Dockerfile"))
						if err != nil {
							return err
						}
						committed := string(content)
						if err := s.requireToolchain(ctx, committed, origin); err != nil {
							return err
						}
						if err := s.mavenPreflight(ctx, pc, SeedMirrorNodeDaemon+"@"+version, tree); err != nil {
							return err
						}
						pc.Status("cold musl native build of " + image)
						dockerfile, err := seedQitsCliDockerfile(committed, origin, nil)
						if err != nil {
							return err
						}
						domain, err := b.Config.RequiredDomain()
						if err != nil {
							return err
						}
						return Must(b.Docker.BuildSeedImage(ctx, image, dockerfile, tree,
							[]string{"QITS_DOMAIN=" + domain}, seedVolumeContexts(), nil, "", "", pc.Log),
							"the build of "+image+" failed")
					}); err != nil {
						return err
					}
					built = append(built, version)
				}
				if err := s.tagPublic(ctx, pc, SeedMirrorNodeImage, version); err != nil {
					return err
				}
			}
			if len(built) == 0 {
				if len(versions) == 0 {
					return engine.Skip("qits-system pins no node mirror")
				}
				return engine.Skip("held: " + strings.Join(versions, ", "))
			}
			pc.Note(strings.Join(built, ", "))
			return nil
		}}
}

// qitsCliSeed is THE qits BINARY AT EVERY VERSION A WORKSPACE BASE BAKES IN, BUILT FROM ITS
// RELEASE TAG with qits-platform-access-monorepo's own docker/Dockerfile. A bootstrap from nothing
// has no registry to take it from, so everything comes from the qits-maven-seed volume and from
// upstream.
//   - Stage binary, always: daemon-publish puts the file in the store.
//   - Stage service, for a base that pins SeedCliImage: exported to platform.DockerOCISeedVolume
//     for the base's build, and pushed by images-publish for the release builds of phase 4.
//
// The CLI an old pom pin names is a Java program: a static musl native build on the two tarballs
// that seed-toolchain downloaded.
func (s *seedPhases) qitsCliSeed() engine.Phase {
	return engine.Phase{ID: "seed-qits-cli", Title: "build the qits binary the workspace bases carry",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			closure, err := s.workspaceImages(ctx)
			if err != nil {
				return err
			}
			var built []string
			for _, version := range closure.Cli {
				isImage := seedContains(closure.CliImages, version)
				out := s.cliBinary(version)
				if isImage && s.baseHeld(ctx, SeedCliImage, version) {
					if err := s.tagPublic(ctx, pc, SeedCliImage, version); err != nil {
						return err
					}
				}
				if seedRegularFile(out) && (!isImage || s.baseHeld(ctx, SeedCliImage, version)) {
					pc.Log("  qits " + version + " — " + out + ": held")
					continue
				}
				if err := s.buildCli(ctx, pc, version, isImage, out); err != nil {
					return err
				}
				built = append(built, version)
			}
			if len(built) == 0 {
				return engine.Skip("every qits binary a workspace base pins is on this host (" +
					strings.Join(closure.Cli, ", ") + ")")
			}
			pc.Note(strings.Join(built, ", "))
			return nil
		}}
}

// buildCli is one version of qitsCliSeed's loop: the binary, the image when a base copies it from
// one, and the file copied out to out.
func (s *seedPhases) buildCli(ctx context.Context, pc engine.PhaseContext, version string, isImage bool, out string) error {
	b := s.boot
	origin := model.Repo("platform-access-monorepo") + "@" + version + "/docker/Dockerfile"
	repo := b.State.RepoDir("platform-access-monorepo")
	committed, found := b.Git.FileAt(ctx, repo, version, "docker/Dockerfile")
	if !found {
		return errors.New("a workspace base pins the qits binary at " + version + " and the " +
			model.Repo("platform-access-monorepo") + " checkout has no docker/Dockerfile at that tag. " +
			"Fetch its tags (git fetch --tags) and rerun")
	}
	if !isImage {
		if err := s.requireToolchain(ctx, committed, origin); err != nil {
			return err
		}
	}
	var modules []model.GoModule
	if goMod, ok := b.Git.FileAt(ctx, repo, version, "go.mod"); ok {
		parsed, err := model.GoModules(goMod)
		if err != nil {
			return err
		}
		modules = parsed
	}
	var dockerfile string
	var err error
	if isImage {
		dockerfile, err = seedQitsGoCliDockerfile(committed, origin, modules)
	} else {
		dockerfile, err = seedQitsCliDockerfile(committed, origin, modules)
	}
	if err != nil {
		return err
	}
	domain, err := b.Config.RequiredDomain()
	if err != nil {
		return err
	}
	tag := seedImage("qits-seed/qits-cli", version)
	// The file has no default for QITS_DOMAIN. A Go CLI says QITS_VERSION as its own.
	args := []string{"QITS_DOMAIN=" + domain, "QITS_VERSION=" + version}
	if err := s.inTree(ctx, pc, "platform-access-monorepo", version, func(tree string) error {
		if len(modules) > 0 {
			pc.Status("copying the qits CLI's platform Go modules into " + SeedSeedRepoVolume)
			if err := s.goSources(ctx, pc, modules); err != nil {
				return err
			}
		}
		if !isImage {
			if err := s.mavenPreflight(ctx, pc, "platform-access-monorepo@"+version, tree); err != nil {
				return err
			}
		}
		pc.Status("building the qits binary " + version)
		if err := Must(b.Docker.BuildSeedImage(ctx, tag, dockerfile, tree, args, seedVolumeContexts(),
			nil, "", "binary", pc.Log), "the build of the qits binary "+version+" failed"); err != nil {
			return err
		}
		if isImage {
			pc.Status("building " + seedImage(SeedCliImage, version))
			if err := Must(b.Docker.BuildSeedImage(ctx, seedImage(SeedCliImage, version), dockerfile,
				tree, args, seedVolumeContexts(), nil, seedLayout(SeedCliImage, version), "service", pc.Log),
				"the build of "+seedImage(SeedCliImage, version)+" failed"); err != nil {
				return err
			}
			return s.tagPublic(ctx, pc, SeedCliImage, version)
		}
		return nil
	}); err != nil {
		return err
	}
	// The binary stage is FROM scratch with the one file in it: a container of it is created,
	// never started, and the file copied out.
	argv, err := platform.DockerHostRunArgv(docker.HostRunCreatedSpec(tag).Args("/qits").Build())
	if err != nil {
		return err
	}
	created := b.Docker.Run(ctx, proc.CmdOf(argv), pc.Log)
	if err := Must(created, "creating a container of "+tag+" failed"); err != nil {
		return err
	}
	if len(created.Captured) == 0 {
		return errors.New("creating a container of " + tag + " printed no container id")
	}
	cid := strings.TrimSpace(created.Captured[len(created.Captured)-1])
	defer b.Docker.RemoveContainer(context.WithoutCancel(ctx), cid, nil)
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	return Must(b.Docker.CopyOut(ctx, cid, "/qits", out, 5*time.Minute, pc.Log),
		"copying the qits binary out failed")
}

// seedRegularFile is Files.isRegularFile.
func seedRegularFile(file string) bool {
	info, err := os.Stat(file)
	return err == nil && info.Mode().IsRegular()
}

// requireToolchain is that the musl tarballs the Java CLI's Dockerfile ADDs are in the volume, or
// the phase stops.
func (s *seedPhases) requireToolchain(ctx context.Context, committed, origin string) error {
	references, err := platform.MuslToolchainReferences(committed, origin)
	if err != nil {
		return err
	}
	tarballs := make([]string, 0, len(references))
	for _, tarball := range references {
		tarballs = append(tarballs, tarball.StorePath())
	}
	held, err := s.fileRegistryProbe(ctx, tarballs)
	if err != nil {
		return err
	}
	var missing []string
	for _, path := range tarballs {
		if !seedContains(held, path) {
			missing = append(missing, path)
		}
	}
	if len(missing) > 0 {
		return errors.New(origin + " ADDs " + strings.Join(missing, ", ") + ", which the " +
			SeedSeedRepoVolume + " volume does not hold. seed-toolchain seeds what " + SeedToolchainOrigin +
			" pins at the checkout, and this release names another toolchain — teach seed-toolchain " +
			"the second pin")
	}
	return nil
}

// seedQitsCliDockerfile is the Java CLI's Dockerfile as qitsCliSeed builds it: jars, tarballs and
// platform Go modules out of the volume.
func seedQitsCliDockerfile(committed, origin string, modules []model.GoModule) (string, error) {
	local, err := platform.SeedLocalMaven(platform.SeedRewrite(committed), origin, modules)
	if err != nil {
		return "", err
	}
	tarballs, err := platform.MuslToolchainReferences(committed, origin)
	if err != nil {
		return "", err
	}
	if local, err = platform.SeedLocalToolchain(local, origin, tarballs); err != nil {
		return "", err
	}
	return platform.SeedRefusePlatformBases(local, origin)
}

// seedQitsGoCliDockerfile is the Go CLI's Dockerfile as qitsCliSeed builds it.
func seedQitsGoCliDockerfile(committed, origin string, modules []model.GoModule) (string, error) {
	// The two stages qitsCliSeed exports: the file for the store, the image for the bases.
	if _, err := platform.SeedRequireStage(committed, origin, "binary"); err != nil {
		return "", err
	}
	if _, err := platform.SeedRequireStage(committed, origin, "service"); err != nil {
		return "", err
	}
	local, err := platform.SeedLocalGo(platform.SeedRewrite(committed), origin, modules)
	if err != nil {
		return "", err
	}
	return platform.SeedRefusePlatformBases(local, origin)
}

// seedBrowserBaseDockerfile is qits-build-images-oci's browser base as browserBaseSeed builds it.
func seedBrowserBaseDockerfile(committed, origin string) (string, error) {
	local, err := platform.SeedRefuseServers(platform.SeedRewrite(committed), origin)
	if err != nil {
		return "", err
	}
	return platform.SeedRefusePlatformBases(local, origin)
}

// seedWorkspaceDockerfile is qits-workspace-godaemon's Dockerfile as workspaceImageSeed builds it.
func seedWorkspaceDockerfile(committed, origin string, modules []model.GoModule, base string) (string, error) {
	local, err := platform.SeedLocalGo(platform.SeedRewrite(committed), origin, modules)
	if err != nil {
		return "", err
	}
	if local, err = platform.SeedLocalBase(local, origin, "WORKSPACE_BASE", base); err != nil {
		return "", err
	}
	return platform.SeedRefusePlatformBases(local, origin)
}

// seedWorkspaceBaseDockerfile is qits-workspace-oci's Dockerfile as workspaceBaseSeed builds it:
// on this run's own browser base, with this run's own qits binary.
func seedWorkspaceBaseDockerfile(committed, origin, browserBase string, cli seedCliPin) (string, error) {
	local, err := platform.SeedLocalBase(platform.SeedRewrite(committed), origin, "BROWSER_BASE", browserBase)
	if err != nil {
		return "", err
	}
	if cli.Image {
		local, err = platform.SeedLocalBase(local, origin, SeedCliImageArg, seedImage(SeedCliImage, cli.Version))
	} else {
		local, err = platform.SeedLocalCli(local, origin, cli.Version)
	}
	if err != nil {
		return "", err
	}
	if local, err = platform.SeedRefuseServers(local, origin); err != nil {
		return "", err
	}
	return platform.SeedRefusePlatformBases(local, origin)
}

// browserBaseSeed is qits/build-images/node-browser-base AT EVERY VERSION A WORKSPACE BASE STARTS
// FROM, built from qits-build-images-oci's TAG — the step images build its main, but this one is
// pinned by version — and exported to platform.DockerOCISeedVolume for the base's build to start
// from. Upstream bases and public package mirrors only.
func (s *seedPhases) browserBaseSeed() engine.Phase {
	return engine.Phase{ID: "seed-node-browser-base", Title: "build the browser base the workspace bases start from",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := s.boot
			closure, err := s.workspaceImages(ctx)
			if err != nil {
				return err
			}
			var built []string
			for _, version := range closure.BrowserBases {
				image := seedImage(SeedBrowserBaseImage, version)
				if s.baseHeld(ctx, SeedBrowserBaseImage, version) {
					if err := s.tagPublic(ctx, pc, SeedBrowserBaseImage, version); err != nil {
						return err
					}
					pc.Log("  " + image + ": held")
					continue
				}
				origin := model.Repo("oci") + "@" + version + "/" + SeedBrowserBaseDockerfile
				committed, found := b.Git.FileAt(ctx, b.State.RepoDir("oci"), version, SeedBrowserBaseDockerfile)
				if !found {
					return errors.New("a workspace base starts from " + image + " and the " +
						model.Repo("oci") + " checkout has no " + SeedBrowserBaseDockerfile +
						" at that tag. Fetch its tags and rerun")
				}
				dockerfile, err := seedBrowserBaseDockerfile(committed, origin)
				if err != nil {
					return err
				}
				if err := s.inTree(ctx, pc, "oci", version, func(tree string) error {
					pc.Status("building " + image)
					return Must(b.Docker.BuildSeedImage(ctx, image, dockerfile, tree, nil, map[string]string{},
						nil, seedLayout(SeedBrowserBaseImage, version), "", pc.Log),
						"the build of "+image+" failed")
				}); err != nil {
					return err
				}
				if err := s.tagPublic(ctx, pc, SeedBrowserBaseImage, version); err != nil {
					return err
				}
				built = append(built, version)
			}
			if len(built) == 0 {
				return engine.Skip("held: " + strings.Join(closure.BrowserBases, ", "))
			}
			pc.Note(strings.Join(built, ", "))
			return nil
		}}
}

// workspaceBaseSeed is qits/workspace-base AT EVERY VERSION AN IMAGE THE PLATFORM STARTS IS BUILT
// ON, from qits-workspace-oci's tag: FROM the browser base this run exported, with the qits binary
// qitsCliSeed built. That comes from the exported SeedCliImage, or, for a base with the old pom
// pin, from the build context. Exported to platform.DockerOCISeedVolume too, for the workspace and
// agent images.
func (s *seedPhases) workspaceBaseSeed() engine.Phase {
	return engine.Phase{ID: "seed-workspace-base",
		Title: "build the workspace bases the workspace and agent images start from",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			closure, err := s.workspaceImages(ctx)
			if err != nil {
				return err
			}
			var built []string
			versions := seedSortedKeys(closure.Bases)
			for _, version := range versions {
				image := seedImage(SeedWorkspaceBaseImage, version)
				if s.baseHeld(ctx, SeedWorkspaceBaseImage, version) {
					if err := s.tagPublic(ctx, pc, SeedWorkspaceBaseImage, version); err != nil {
						return err
					}
					pc.Log("  " + image + ": held")
					continue
				}
				if err := s.buildWorkspaceBase(ctx, pc, version, closure.Bases[version]); err != nil {
					return err
				}
				if err := s.tagPublic(ctx, pc, SeedWorkspaceBaseImage, version); err != nil {
					return err
				}
				built = append(built, version)
			}
			if len(built) == 0 {
				return engine.Skip("held: " + strings.Join(versions, ", "))
			}
			pc.Note(strings.Join(built, ", "))
			return nil
		}}
}

// buildWorkspaceBase is one version of workspaceBaseSeed's loop, on the browser base it starts
// from.
func (s *seedPhases) buildWorkspaceBase(ctx context.Context, pc engine.PhaseContext, version, browser string) error {
	b := s.boot
	image := seedImage(SeedWorkspaceBaseImage, version)
	origin := model.Repo("oci-workspace") + "@" + version + "/Dockerfile"
	repo := b.State.RepoDir("oci-workspace")
	committed, _ := b.Git.FileAt(ctx, repo, version, "Dockerfile")
	pom, _ := b.Git.FileAt(ctx, repo, version, platform.PinnedVersionsRootPom)
	cli, err := seedCliPinOf(committed, pom, origin)
	if err != nil {
		return err
	}
	browserBase, err := s.localBase(ctx, SeedBrowserBaseImage, browser, "seed-node-browser-base")
	if err != nil {
		return err
	}
	bases := []platform.DockerLocalBase{browserBase}
	binary := s.cliBinary(cli.Version)
	if cli.Image {
		cliBase, err := s.localBase(ctx, SeedCliImage, cli.Version, "seed-qits-cli")
		if err != nil {
			return err
		}
		bases = append(bases, cliBase)
	} else if !seedRegularFile(binary) {
		return errors.New(origin + " carries the qits binary " + cli.Version + ", which is not at " +
			binary + ". seed-qits-cli builds it — it did not run, or did not finish")
	}
	dockerfile, err := seedWorkspaceBaseDockerfile(committed, origin, bases[0].Reference, cli)
	if err != nil {
		return err
	}
	return s.inTree(ctx, pc, "oci-workspace", version, func(tree string) error {
		if !cli.Image {
			content, err := os.ReadFile(binary)
			if err != nil {
				return err
			}
			into := filepath.Join(tree, "qits")
			if err := os.WriteFile(into, content, 0o755); err != nil {
				return err
			}
			if err := os.Chmod(into, 0o755); err != nil {
				return err
			}
		}
		pc.Status("building " + image + " (qits " + cli.Version + ")")
		return Must(b.Docker.BuildSeedImage(ctx, image, dockerfile, tree,
			[]string{"QITS_CLI_VERSION=" + cli.Version}, map[string]string{}, bases,
			seedLayout(SeedWorkspaceBaseImage, version), "", pc.Log),
			"the build of "+image+" failed")
	})
}

// workspaceImageSeed is qits/workspace AT EVERY VERSION A CONSUMER PINS, FROM
// qits-workspace-godaemon's TAG (qits-4214): a Go build out of the qits-maven-seed volume, on the
// workspace base this run exported. Tagged under the registry name the consumers start it by —
// registry.qits.<domain>, the one images-publish pushes too — so a target finds it on this host
// and pulls nothing.
func (s *seedPhases) workspaceImageSeed() engine.Phase {
	return engine.Phase{ID: "seed-workspace", Title: "build the workspace images the platform starts",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := s.boot
			closure, err := s.workspaceImages(ctx)
			if err != nil {
				return err
			}
			var built []string
			versions := seedSortedKeys(closure.Workspaces)
			for _, version := range versions {
				image := seedImage(SeedWorkspaceImage, version)
				public, err := s.publicName(SeedWorkspaceImage, version)
				if err != nil {
					return err
				}
				tags := []string{public}
				if b.Docker.ImageExists(ctx, image) {
					if err := s.tag(ctx, pc, image, tags); err != nil {
						return err
					}
					pc.Log("  " + image + ": held")
					continue
				}
				origin := model.Repo(model.WorkspaceDaemon) + "@" + version + "/" + SeedWorkspaceDockerfile
				base, err := s.localBase(ctx, SeedWorkspaceBaseImage, closure.Workspaces[version], "seed-workspace-base")
				if err != nil {
					return err
				}
				if err := s.inTree(ctx, pc, model.WorkspaceDaemon, version, func(tree string) error {
					modules, err := seedGoSeedModules(tree)
					if err != nil {
						return err
					}
					committed, _ := b.Git.FileAt(ctx, b.State.RepoDir(model.WorkspaceDaemon), version,
						SeedWorkspaceDockerfile)
					dockerfile, err := seedWorkspaceDockerfile(committed, origin, modules, base.Reference)
					if err != nil {
						return err
					}
					if len(modules) > 0 {
						pc.Status("copying " + model.Repo(model.WorkspaceDaemon) +
							"'s platform Go modules into " + SeedSeedRepoVolume)
						if err := s.goSources(ctx, pc, modules); err != nil {
							return err
						}
					}
					pc.Status("Go build of " + image)
					return Must(b.Docker.BuildSeedImage(ctx, image, dockerfile, tree,
						[]string{"QITS_VERSION=" + version}, seedVolumeContexts(),
						[]platform.DockerLocalBase{base}, "", "", pc.Log),
						"the build of "+image+" failed")
				}); err != nil {
					return err
				}
				if err := s.tag(ctx, pc, image, tags); err != nil {
					return err
				}
				built = append(built, version)
			}
			if len(built) == 0 {
				return engine.Skip("held: " + strings.Join(versions, ", "))
			}
			pc.Note(strings.Join(built, ", "))
			return nil
		}}
}

