//go:build port_seed && !port_pipeline

package phases

// STAND-INS FOR THE PipelinePhases NAMES THE WORKSPACE-SIDE SEEDS CALL, so the SeedPhases port
// compiles and tests on its own tag. Each is named as the cross-class rule gives the Java, and
// ported faithfully from PipelinePhases.java, whose bodies are a line or two; the port_pipeline
// files replace them, and this file drops out of any build that has that tag.

import "qits.wohlben.eu/qits-bootstrap-gocli/internal/model"

// pipelineStoreImage is PipelinePhases.StoreImage: one image the store has to answer for, its
// repository and its tag.
type pipelineStoreImage struct {
	Repository string
	Tag        string
}

// reference is the image as the host daemon pushes it, under the registry host.
func (i pipelineStoreImage) reference(registryHost string) string {
	return registryHost + "/" + i.Repository + ":" + i.Tag
}

// pipelineSeedStoreImage is PipelinePhases.seedStoreImage: the seed build of one application, as
// SeedPhases.seedImage tags it.
func pipelineSeedStoreImage(name, version string) pipelineStoreImage {
	return pipelineStoreImage{Repository: "qits/" + model.Application(name), Tag: version}
}

// pipelineStoreImagesWith is PipelinePhases.storeImages(runnerVersion, workspace): the step images,
// release-tools and the target's runner image, in the order they are asked for and pushed, then
// the workspace-side images phase 1 built.
func pipelineStoreImagesWith(runnerVersion string, workspace []pipelineStoreImage) []pipelineStoreImage {
	var images []pipelineStoreImage
	for _, name := range SeedStepImages {
		images = append(images, pipelineStoreImage{Repository: "qits/build-images/" + name, Tag: "latest"})
	}
	// Every qits-release step runs in it (qits-4061).
	images = append(images, pipelineStoreImage{Repository: SeedReleaseToolsImage, Tag: "latest"})
	images = append(images, pipelineStoreImage{Repository: SeedSystemRunnerImage, Tag: runnerVersion})
	return append(images, workspace...)
}
