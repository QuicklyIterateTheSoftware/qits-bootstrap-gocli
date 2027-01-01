package phases

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// --- the images the platform starts workspaces and agents from (qits-889) -------------------

// SeedWorkspaceImageArg is WHERE THE GO SERVICES PIN qits/workspace — qits-projects (qits-4214)
// and qits-workspaces (qits-3931): the default of this build argument in their
// SeedGoWorkspaceImageFile, a registry reference ending in qits/workspace:<version>. The service
// embeds the file and starts that version, unless QITS_WORKSPACES_IMAGE_VERSION_OVERRIDE says
// otherwise, and the seed sets no override, so the seed builds that version.
const SeedWorkspaceImageArg = "WORKSPACE_IMAGE"

// SeedGoWorkspaceImageFile is the file of a Go service that holds SeedWorkspaceImageArg.
// qits-workspaces held a Go constant in internal/config/lifecycle.go until qits-3931.
const SeedGoWorkspaceImageFile = "docker/Dockerfile"

// SeedProjectsWorkspaceImagePinsFile is where qits-projects-goservice holds SeedWorkspaceImageArg
// once it adopts the shared go-service Dockerfile and deletes docker/Dockerfile (qits-3026).
// Lives directly in docker/ beside docker/pin.go so both qits-maintenance and graph.ReadManifests
// discover it automatically.
const SeedProjectsWorkspaceImagePinsFile = "docker/Dockerfile.pins"

// SeedCliImageArg is how qits-workspace-oci pins the qits binary (qits-4393): the default of this
// build argument is the image SeedCliImage at the CLI's version.
const SeedCliImageArg = "QITS_CLI_IMAGE"

// SeedCliImage is the CLI's MCP service, which holds the qits binary at /work/qits.
const SeedCliImage = "qits/qits-platform-access-mcp-service"

var seedCliVersion = regexp.MustCompile(`^[0-9][0-9.]*$`)

// seedCliPinOf is the version of the qits binary one workspace base carries, from its Dockerfile.
// Java: SeedPhases.cliPin.
//
// A release of qits-workspace-oci from before qits-4393 has no SeedCliImageArg: its pom pins the
// Java qits, a musl native build that this boot no longer makes (qits-5049). It is refused.
func seedCliPinOf(dockerfile, base string) (string, error) {
	reference, ok := platform.SeedArgDefault(dockerfile, SeedCliImageArg)
	if !ok {
		return "", errors.New(base + " has no `ARG " + SeedCliImageArg + "` in its Dockerfile, so this " +
			"boot cannot tell which qits binary it carries. A release from before that argument carries " +
			"the retired Java qits, which nothing builds any more. Pin a qits/workspace whose base has " +
			"the argument and rerun")
	}
	version, tagged := platform.SeedTagOf(reference)
	if !tagged || !seedCliVersion.MatchString(version) ||
		!strings.HasSuffix(reference, "/"+SeedCliImage+":"+version) {
		return "", errors.New(base + " pins `ARG " + SeedCliImageArg + "=" + reference +
			"`, which names no released " + SeedCliImage)
	}
	return version, nil
}

// SeedWorkspaceImageConsumers is the services that start a container from qits/workspace at the
// version they pin: qits-workspaces-goservice its workspaces, in its Dockerfile
// (SeedGoWorkspaceImageFile, qits-3931). The Java qits-projects pinned it for its refinement
// rooms; the Go one (qits-3398) pins none in its build, so it left this list.
//
// THE GO qits-system IS NOT ONE (qits-4784). It carries a version for its login probe, read only
// until a lease or a release names a newer one, and that version was released by the retired
// qits-workspace-daemon: no repository of a fresh platform can build it. The train releases
// qits/workspace, and the probe uses that.
var SeedWorkspaceImageConsumers = []string{model.Workspaces}

// seedWorkspaceImagePin is the workspace image version one consumer pins, or "" when it has no
// SeedGoWorkspaceImageFile, whose text pinFile is ("" for no file — Java: null).
//
// The error is a file without the argument, or a pin that is no release of qits/workspace.
func seedWorkspaceImagePin(consumer, pinFile string) (string, error) {
	if pinFile == "" {
		return "", nil
	}
	version, err := seedWorkspaceImageArg(pinFile, consumer)
	if err != nil {
		return "", err
	}
	if version == "" {
		return "", errors.New(model.Repo(consumer) + "'s " + SeedGoWorkspaceImageFile +
			" declares no `ARG " + SeedWorkspaceImageArg + "=…/qits/workspace:<release>`, so this boot " +
			"cannot tell which qits/workspace it starts. The pin moved: teach " +
			"SeedPhases.workspaceImagePin the new place")
	}
	return version, nil
}

