// Package platform is the seed rewrites and the generated files of the bootstrap: the Go port of
// qits-bootstrap-cli's platform/ classes that turn the model (internal/model) and the estate
// (internal/estate) into what a seed build and the seed stack read — PinnedVersions, the seed
// Dockerfile rewrites (SeedDockerfile, MavenPins, NpmSeed, GoModuleZip, MuslToolchain), the seed
// stack (ComposeTemplate, Tokens, DeploymentSettings, SourceNames, DomainTokens), and the seed's
// records, slots, zone servers and git-host declaration (SeedRecords, TargetSlots, ZoneServers,
// GithostDeclaration).
//
// It may import internal/model, internal/estate and internal/config, and nothing that imports it.
package platform
