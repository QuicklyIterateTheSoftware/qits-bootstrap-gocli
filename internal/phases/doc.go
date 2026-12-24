// Package phases is what the boot does: every phase of the plan, and the run context they all
// share. Java: eu.wohlben.qits.cli.bootstrap.phases.
//
// Boot is that context — the configuration, the run log, the process runner, the docker and git
// facades, the bootstrap ingress, the platform's API clients behind the edge latch
// (api.EdgeAddresses), the run's own state (platform.RunState), and the answers read once per run
// (Estate, PinnedVersions, SourceNames) and the tokens cached to their expiry. NewBoot wires the
// real implementations; a test builds one with newBootWith over a proctest.Scripted runner and an
// apitest.Canned http, and sets the unexported seams (resolvConf, zoneServers, recordTTL,
// probeImage, hostMemory, deriveEstateFrom, nameSources, publishCredential) where the Java tests
// assigned Boot's package-private fields.
//
// A phase is an engine.Phase{ID, Title, Action}: the Action returns an error to fail the phase
// (where the Java phase threw), engine.Skip(reason) to end it SKIPPED, and plans follow-up phases
// with PhaseContext.Then. Every blocking call takes the run's context.Context, whose cancellation
// is Ctrl-C.
//
// Files are named after the Java class they port: seed_*.go for SeedPhases, pipeline_*.go for
// PipelinePhases, and the class name in snake_case for the others (boot.go, deploy_log_stream.go,
// certificate_orders.go, …). An unexported helper carries its class in its name
// (bootPushRetrying, deployLogStreamFresh, certificateOrdersLast), so the one package holds them
// all without collisions.
package phases