// seedWorkspaceImageArg is the qits/workspace version a Go service's Dockerfile pins in
// SeedWorkspaceImageArg, or "" when it declares none.
//
// The error is a default that names no released qits/workspace.
func seedWorkspaceImageArg(dockerfile, consumer string) (string, error) {
	return seedWorkspaceImageArgAt(dockerfile, consumer, SeedGoWorkspaceImageFile)
}

func seedWorkspaceImageArgAt(dockerfile, consumer, file string) (string, error) {
	if file == "" {
		file = SeedGoWorkspaceImageFile
	}
	reference, ok := platform.SeedArgDefault(dockerfile, SeedWorkspaceImageArg)
	if !ok {
		return "", nil
	}
	pin := seedWorkspaceImageReference.FindStringSubmatch(reference)
	if pin == nil {
		return "", errors.New(model.Repo(consumer) + "'s " + file + " pins `ARG " +
			SeedWorkspaceImageArg + "=" + reference + "`, which names no released qits/workspace. " +
			"Release the image, bump the pin and rerun")
	}
	return pin[1], nil
}

// SeedWorkspaceDockerfile is where qits-workspace-godaemon keeps the Dockerfile of qits/workspace.
const SeedWorkspaceDockerfile = "docker/Dockerfile"

// SeedBrowserBaseDockerfile is where qits-build-images-oci keeps the browser base
// qits/workspace-base starts from.
const SeedBrowserBaseDockerfile = "node-browser-base/Dockerfile"

// SeedBackupRunnerDockerfile is where qits-build-images-oci keeps the backup runner image
// qits-orchestrator's backup and restore-test processes run on (qits-6060).
const SeedBackupRunnerDockerfile = "backup-runner/Dockerfile"

const (
	SeedBrowserBaseImage   = "qits/build-images/node-browser-base"
	SeedBackupRunnerImage  = "qits/build-images/backup-runner"
	SeedWorkspaceBaseImage = "qits/workspace-base"
	SeedWorkspaceImage     = "qits/workspace"
)

// seedWorkspaceImageReference is [<registry>/]qits/workspace:<release>, the whole reference. A
// registry has a dot or a port in its name.
var seedWorkspaceImageReference = regexp.MustCompile(
	`^(?:[^/]*[.:][^/]*/)?` + regexp.QuoteMeta(SeedWorkspaceImage) + `:([0-9][0-9.]*)$`)

// seedWorkspaceImages is EVERY VERSION OF EVERY WORKSPACE-SIDE IMAGE THE PLATFORM NEEDS, closed
// over their bases (qits-889, qits-4214) — read from the checkouts, never guessed:
//   - qits/workspace at every version a consumer pins (seedWorkspaceImagePin) and at the version
//     qits-projects pins in SeedWorkspaceImageArg — the image the platform STARTS, under
//     registry.qits.<domain>/qits/workspace:<pin>;
//   - qits/workspace-base at every version those images' Dockerfiles name at their tags
//     (ARG WORKSPACE_BASE);
//   - qits/build-images/node-browser-base and the qits binary at what each base's tag names
//     (ARG BROWSER_BASE, seedCliPinOf).
//
// Lists keep first-seen order and hold each version once. Java: SeedPhases.WorkspaceImages.
type seedWorkspaceImages struct {
	// Cli is every version of the qits binary, which a base copies from SeedCliImage.
	Cli          []string
	BrowserBases []string
	// Bases is workspace-base version → the browser-base version it starts from.
	Bases map[string]string
	// Workspaces is workspace version → the workspace-base version it starts from.
	Workspaces map[string]string
}

// seedReleaseFiles is the checkout reads seedWorkspaceImagesOf needs, as a seam a test can
// answer: one file of a repository at a release tag, or false when the tag or the file is not.
// Java: SeedPhases.ReleaseFiles.
type seedReleaseFiles func(repository, version, path string) (string, bool)

