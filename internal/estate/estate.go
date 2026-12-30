// Package estate is what the platform is made of, as the wrapper's repositories declare it
// (qits-3): the CheckoutProjectSource over the wrapper's submodules, the BootOrder derived from
// it, the CutoverRules no declaration carries, the wrapper's own .gitmodules index, and the root
// order command that prints all of it. It is the Go port of qits-bootstrap-cli's
// platform/Estate, BootOrder, CutoverRules, GitModules, CheckoutProjectSource,
// DirectoryRepositoryFiles, RefRepositoryFiles and OrderCommand. PlatformModel and GoSeed are
// internal/model, which this package imports.
package estate

import (
	"fmt"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"slices"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/graph"
)

// Estate is what the platform is made of, as its repositories declare it (qits-3) — the
// derivation that replaced the three hand-kept lists, and everything read off it.
//
// Made by DeriveEstate from the wrapper's submodules (CheckoutProjectSource), so it answers only
// once the checkouts exist; Boot.estate() derives it once per run, at the revision the boot
// builds. Before that, membership alone — which repositories the platform has — is the wrapper's
// .gitmodules (RunState.platformRepos).
type Estate struct {
	// Order is what to push, what to replay and the deploy order.
	Order BootOrder
	// Source is the facts the order was derived from.
	Source *CheckoutProjectSource
	// Graph is the graph over them.
	Graph *graph.ProjectGraph
}

// DeriveEstate derives the estate. It is an error naming every member when the declarations have
// a dependency cycle, or the deploy constraints do; naming the repository when a seed service
// declares another application than the model's.
func DeriveEstate(checkouts Checkouts) (*Estate, error) {
	source, err := ReadCheckouts(checkouts)
	if err != nil {
		return nil, err
	}
	g, err := graph.Of(source, ResourceProviders)
	if err != nil {
		return nil, err
	}
	order, err := DeriveBootOrder(g, source)
	if err != nil {
		return nil, err
	}
	estate := &Estate{Order: order, Source: source, Graph: g}
	// Only the seed: its stack, its idp clients and its hand-overs are written with the model's
	// name before any deployer runs. Every other application is asked of its declaration.
	for _, name := range model.Core {
		if declared := estate.Application(name); declared != model.Application(name) {
			return nil, fmt.Errorf("%s declares the application %s, and this program seeds it as %s. "+
				"Correct PlatformModel", model.Repo(name), declared, model.Application(name))
		}
	}
	return estate, nil
}

// Application is the application a repository deploys as (qits-4789): what its deployments.yml
// declares, else the name the deployer derives, which is the repository's own. A name this
// estate has no declaration for keeps the model's.
func (e *Estate) Application(name string) string {
	repository, ok := e.repository(name)
	if !ok {
		return model.Application(name)
	}
	deployment, ok := e.Source.Deployment(repository)
	if !ok {
		return model.Application(name)
	}
	if deployment.Application == "" {
		return repository
	}
	return deployment.Application
}

// Repos is every repository the boot hosts — the pushes and then the deploys, model names.
func (e *Estate) Repos() []string {
	all := append([]string(nil), e.Order.Pushes...)
	return append(all, e.Order.Deploys...)
}

// Deploys is the deployables, in deploy order.
func (e *Estate) Deploys() []string { return append([]string(nil), e.Order.Deploys...) }

// CarriesVersionIdentity is whether this repository's output carries VERSION IDENTITY on the
// platform. Only those are stood at a release tag by a restoring boot; every other source stays
// on main.
//
// A deploy becomes a deployed container whose release the deployer names, and a replay publishes
// a registry coordinate another repository pins. For both, "the last release" is a fact the
// platform can state, and a seed that disagrees with it breaks the successor — qits-ci's seed
// applied a migration its released binary had never heard of and left it crash-looping.
//
// Everything else has no such fact, and pinning it to a tag is actively wrong. Measured on the
// first scoped-boot run: qits-oci's newest tag was three days old and predated the passwd-backed
// build user its step images grew when steps stopped running as root, so a maven-base seed-built
// from that tag could not launch a step declaring user: build — "unable to find user build: no
// matching entries in passwd file", phase 65. Step images are consumed by bare local tag and
// rebuilt from source every boot, which is why main was their only meaningful identity while
// nothing pinned a version of them. The SPA checkouts are the same shape: a seed image's client
// is built from the service's own GITLINK of its webui (qits-889), never from the frontend
// checkout, so nothing reads them at a tag. qits-oci itself is a replay since qits-3
// (qits-workspace-oci pins its node-browser-base at a calver), so it is stood at its newest
// release now: that release has to carry what its step images need.
func (e *Estate) CarriesVersionIdentity(name string) bool {
	return containsString(e.Order.Deploys, name) || containsString(e.Order.Replays, name)
}

// Publishes is the maven, npm, docker and go coordinates a repository's release declares, by
// model name.
func (e *Estate) Publishes(name string) []graph.Coordinate {
	repository, ok := e.repository(name)
	if !ok {
		return nil
	}
	return e.Source.Produces(repository)
}

// PublishedIfChanged is the coordinates of Publishes its release declares publish: if-changed:
// absent at a release version whenever that release found them unchanged.
func (e *Estate) PublishedIfChanged(name string) []graph.Coordinate {
	repository, ok := e.repository(name)
	if !ok {
		return nil
	}
	return e.Source.PublishedIfChanged(repository)
}

// Consumes is what one repository pins of the platform's own artifacts; none for an unknown name.
func (e *Estate) Consumes(name string) []graph.Pin {
	repository, ok := e.repository(name)
	if !ok {
		return nil
	}
	return e.Source.Consumes(repository)
}

// Producers is which replay publishes each coordinate of ecosystem, coordinate name to model name
// — read from each replay's release.yml, so a publisher that grows an image gets an entry by
// saying so once, where its release already says what it publishes.
func (e *Estate) Producers(ecosystem graph.Ecosystem) map[string]string {
	byName := map[string]string{}
	for _, replay := range e.Order.Replays {
		for _, coordinate := range e.Publishes(replay) {
			if coordinate.Ecosystem == ecosystem {
				byName[coordinate.Name] = replay
			}
		}
	}
	return byName
}

// AndroidApp is the archetype of the Android apps this estate releases (qits-2397).
const AndroidApp = "android-app"

// AndroidApps is the repositories whose release.yml names archetype: android-app, by repository
// name, sorted. A platform that releases one needs its signing key settled before qits-release
// deploys: see AndroidSigningKey.
func (e *Estate) AndroidApps() []string {
	var apps []string
	for _, repository := range e.Source.Repositories() {
		if archetype, ok := e.Source.Archetype(repository); ok && archetype == AndroidApp {
			apps = append(apps, repository)
		}
	}
	return apps
}

// SourceRepos is every repository the boot clones: Repos then the read-only ones, the superseded among
// them only while the wrapper declares them.
func (e *Estate) SourceRepos() []string {
	var all []string
	seen := map[string]bool{}
	for _, name := range slices.Concat(e.Repos(), model.ReadOnlyRepos, e.Source.Superseded()) {
		if !seen[name] {
			seen[name] = true
			all = append(all, name)
		}
	}
	return all
}

func (e *Estate) repository(name string) (string, bool) {
	for _, node := range e.Graph.Nodes() {
		if Name(node) == name {
			return node, true
		}
	}
	return "", false
}
