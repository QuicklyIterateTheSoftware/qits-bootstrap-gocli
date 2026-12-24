package phases

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// --- the musl toolchain -------------------------------------------------------------------------

// SeedToolchainDockerfile is the Dockerfile that pins the two toolchain tarballs:
// qits-mirror-node-daemon's, the last native Java image of the platform (qits-4858) and gone once
// qits-system pins the Go mirror (qits-5049).
const SeedToolchainDockerfile = "docker/Dockerfile"

// SeedToolchainOrigin is what a refusal calls that file.
var SeedToolchainOrigin = model.Repo(SeedMirrorNodeDaemon) + "/" + SeedToolchainDockerfile

// toolchainSeed is THE MUSL TOOLCHAIN AND THE ZLIB SOURCE, FROM UPSTREAM INTO THE FILE REPOSITORY,
// BEFORE THE NODE MIRROR'S IMAGE ASKS FOR THEM.
//
// A native image's Dockerfile reads those two tarballs out of the platform's own Maven store since
// 2026-09-05, and nothing in the estate uploads them, so a fresh host's store has neither. This
// phase gives the seed's own build of the mirror (mirrorNodeImages) its copy, and store-seed puts
// the same two in the store, where the mirror's releases read them.
//
// ONLY FOR A JAVA BUILD OF THIS BOOT (toolchainWanted). With the Go mirror pinned nothing here reads
// them, so nothing is downloaded and the store gets none: a later release of the Java mirror on that
// platform would not build.
//
// DOWNLOADED, CHECKED AGAINST THE CONSUMING REPOSITORY'S OWN PIN, AND ONLY THEN DEPLOYED.
// platform.ReadMuslToolchain reads the size and the sha256 out of the Dockerfile that consumes the
// bytes, because that is where they belong; this phase refuses to deploy anything that does not
// hash to them. Ninety megabytes from a community host is exactly the fetch a checksum is for.
//
// deploy:deploy-file INTO file:///repo, so the volume gets the shape a hand upload left on the live
// platform — the tarball, its .sha1 and .md5, a generated pom and the metadata — and store-seed
// carries all of it into the store. A seed build's `ADD $MUSL_URL` and `ADD $ZLIB_URL` are
// rewritten into copies out of that volume (platform.SeedLocalToolchain), so no server is dialled
// for them. Whatever the volume already holds is skipped, one file at a time.
func (s *seedPhases) toolchainSeed() engine.Phase {
	return engine.Phase{ID: "seed-toolchain",
		Title: "seed the musl toolchain tarballs the node mirror is built with",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := s.boot
			wanted, err := s.toolchainWanted(ctx)
			if err != nil {
				return err
			}
			if !wanted {
				return engine.Skip("nothing this boot builds needs it: qits-system pins no Java node " +
					"mirror, and no workspace base carries a Java qits")
			}
			repo := b.State.RepoDir(SeedMirrorNodeDaemon)
			content, err := os.ReadFile(filepath.Join(repo, SeedToolchainDockerfile))
			if err != nil {
				return err
			}
			declared, err := platform.ReadMuslToolchain(string(content), SeedToolchainOrigin)
			if err != nil {
				return err
			}
			b.Docker.EnsureVolume(ctx, SeedSeedRepoVolume, pc.Log)
			b.Docker.EnsureVolume(ctx, SeedMavenCacheVolume, pc.Log)
			paths := make([]string, 0, len(declared))
			for _, tarball := range declared {
				paths = append(paths, tarball.StorePath())
			}
			inFileRegistry := s.fileRegistryHolds(ctx, paths)
			var missing []platform.MuslTarball
			for _, tarball := range declared {
				seeded := seedContains(inFileRegistry, tarball.StorePath())
				state := "to seed"
				if seeded {
					state = "held"
				}
				pc.Log("  " + tarball.StorePath() + " — file registry: " + state)
				if !seeded {
					missing = append(missing, tarball)
				}
			}
			if len(missing) == 0 {
				return engine.Skip("the file registry holds both toolchain tarballs")
			}
			pc.Status("downloading and seeding " + strconv.Itoa(len(missing)) + " tarball(s)")
			cid, err := s.create(ctx, pc, seedTemporary("maven:3.9-eclipse-temurin-25").
				User("root").Entrypoint("sh").
				Volume(SeedSeedRepoVolume+":/repo").Volume(SeedMavenCacheMount).
				Args("-c", seedToolchainScript(missing)))
			if err != nil {
				return err
			}
			if err := s.startAndReap(ctx, pc, cid, "seeding the musl toolchain failed"); err != nil {
				return err
			}
			pc.Note(strconv.Itoa(len(missing)) + " tarball(s) seeded")
			return nil
		}}
}