// seedWorkspaceImagesOf is seedWorkspaceImages from the consumers' pin files
// (seedWorkspaceImagePin) and the release files they lead to. projectsDockerfile is "" when
// qits-projects has none. A tag that is not in a checkout, or a Dockerfile that names no base,
// stops the boot by name: an image built at anything else is not the image the platform asks for.
// Java: the three-argument SeedPhases.workspaceImages.
func seedWorkspaceImagesOf(consumerPins map[string]string, projectsDockerfile string,
	files seedReleaseFiles) (seedWorkspaceImages, error) {
	return seedWorkspaceImagesOfTrain(consumerPins, projectsDockerfile, nil, files)
}

// seedWorkspaceImagesOfTrain is the same, and every one of these images the train pins
// (trainImagePins, qits-4828). The repositories of the bases pin newer versions on main than the
// releases the consumers lead to, and it is main that the train builds. Java: the four-argument
// SeedPhases.workspaceImages.
func seedWorkspaceImagesOfTrain(consumerPins map[string]string, projectsDockerfile string,
	train []pipelineStoreImage, files seedReleaseFiles) (seedWorkspaceImages, error) {
	return seedWorkspaceImagesOfTrainAt(consumerPins, projectsDockerfile, SeedGoWorkspaceImageFile, train, files)
}

func seedWorkspaceImagesOfTrainAt(consumerPins map[string]string, projectsDockerfile, projectsPinPath string,
	train []pipelineStoreImage, files seedReleaseFiles) (seedWorkspaceImages, error) {
	workspaces := map[string]string{}
	var workspaceOrder []string
	addWorkspace := func(version string) error {
		if _, ok := workspaces[version]; ok {
			return nil
		}
		base, err := seedBaseOf(files, model.WorkspaceDaemon, version, SeedWorkspaceDockerfile, "WORKSPACE_BASE")
		if err != nil {
			return err
		}
		workspaces[version] = base
		workspaceOrder = append(workspaceOrder, version)
		return nil
	}
	for _, consumer := range SeedWorkspaceImageConsumers {
		// A consumer that pins no workspace image starts none, and is owed none.
		version, err := seedWorkspaceImagePin(consumer, consumerPins[consumer])
		if err != nil {
			return seedWorkspaceImages{}, err
		}
		if version == "" {
			continue
		}
		if err := addWorkspace(version); err != nil {
			return seedWorkspaceImages{}, err
		}
	}
	projectsWorkspace, err := seedProjectsWorkspaceImagePinAt(projectsDockerfile, projectsPinPath)
	if err != nil {
		return seedWorkspaceImages{}, err
	}
	if projectsWorkspace != "" {
		if err := addWorkspace(projectsWorkspace); err != nil {
			return seedWorkspaceImages{}, err
		}
	}
	for _, version := range seedVersions(train, SeedWorkspaceImage) {
		if err := addWorkspace(version); err != nil {
			return seedWorkspaceImages{}, err
		}
	}
	bases := map[string]string{}
	var browserOrder, cli []string
	baseVersions := []string{}
	for _, version := range workspaceOrder {
		baseVersions = append(baseVersions, workspaces[version])
	}
	baseVersions = append(baseVersions, seedVersions(train, SeedWorkspaceBaseImage)...)
	for _, base := range baseVersions {
		if _, ok := bases[base]; ok {
			continue
		}
		browser, err := seedBaseOf(files, "oci-workspace", base, "Dockerfile", "BROWSER_BASE")
		if err != nil {
			return seedWorkspaceImages{}, err
		}
		bases[base] = browser
		browserOrder = append(browserOrder, browser)
		dockerfile, _ := files("oci-workspace", base, "Dockerfile")
		version, err := seedCliPinOf(dockerfile, model.Repo("oci-workspace")+"@"+base)
		if err != nil {
			return seedWorkspaceImages{}, err
		}
		cli = seedAddOnce(cli, version)
	}
	for _, version := range seedVersions(train, SeedCliImage) {
		cli = seedAddOnce(cli, version)
	}
	var browserBases []string
	for _, version := range append(browserOrder, seedVersions(train, SeedBrowserBaseImage)...) {
		browserBases = seedAddOnce(browserBases, version)
	}
	return seedWorkspaceImages{Cli: cli, BrowserBases: browserBases,
		Bases: bases, Workspaces: workspaces}, nil
}

// seedAddOnce appends value unless list holds it: a LinkedHashSet's add.
func seedAddOnce(list []string, value string) []string {
	if seedContains(list, value) {
		return list
	}
	return append(list, value)
}

