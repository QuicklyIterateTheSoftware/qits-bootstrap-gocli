//go:build port_seed

package phases

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// SeedStepImages is the step images a bootstrap builds, each qits/build-images/<name>:latest.
//
// CI-SLOT IS THE ONE A RUN REALLY USES SINCE THE CI STEP (qits-1547). Every step of a run executes
// in one qits/build-images/ci-slot container its lease starts, and qits-release pins ci-slot:latest
// by digest — so a store without it is a first release that never runs. The others are still built
// for the recipes that name them.
var SeedStepImages = []string{"ci-base", "maven-base", "userflows-base",
	"node-base", "node-docker-base", "ci-slot"}

// seedStepImageTarget is the stage a step image is exported from, or "" for its Dockerfile's last.
// ci-slot's last stage is check, the release's tool check, which nothing exports; the image is the
// ci-slot stage, as its own release builds it.
func seedStepImageTarget(name string) string {
	if name == "ci-slot" {
		return "ci-slot"
	}
	return ""
}

// seedStepImageLayout is the layout a step image is also exported to, or "". Only ci-slot:
// release-tools starts from it (qits-4061).
func seedStepImageLayout(name string) string {
	if name == "ci-slot" {
		return seedLayout("qits/build-images/ci-slot", "latest")
	}
	return ""
}

// SeedReleaseSeedImage is the seed build of qits-release, which release-tools copies its binary
// from.
const SeedReleaseSeedImage = "qits/" + model.Release + ":latest"

// SeedReleaseToolsImage is the image qits-release runs its own steps in: its config default
// (qits-4061).
const SeedReleaseToolsImage = "qits/build-images/release-tools"

// SeedReleaseToolsDockerfile is the file in qits-build-images-oci that builds
// SeedReleaseToolsImage.
const SeedReleaseToolsDockerfile = "release-tools.Dockerfile"

// releaseToolsImage is the phase step-image-release-tools: QITS/BUILD-IMAGES/RELEASE-TOOLS:LATEST,
// WHICH EVERY qits-release STEP RUNS IN (qits-4061). It is ci-slot with the qits-release binary in
// it. Its Dockerfile names both as build arguments; the seed points each at this run's own build,
// read from platform.DockerOCISeedVolume, so nothing is pulled from a registry. Tagged under the
// registry host as well, and images-publish pushes it with the step images.
func (s *seedPhases) releaseToolsImage() engine.Phase {
	return engine.Phase{ID: "step-image-release-tools", Title: "build " + SeedReleaseToolsImage + ":latest",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := s.boot
			oci := b.State.RepoDir("oci")
			dockerfile, err := seedReleaseToolsDockerfile(oci)
			if err != nil {
				return err
			}
			release, err := s.localBase(ctx, "qits/"+model.Release, "latest", "seed-image-"+model.Release)
			if err != nil {
				return err
			}
			ciSlot, err := s.localBase(ctx, "qits/build-images/ci-slot", "latest", "step-image-ci-slot")
			if err != nil {
				return err
			}
			tag := SeedReleaseToolsImage + ":latest"
			pc.Status("building " + tag)
			if err := Must(b.Docker.BuildSeedImage(ctx, tag, dockerfile, oci, nil, map[string]string{},
				[]platform.DockerLocalBase{release, ciSlot}, "", "", pc.Log), "build of "+tag+" failed"); err != nil {
				return err
			}
			registryHost, err := b.RegistryHost()
			if err != nil {
				return err
			}
			return Must(b.Docker.Tag(ctx, tag, registryHost+"/"+tag, pc.Log),
				"tagging "+tag+" under the registry host failed")
		}}
}