// toolchainWanted is whether this boot builds anything with the two tarballs: the Java node mirror,
// or the Java qits binary of a workspace base with the old pom pin.
func (s *seedPhases) toolchainWanted(ctx context.Context) (bool, error) {
	mirrors, err := s.mirrorNodePins(ctx)
	if err != nil {
		return false, err
	}
	for _, pin := range mirrors {
		if pin.Java {
			return true, nil
		}
	}
	workspace, err := s.workspaceImages(ctx)
	if err != nil {
		return false, err
	}
	for _, version := range workspace.Cli {
		if !seedContains(workspace.CliImages, version) {
			return true, nil
		}
	}
	return false, nil
}

// fileRegistryHolds is which of these paths the file repository already holds. It is a volume
// rather than a server, so the question is a `test -f` in ONE throwaway container for every path,
// on the image the phase is about to use anyway. A probe that fails answers "none", which costs a
// rebuild.
func (s *seedPhases) fileRegistryHolds(ctx context.Context, storePaths []string) []string {
	command, err := seedFileRegistryProbeCommand(storePaths)
	if err != nil {
		return nil
	}
	result := s.boot.Docker.Run(ctx, proc.CmdOf(command).
		WithCaptureLimit(len(storePaths)+100), nil)
	if !result.OK() {
		return nil
	}
	var held []string
	for _, line := range result.Captured {
		if line = strings.TrimSpace(line); line != "" {
			held = append(held, line)
		}
	}
	return held
}

// seedToolchainScript is download, verify, deploy — one block per tarball, in one container, into
// the file repository.
//
// The deploy plugin is PINNED rather than resolved as deploy:deploy-file would: a prefix goal asks
// the repository which version is newest. It comes from Maven Central direct, with no settings file
// at all. -DgeneratePom is left at its default so the volume gets the pom and the checksums a Maven
// client expects beside an artifact.
func seedToolchainScript(tarballs []platform.MuslTarball) string {
	var script strings.Builder
	script.WriteString("set -eu\n")
	for _, tarball := range tarballs {
		script.WriteString("echo \"downloading " + tarball.FileName + " from " + tarball.Upstream + "\"\n" +
			"curl -fsSL --retry 3 --retry-delay 5 -o /tmp/" + tarball.FileName + " '" + tarball.Upstream + "'\n" +
			// The pin is the consuming repository's, and it is checked before anything is
			// deployed: what lands in the volume reaches the store, and a store is forever.
			"echo \"" + tarball.SHA256 + "  /tmp/" + tarball.FileName + "\" | sha256sum -c -\n" +
			"mvn -B -ntp" +
			" org.apache.maven.plugins:maven-deploy-plugin:3.1.2:deploy-file" +
			" -Dfile=/tmp/" + tarball.FileName +
			" -DgroupId=" + tarball.GroupID() +
			" -DartifactId=" + tarball.ArtifactID +
			" -Dversion=" + tarball.Version +
			" -Dpackaging=" + tarball.Extension +
			" -DrepositoryId=seed -Durl=file:///repo" +
			SeedMavenRepoLocal + "\n")
	}
	return script.String()
}