// seedProjectsWorkspaceImagePin is the qits/workspace version qits-projects pins, or "" when it
// pins none (no file — "" — or a Dockerfile without SeedWorkspaceImageArg).
//
// The error is a pin that names no released version.
func seedProjectsWorkspaceImagePin(dockerfile string) (string, error) {
	return seedProjectsWorkspaceImagePinAt(dockerfile, SeedGoWorkspaceImageFile)
}

// seedProjectsWorkspaceImagePinAt is seedProjectsWorkspaceImagePin naming the file read
// (SeedProjectsWorkspaceImagePinsFile or SeedGoWorkspaceImageFile) in any refusal.
func seedProjectsWorkspaceImagePinAt(content, file string) (string, error) {
	if content == "" {
		return "", nil
	}
	return seedWorkspaceImageArgAt(content, model.Projects, file)
}

// seedReadProjectsWorkspacePinFile reads qits-projects-goservice's workspace image pin file:
// docker/Dockerfile.pins once migrated to the shared go-service Dockerfile (qits-3026), falling
// back to docker/Dockerfile during migration. Returns ("", "", nil) when neither exists.
func seedReadProjectsWorkspacePinFile(repo string) (content, path string, err error) {
	for _, candidate := range []string{SeedProjectsWorkspaceImagePinsFile, SeedGoWorkspaceImageFile} {
		text, ok, readErr := seedReadRegularFile(filepath.Join(repo, candidate))
		if readErr != nil {
			return "", "", readErr
		}
		if ok {
			return text, candidate, nil
		}
	}
	return "", "", nil
}

// seedBaseOf is the tag of the platform-built base a release's Dockerfile names in ARG <arg>.
func seedBaseOf(files seedReleaseFiles, repository, version, dockerfile, arg string) (string, error) {
	text, ok := files(repository, version, dockerfile)
	if !ok {
		return "", errors.New("the platform pins " + model.Repo(repository) + " " + version +
			" and the checkout has no " + dockerfile + " at that tag, so there is nothing to build the " +
			"image from. Fetch the tags of " + model.Repo(repository) + " (git fetch --tags) and rerun")
	}
	tag := ""
	if reference, declared := platform.SeedArgDefault(text, arg); declared {
		tag, _ = platform.SeedTagOf(reference)
	}
	if strings.TrimSpace(tag) == "" || strings.Contains(tag, "$") {
		return "", errors.New(model.Repo(repository) + " " + version + "'s " + dockerfile +
			" names no versioned base in `ARG " + arg + "=…:<version>`, so this boot cannot tell which " +
			"one to build it on")
	}
	return tag, nil
}

// workspaceImages is the closure for THIS boot's checkouts.
func (s *seedPhases) workspaceImages(ctx context.Context) (seedWorkspaceImages, error) {
	b := s.boot
	pins := map[string]string{}
	for _, consumer := range SeedWorkspaceImageConsumers {
		pinFile := filepath.Join(b.State.RepoDir(consumer), SeedGoWorkspaceImageFile)
		if content, ok, err := seedReadRegularFile(pinFile); err != nil {
			return seedWorkspaceImages{}, err
		} else if ok {
			pins[consumer] = content
		}
	}
	projectsPinContent, projectsPinPath, err := seedReadProjectsWorkspacePinFile(b.State.RepoDir(model.Projects))
	if err != nil {
		return seedWorkspaceImages{}, err
	}
	train, err := s.trainImagePins(ctx)
	if err != nil {
		return seedWorkspaceImages{}, err
	}
	return seedWorkspaceImagesOfTrainAt(pins, projectsPinContent, projectsPinPath, train.images(),
		func(repository, version, path string) (string, bool) {
			return b.Git.FileAt(ctx, b.State.RepoDir(repository), version, path)
		})
}

// seedReadRegularFile is a regular file's text, and false when there is none.
func seedReadRegularFile(file string) (string, bool, error) {
	info, err := os.Stat(file)
	if err != nil || !info.Mode().IsRegular() {
		return "", false, nil
	}
	content, err := os.ReadFile(file)
	if err != nil {
		return "", false, err
	}
	return string(content), true, nil
}

// cliBinary is where the qits binary of one version is kept between its build and its uses.
func (s *seedPhases) cliBinary(version string) string {
	return filepath.Join(s.boot.State.WrapperDir, ".qits-bootstrap", "qits-cli", version, "qits")
}