// seedReleaseToolsDockerfile is the Dockerfile releaseToolsImage builds, from the
// qits-build-images-oci checkout. Java: the releaseToolsDockerfile(Path) overload.
func seedReleaseToolsDockerfile(oci string) (string, error) {
	file := filepath.Join(oci, SeedReleaseToolsDockerfile)
	origin := model.Repo("oci") + "/" + SeedReleaseToolsDockerfile
	if info, err := os.Stat(file); err != nil || !info.Mode().IsRegular() {
		return "", errors.New(origin + " is missing, so the image every " +
			"qits-release step runs in cannot be built")
	}
	dockerfile, err := platform.SeedRead(file)
	if err != nil {
		return "", err
	}
	return seedReleaseToolsDockerfileOf(dockerfile, origin, SeedReleaseSeedImage,
		seedImage("qits/build-images/ci-slot", "latest"))
}

// seedReleaseToolsDockerfileOf is release-tools.Dockerfile with both bases pointed at this run's
// builds. Java: the releaseToolsDockerfile(String, String, String, String) overload.
func seedReleaseToolsDockerfileOf(dockerfile, origin, release, ciSlot string) (string, error) {
	local, err := platform.SeedLocalBase(dockerfile, origin, "QITS_RELEASE_IMAGE", release)
	if err != nil {
		return "", err
	}
	local, err = platform.SeedLocalBaseUnset(local, origin, "CI_SLOT_IMAGE", ciSlot)
	if err != nil {
		return "", err
	}
	return platform.SeedRefusePlatformBases(local, origin)
}

// seedStepImageDockerfile is the file a step image is built from, or a refusal when it is gone or
// lost the stage seedStepImageTarget exports.
func seedStepImageDockerfile(oci, name string) (string, error) {
	file := filepath.Join(oci, name, "Dockerfile")
	origin := model.Repo("oci") + "/" + name + "/Dockerfile"
	if info, err := os.Stat(file); err != nil || !info.Mode().IsRegular() {
		return "", errors.New(origin + " is missing, so qits/build-images/" + name +
			" cannot be built")
	}
	if target := seedStepImageTarget(name); target != "" {
		content, err := os.ReadFile(file)
		if err != nil {
			return "", err
		}
		if _, err := platform.SeedRequireStage(string(content), origin, target); err != nil {
			return "", err
		}
	}
	return file, nil
}

// stepImage is the phase step-image-<name>: the step images pipeline configs name. qits-oci is
// their single source of truth, but the first ci-base cannot be built by the pipeline that needs
// ci-base to run.
func (s *seedPhases) stepImage(name string) engine.Phase {
	return engine.Phase{ID: "step-image-" + name, Title: "build qits/build-images/" + name + ":latest",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := s.boot
			oci := b.State.RepoDir("oci")
			dockerfile, err := seedStepImageDockerfile(oci, name)
			if err != nil {
				return err
			}
			// The Dockerfile is a file IN the context here, so it is named rather than rewritten
			// in memory: no mirror prefix of a committed FROM has to change for a step image.
			result := b.Docker.BuildWithFile(ctx, "qits/build-images/"+name+":latest",
				dockerfile, oci, nil, seedStepImageTarget(name), seedStepImageLayout(name), pc.Log)
			if err := Must(result, "build of qits/build-images/"+name+" failed"); err != nil {
				return err
			}
			// A step's unqualified qits/* image is resolved against the registry host, so a run
			// pulls registry.qits.<domain>/qits/build-images/<name>. The seed loads it into the
			// host daemon under the bare tag and the fresh registry has not got it, so tag it under
			// the registry host too: docker run then finds it locally, before any pull. This is
			// the seed's pull+retag — and the tag the images-publish phase pushes, because a run is
			// refused until the STORE answers for the image too. A tag is a local name, not a dial.
			registryHost, err := b.RegistryHost()
			if err != nil {
				return err
			}
			return Must(b.Docker.Tag(ctx, "qits/build-images/"+name+":latest",
				registryHost+"/qits/build-images/"+name+":latest", pc.Log),
				"tagging qits/build-images/"+name+" under the registry host failed")
		}}
}
