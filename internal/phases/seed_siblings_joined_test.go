//go:build port_seed && port_pipeline && port_rest

package phases

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// TestSeedSiblingsJoined is the case of SeedSiblingsTest that needs PipelinePhases' own code, the
// storeImages the publishing phases push: behind the joined tags until the three ports are one.
// See TestSeedSiblings.
func TestSeedSiblingsJoined(t *testing.T) {
	r := seedSibStand(t)
	if r == nil {
		return
	}
	r.check(t, "images-publish", "", "the platform images the train's Dockerfiles pin", r.trainImages)
}

// trainImages: EVERY PLATFORM IMAGE VERSION A REPOSITORY OF THE TRAIN PINS IS ONE THIS BOOT PUTS
// INTO THE NEW STORE (qits-4828): its release builds from it there. Every other one is named with
// the files that pin it.
func (r *seedSibRun) trainImages() error {
	pins, err := r.s.trainImagePins(r.ctx)
	if err != nil {
		return err
	}
	for _, pin := range pins {
		fmt.Println("        " + pin.Image.Repository + ":" + pin.Image.Tag + " <- " + strings.Join(pin.Files, ", "))
	}
	if len(pins) == 0 {
		return errors.New("no Dockerfile pins a platform image, so none was read")
	}
	missing, err := r.s.unprovidedImages(r.ctx)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return errors.New("no phase puts these into the new store: " + strings.Join(missing, "; "))
	}
	// And the two publishing phases really push what the check above counts on.
	runner, err := seedSystemRunnerVersion(r.b)
	if err != nil {
		return err
	}
	workspace, err := r.s.workspaceStoreImages(r.ctx)
	if err != nil {
		return err
	}
	pushed := pipelineStoreImagesWith(runner, workspace)
	for _, name := range model.SeedDeployed {
		pushed = append(pushed, pipelineSeedStoreImage(name, model.NewestRelease(
			r.b.Git.TagsNewestFirst(r.ctx, r.b.State.RepoDir(name), "main"))))
	}
	for _, pin := range pins {
		found := false
		for _, image := range pushed {
			found = found || image == pin.Image
		}
		if !found {
			missing = append(missing, pin.Image.Repository+":"+pin.Image.Tag+" (pinned by "+
				strings.Join(pin.Files, ", ")+")")
		}
	}
	if len(missing) > 0 {
		return errors.New("no phase pushes these into the new store: " + strings.Join(missing, "; "))
	}
	return nil
}