// workspaceStoreImages is EVERY IMAGE THE WORKSPACE-SIDE PHASES BUILD, AS THE STORE IS ASKED FOR
// IT — the CLI's images, the browser bases, the workspace bases and the workspace images, each at
// its version, the older qits-release images of pinnedReleaseImages and the node mirror's of
// mirrorNodeImages. images-publish pushes them beside the step images: a release build in phase 4
// starts FROM the bases through the registry, and a target pulls the started images from it.
func (s *seedPhases) workspaceStoreImages(ctx context.Context) ([]pipelineStoreImage, error) {
	closure, err := s.workspaceImages(ctx)
	if err != nil {
		return nil, err
	}
	var images []pipelineStoreImage
	for _, v := range closure.Cli {
		images = append(images, pipelineStoreImage{Repository: SeedCliImage, Tag: v})
	}
	for _, v := range closure.BrowserBases {
		images = append(images, pipelineStoreImage{Repository: SeedBrowserBaseImage, Tag: v})
	}
	for _, v := range seedSortedKeys(closure.Bases) {
		images = append(images, pipelineStoreImage{Repository: SeedWorkspaceBaseImage, Tag: v})
	}
	for _, v := range seedSortedKeys(closure.Workspaces) {
		images = append(images, pipelineStoreImage{Repository: SeedWorkspaceImage, Tag: v})
	}
	releases, err := s.pinnedReleases(ctx)
	if err != nil {
		return nil, err
	}
	for _, v := range releases {
		images = append(images, pipelineStoreImage{Repository: SeedReleaseImage, Tag: v})
	}
	mirrors, err := s.mirrorNodePins(ctx)
	if err != nil {
		return nil, err
	}
	for _, v := range mirrors {
		images = append(images, pipelineStoreImage{Repository: SeedMirrorNodeImage, Tag: v})
	}
	backupRunners, err := s.pinnedBackupRunners(ctx)
	if err != nil {
		return nil, err
	}
	for _, v := range backupRunners {
		images = append(images, pipelineStoreImage{Repository: SeedBackupRunnerImage, Tag: v})
	}
	return images, nil
}

// --- the images the train's Dockerfiles pin (qits-4828) --------------------------------------

// SeedReleaseImage is qits-release's image as the store names it. release-tools.Dockerfile copies
// out of it.
var SeedReleaseImage = "qits/" + model.Application(model.Release)

// SeedPinnedImages is the images this boot builds at any release a Dockerfile pins, each with the
// repository whose tag it is built from. The runner and the node mirror are not among them: they
// are built at the version qits-system pins and at no other (provided).
var SeedPinnedImages = map[string]string{
	SeedReleaseImage:       model.Release,
	SeedCliImage:           "platform-access-monorepo",
	SeedBrowserBaseImage:   "oci",
	SeedBackupRunnerImage:  "oci",
	SeedWorkspaceBaseImage: "oci-workspace",
	SeedWorkspaceImage:     model.WorkspaceDaemon,
}

// SeedImagePin is the extended regex git grep reads the pins with. Java: SeedPhases.IMAGE_PIN.
const SeedImagePin = `(^|[=/[:space:]"'])(qits/[a-z0-9._/-]+):([0-9]{4}[.][0-9]{3,4}[.][0-9]+)`

// seedTrainImagePin is one image trainImagePins found, with the files that pin it.
type seedTrainImagePin struct {
	Image pipelineStoreImage
	Files []string
}

// seedTrainImagePins is trainImagePins' answer, in the order the pins were first seen (the Java
// LinkedHashMap).
type seedTrainImagePins []seedTrainImagePin

// images is the pinned images, in order: the Java keySet.
func (p seedTrainImagePins) images() []pipelineStoreImage {
	images := make([]pipelineStoreImage, 0, len(p))
	for _, pin := range p {
		images = append(images, pin.Image)
	}
	return images
}

// trainImagePins is EVERY PLATFORM IMAGE A REPOSITORY OF THE TRAIN PINS AT A RELEASE, WITH THE
// FILES THAT PIN IT, read from main, which is what the train builds. Its build pulls the image
// from the new store, where only this boot and earlier releases of the train put one. Not the
// estate's pins: those hold the Dockerfiles in the root and in docker/ alone, and not
// release-tools.Dockerfile.
func (s *seedPhases) trainImagePins(ctx context.Context) (seedTrainImagePins, error) {
	b := s.boot
	pin := regexp.MustCompile(strings.ReplaceAll(SeedImagePin, "[:space:]", `\s`))
	e, err := b.Estate(ctx)
	if err != nil {
		return nil, err
	}
	var pins seedTrainImagePins
	index := map[pipelineStoreImage]int{}
	names := append(append([]string{}, e.Order.Replays...), e.Deploys()...)
	for _, name := range names {
		lines, err := b.Git.ImageLinesAt(ctx, b.State.RepoDir(name), "main", SeedImagePin)
		if err != nil {
			return nil, err
		}
		for _, line := range lines {
			colon := strings.Index(line, ":")
			text := line[colon+1:]
			if strings.HasPrefix(strings.TrimLeft(text, " \t\r\n\f\v"), "#") {
				continue
			}
			for _, image := range pin.FindAllStringSubmatch(text, -1) {
				key := pipelineStoreImage{Repository: image[2], Tag: image[3]}
				at, seen := index[key]
				if !seen {
					at = len(pins)
					index[key] = at
					pins = append(pins, seedTrainImagePin{Image: key})
				}
				pins[at].Files = append(pins[at].Files, model.Repo(name)+"/"+line[:colon])
			}
		}
	}
	return pins, nil
}

// seedVersions is the tags of the images of one repository, in order.
func seedVersions(images []pipelineStoreImage, repository string) []string {
	var versions []string
	for _, image := range images {
		if image.Repository == repository {
			versions = append(versions, image.Tag)
		}
	}
	return versions
}

// unprovidedImages is EACH OF trainImagePins THAT THIS BOOT DOES NOT PUT INTO THE STORE, WITH THE
// FILES THAT PIN IT. A version an earlier release of the train replaces counts too:
// qits-maintenance asks for that bump only once the request is open, and its first build may pull
// the old one.
func (s *seedPhases) unprovidedImages(ctx context.Context) ([]string, error) {
	pins, err := s.trainImagePins(ctx)
	if err != nil {
		return nil, err
	}
	var missing []string
	for _, pin := range pins {
		provided, err := s.provided(ctx, pin.Image)
		if err != nil {
			return nil, err
		}
		if !provided {
			missing = append(missing, pin.Image.Repository+":"+pin.Image.Tag+" (pinned by "+
				strings.Join(pin.Files, ", ")+")")
		}
	}
	return missing, nil
}

func (s *seedPhases) provided(ctx context.Context, image pipelineStoreImage) (bool, error) {
	b := s.boot
	repository, pinned := SeedPinnedImages[image.Repository]
	mirrors, err := s.mirrorNodePins(ctx)
	if err != nil {
		return false, err
	}
	if image.Repository == SeedMirrorNodeImage && seedContains(mirrors, image.Tag) {
		repository, pinned = SeedMirrorNodeRepo, true
	}
	if pinned {
		return strings.TrimSpace(b.Git.CommitOf(ctx, b.State.RepoDir(repository), "refs/tags/"+image.Tag)) != "", nil
	}
	// seed-images-publish pushes these, each at its newest release alone.
	for _, name := range model.SeedDeployed {
		if image == pipelineSeedStoreImage(name, model.NewestRelease(
			b.Git.TagsNewestFirst(ctx, b.State.RepoDir(name), "main"))) {
			return true, nil
		}
	}
	return false, nil
}

// pinnedReleases is the releases of qits-release the train pins, less the newest:
// seed-images-publish has it.
func (s *seedPhases) pinnedReleases(ctx context.Context) ([]string, error) {
	b := s.boot
	newest := model.NewestRelease(b.Git.TagsNewestFirst(ctx, b.State.RepoDir(model.Release), "main"))
	pins, err := s.trainImagePins(ctx)
	if err != nil {
		return nil, err
	}
	var versions []string
	for _, version := range seedVersions(pins.images(), SeedReleaseImage) {
		if version != newest {
			versions = append(versions, version)
		}
	}
	return versions, nil
}

// pinnedBackupRunners is the releases of qits/build-images/backup-runner the train pins (qits-6060).
func (s *seedPhases) pinnedBackupRunners(ctx context.Context) ([]string, error) {
	pins, err := s.trainImagePins(ctx)
	if err != nil {
		return nil, err
	}
	return seedVersions(pins.images(), SeedBackupRunnerImage), nil
}
