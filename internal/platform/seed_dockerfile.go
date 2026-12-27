package platform

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"unicode"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// The committed Dockerfiles FROM the platform's own pull-through image mirror
// (mirror.qits.${QITS_DOMAIN}/{quay,redhat,hub}/…, formerly mirror.dev.localhost:8080/…), which IS
// qits-mirror — one of the services the seed phase hand-builds: qits-bootstrap-cli's
// SeedDockerfile. A cold start cannot pull through the mirror it is starting, so a seed build gets
// the same Dockerfile with the mirror prefixes rewritten back to the direct upstreams, fed on
// stdin.
//
// THE MIRROR'S OWN SEED BUILD IS THE SHARPEST CASE OF THAT AND NEEDS NO SPECIAL ARM. It goes
// through this rewrite like every other seed build, so the one image that cannot pull through
// itself does not: its base layers come straight from quay.io and the Red Hat registry. A build
// that skipped the rewrite would be a service waiting on a port it is the process behind.
//
// Nothing on disk changes: the context is untouched, and every steady-state build (a CI run on a
// running platform) still goes through the mirror.
//
// The same reasoning reaches past the FROM lines, into the build itself. A service Dockerfile
// resolves the platform's own jars from https://registry.qits.$QITS_DOMAIN and Maven Central
// through https://mirror.qits.$QITS_DOMAIN, derived inside its build RUN; a native build ADDs its
// two musl tarballs from the same registry. During a bootstrap that is the LIVE platform, or
// nothing at all. SeedLocalMaven and SeedLocalToolchain point both at the qits-maven-seed volume
// instead, handed to the build as the named context SeedM2Context, and Maven Central at its
// upstream. Both refuse loudly rather than build through a server: a Dockerfile they cannot match,
// or one that still names registry.qits. or mirror.qits. in a RUN or ADD afterwards, stops the
// phase with the file and the missing line named.
//
// Every member of the Java class is a Seed* name of this file.

const (
	// SeedMirrorHost is the mirror host as the committed Dockerfiles spell it. A literal, and it is
	// derived from nothing this run knows — not from the mirror port knob, not from the
	// environment name, and not from this run's domain either. The FROM lines are TEXT IN OTHER
	// REPOSITORIES: they say mirror.qits.${QITS_DOMAIN} on every branch of the fleet, the
	// build-arg reference UNEXPANDED, whatever tier this run bootstraps and whatever domain it
	// serves. Expanding it to mirror.qits.<this run's domain> would match nothing in the file and
	// silently stop rewriting — which is a seed build waiting on the mirror it is the process
	// behind.
	//
	// It has moved three times, and every move was a fleet-wide edit of those FROM lines. It was
	// localhost:8081 until the byte-plane split, when the caches left qits-artifacts for
	// qits-platform-mirror and took the {quay,redhat,hub} namespaces with them; then
	// localhost:8082, the mirror's own host port, until unify-ingress closed that port and put the
	// cache behind the edge under a name, mirror.dev.localhost:8080; then, with qits-1402, the
	// mirror is addressed by its public edge name, mirror.qits.$QITS_DOMAIN, spelled with the
	// build-arg — a global ARG QITS_DOMAIN above the first FROM — so the literal here is the
	// unexpanded text. A Dockerfile still naming a spelling older than SeedLegacyMirrorHost fails
	// on a running platform — a 404 from the hosted registry, or a connection refused on a port
	// nothing holds — rather than as anything a seed build could work around.
	//
	// Change this ONLY together with the fleet: the two spellings have to be the same string or
	// the rewrite is a no-op.
	SeedMirrorHost = "registry.qits.${QITS_DOMAIN}"

	// SeedTransitionalMirrorHost is the mirror's own public edge name, still met in the fleet.
	SeedTransitionalMirrorHost = "mirror.qits.${QITS_DOMAIN}"

	// SeedLegacyMirrorHost is the spelling before qits-1402, still rewritten. The fleet does not
	// release in one step: until every repository has released its renamed FROM lines, a cold
	// start meets both spellings — possibly in the same boot — and each has to come back to the
	// direct upstreams. Drop this once no released Dockerfile names it.
	SeedLegacyMirrorHost = "mirror.dev.localhost:8080"
)

// SeedRewrite rewrites the spellings the fleet's committed Dockerfiles may carry: SeedMirrorHost,
// SeedTransitionalMirrorHost and SeedLegacyMirrorHost.
func SeedRewrite(dockerfile string) string {
	return seedOnly(seedUpstreams(seedUpstreams(seedUpstreams(dockerfile, SeedMirrorHost),
		SeedTransitionalMirrorHost), SeedLegacyMirrorHost))
}

// SeedRead is SeedRewrite of the file at a path.
func SeedRead(dockerfile string) (string, error) {
	content, err := os.ReadFile(dockerfile)
	if err != nil {
		return "", err
	}
	return SeedRewrite(string(content)), nil
}

// SeedRewriteHost rewrites the one mirror host the committed Dockerfiles name, when a caller knows
// better than SeedMirrorHost and SeedLegacyMirrorHost.
func SeedRewriteHost(dockerfile, mirrorHost string) string {
	return seedOnly(seedUpstreams(dockerfile, mirrorHost))
}

// SeedReadHost is SeedRewriteHost of the file at a path.
func SeedReadHost(dockerfile, mirrorHost string) (string, error) {
	content, err := os.ReadFile(dockerfile)
	if err != nil {
		return "", err
	}
	return SeedRewriteHost(string(content), mirrorHost), nil
}

func seedUpstreams(dockerfile, mirrorHost string) string {
	dockerfile = strings.ReplaceAll(dockerfile, mirrorHost+"/quay/", "quay.io/")
	dockerfile = strings.ReplaceAll(dockerfile, mirrorHost+"/redhat/", "registry.access.redhat.com/")
	return strings.ReplaceAll(dockerfile, mirrorHost+"/hub/", "docker.io/")
}

func seedOnly(dockerfile string) string {
	// Maven waits for native-image but otherwise kept a large ergonomic heap alive. Bound the
	// parent so the compiler can use its heap under the recovery cgroup.
	dockerfile = strings.ReplaceAll(dockerfile, "./mvnw", "MAVEN_OPTS=\"-Xmx384m\" ./mvnw")
	// The committed Dockerfiles cap native-image at 4 GB, which the smaller services build under.
	// The largest (qits-projects, qits-workspaces) need more — native-image asks for >4.44 GB and
	// is OOM-killed at 4 GB. A seed build runs one at a time and sees the whole host (no build
	// cgroup cap here), so raise the ceiling to 6 GB for every seed image rather than editing each
	// Dockerfile.
	return strings.ReplaceAll(dockerfile, "-Dquarkus.native.native-image-xmx=4g",
		"-Dquarkus.native.native-image-xmx=6g")
}

// --- the local stores ---------------------------------------------------------------------

const (
	// SeedM2Context is the named build context a seed build reads the qits-maven-seed volume
	// through — the file-layout Maven repository maven-seed and the seed publishes deploy into,
	// and where seed-toolchain puts the musl tarballs.
	SeedM2Context = "qits-m2"

	// seedM2Target is where a rewritten build RUN sees that context.
	seedM2Target = "/qits-m2"

	// seedM2Mount is the bind mount a rewritten build RUN carries. Read-only, BuildKit's default.
	seedM2Mount = "--mount=type=bind,from=" + SeedM2Context + ",target=" + seedM2Target

	// seedLocalRepositoryURL is what QITS_MAVEN_REPOSITORY_URL becomes. A file:// url is an
	// ordinary Maven repository url, and every repository's .qits-maven-settings.xml mirrors the
	// pom's qits-maven id onto whatever the variable holds; the <server> credential beside that
	// mirror is simply never asked for.
	seedLocalRepositoryURL = "file://" + seedM2Target

	// seedUpstreamCentralURL is what QITS_MAVEN_CENTRAL_URL becomes: Central itself. Third-party
	// jars come from upstream in a seed build, like the base layers do. Non-empty on purpose — the
	// settings file's central profile activates on a non-empty value and reroutes qits-central
	// here.
	seedUpstreamCentralURL = "https://repo.maven.apache.org/maven2"

	// seedUpstreamGoproxy is where a Go seed build fetches third-party modules: proxy.golang.org
	// itself, the upstream qits-mirror caches, as Maven Central is for a Maven seed build. off
	// after it, as in the committed Dockerfiles: nothing else is asked.
	seedUpstreamGoproxy = "https://proxy.golang.org,off"

	// seedOfflineBuild begins the build in a step that downloads the modules and then
	// builds: from there on nothing is fetched.
	seedOfflineBuild = "GOPROXY=off go build"

	// seedCliDownload is the path of the store's qits binaries, which only a download of one
	// names.
	seedCliDownload = "/artifacts/daemons/qits-platform-access-cli/"
)

var (
	// seedRegistryURL is the hosted Maven as the committed Dockerfiles derive it, with or without
	// braces around the build-arg — the export form, the inline-assignment form and the literal
	// -Dqits.maven.repository.url= all spell this.
	seedRegistryURL = regexp.MustCompile(`https?://registry\.qits\.\$\{?QITS_DOMAIN\}?/artifacts/maven/maven`)

	// seedCentralURL is the Maven Central cache, spelled either the unified registry path or
	// legacy mirror path.
	seedCentralURL = regexp.MustCompile(`https?://(?:registry\.qits\.\$\{?QITS_DOMAIN\}?/artifacts/maven/central|mirror\.qits\.\$\{?QITS_DOMAIN\}?/mirror/maven/central)`)

	// seedExampleHost is a platform host under the reserved domain .example, which never
	// resolves: qits-workspace-oci's Dockerfile tests its own scripts with such names. Java's
	// pattern ends in (?![.-]), which RE2 has not: seedRemoveExampleHosts checks the character
	// after each match instead.
	seedExampleHost = regexp.MustCompile(`(?:registry|mirror)\.qits\.(?:[a-z0-9-]+\.)*example\b`)

	// seedGoBuild is a Go command that builds, and so resolves modules.
	seedGoBuild = regexp.MustCompile(`\bgo\s+(build|install|vet|test|generate|list|run)\b`)

	// seedRunFlags is a RUN's own flags (--mount=type=cache,…), with the line breaks between them:
	// docker reads them only before the command.
	seedRunFlags = regexp.MustCompile(`^(?:(?:[ \t]|\\\r?\n)+--[a-z]+=\S+)+`)

	// seedDownloadInDir is (cd <dir> && go mod download): a download made in a module's own
	// directory.
	seedDownloadInDir = regexp.MustCompile(`cd\s+([^\s&;()]+)\s*&&\s*go mod download`)

	seedStageName = regexp.MustCompile(`(?is)^FROM\s+.*\sAS\s+(\S+)\s*$`)

	seedGlobalArg = regexp.MustCompile(`(?m)^ARG[ \t]+([A-Za-z0-9_]+)=(\S*)[ \t]*$`)

	seedFromArg = regexp.MustCompile(`\$\{?([A-Za-z0-9_]+)\}?`)
)

// seedPlatformHosts is what may not survive in a RUN or ADD of a seed build.
var seedPlatformHosts = []string{"registry.qits.", "mirror.qits."}

// seedRemoveExampleHosts is Java's EXAMPLE_HOST.matcher(line).replaceAll(""): every
// seedExampleHost match not followed by a dot or a dash, removed.
func seedRemoveExampleHosts(line string) string {
	var out strings.Builder
	from := 0
	for search := 0; search <= len(line); {
		match := seedExampleHost.FindStringIndex(line[search:])
		if match == nil {
			break
		}
		start, end := search+match[0], search+match[1]
		if end < len(line) && (line[end] == '.' || line[end] == '-') {
			search = start + 1
			continue
		}
		out.WriteString(line[from:start])
		from, search = end, end
		if end == start {
			search++
		}
	}
	out.WriteString(line[from:])
	return out.String()
}

// SeedLocalMaven is a seed service's build RUN, resolving from the local file repository.
//
// Every RUN that names the hosted Maven gets seedM2Mount and has that url replaced by
// seedLocalRepositoryURL and the Central cache's by seedUpstreamCentralURL. The values are
// replaced where they stand, so the export form, the inline VAR=value ./mvnw form and a literal
// -Dqits.maven.repository.url= come out alike. The secret mounts stay: a seed build passes no
// secret, and the || true each Dockerfile carries reads that as an empty credential the file
// repository never asks for.
//
// A Go stage beside the Maven build gets the Go rewrite too (qits-2830): qits-network-access
// builds its node and companion helpers in a golang stage of the same Dockerfile, whose download
// RUN fetches through the two platform hosts. It pins no platform Go module, so that RUN is
// replaced by downloads from proxy.golang.org alone. The qits CLI's Go stage pins some
// (qits-4726): SeedLocalGo points them at the volume.
//
// modules is the platform Go modules of the repository's go.mod; none without one. origin is what
// to name in a refusal — the Dockerfile's path. It is an error when no RUN names the hosted Maven,
// or when one still names a platform host after the rewrite.
func SeedLocalMaven(dockerfile, origin string, modules []model.GoModule) (string, error) {
	var out []string
	rewritten := 0
	for _, instruction := range seedInstructions(dockerfile) {
		if seedIsInstruction(instruction, "RUN") && seedRegistryURL.MatchString(instruction) {
			local := seedCentralURL.ReplaceAllLiteralString(
				seedRegistryURL.ReplaceAllLiteralString(instruction, seedLocalRepositoryURL),
				seedUpstreamCentralURL)
			run := seedKeywordAt(local) + len("RUN")
			out = append(out, local[:run]+" "+seedM2Mount+" \\\n   "+local[run:])
			rewritten++
		} else {
			out = append(out, instruction)
		}
	}
	if rewritten == 0 {
		return "", fmt.Errorf("%s has no RUN that derives QITS_MAVEN_REPOSITORY_URL as "+
			"https://registry.qits.$QITS_DOMAIN/artifacts/maven/maven, so the seed build cannot "+
			"point it at the local repository in the qits-maven-seed volume. The Dockerfile changed "+
			"shape: teach SeedDockerfile.localMaven the new one rather than let the build resolve "+
			"the platform's jars from the live registry", origin)
	}
	result := strings.Join(out, "")
	for _, instruction := range seedInstructions(result) {
		if seedIsInstruction(instruction, "RUN") && strings.Contains(instruction, "go mod download") {
			return SeedLocalGo(result, origin, modules)
		}
	}
	if _, err := SeedRefuseServers(result, origin); err != nil {
		return "", err
	}
	return result, nil
}

// SeedLocalGo is a Go seed image's build, with the platform's modules out of the qits-maven-seed
// volume (qits-3155). See model.GoModules for why a module is replaced by its source rather than
// fetched.
//
// The RUN that downloads the modules is replaced whole. What it does in the committed file is
// turn the build's credential into a netrc and fetch through the two platform hosts; a seed build
// has neither a credential nor the hosts. The replacement points every platform module at its
// directory in the volume with go mod edit -replace and downloads the rest from proxy.golang.org.
// A build in the same RUN, after the download, stays, with the RUN's cache mounts.
// Every later RUN that runs a Go build gets the volume and the same edit again, because COPY . .
// puts the committed go.mod back.
//
// modules is what model.GoModules found in the repository's go.mod; origin is what to name in a
// refusal — the Dockerfile's path. It is an error when no RUN runs go mod download, when a Go
// build RUN is in exec form, or when a platform host is still reached afterwards.
func SeedLocalGo(dockerfile, origin string, modules []model.GoModule) (string, error) {
	var edit strings.Builder
	for _, module := range modules {
		if edit.Len() == 0 {
			edit.WriteString("go mod edit")
		}
		seen, err := module.Seen(seedM2Target)
		if err != nil {
			return "", err
		}
		edit.WriteString(" -replace=" + module.Path + "=" + seen)
	}
	editText := edit.String()
	var out []string
	downloads := 0
	for _, instruction := range seedInstructions(dockerfile) {
		if !seedIsInstruction(instruction, "RUN") {
			out = append(out, instruction)
			continue
		}
		at := seedKeywordAt(instruction)
		run := at + len("RUN")
		switch {
		case strings.Contains(instruction, "go mod download"):
			dirs := seedDownloadDirs(instruction)
			if len(dirs) == 0 {
				line := instruction[:at] + "RUN " + seedM2Mount + " \\\n" + "    set -eu; \\\n"
				if editText != "" {
					line += "    " + editText + "; \\\n"
				}
				line += "    GOPROXY=" + seedUpstreamGoproxy + " go mod download"
				// The step may build too, from a cache mount that both share.
				if build := strings.Index(instruction, seedOfflineBuild); build >= 0 {
					line = strings.Replace(line, seedM2Mount, seedM2Mount+seedCacheMounts(instruction[run:]), 1) +
						"; \\\n    " + strings.TrimRight(instruction[build:], "\r\n")
				}
				out = append(out, line+"\n")
			} else {
				// Several modules, each downloaded in its own directory — qits-network-access's
				// helpers and its SBOM tool. The edit would have to run in each of them and in
				// every build after, which nothing here knows how to place yet.
				if editText != "" {
					return "", fmt.Errorf("%s downloads Go modules in %s and pins platform Go "+
						"modules, which the seed rewrite cannot point at the volume per directory. "+
						"Teach SeedDockerfile.localGo about it", origin, strings.Join(dirs, ", "))
				}
				downloadsInDirs := make([]string, len(dirs))
				for i, dir := range dirs {
					downloadsInDirs[i] = "(cd " + dir + " && GOPROXY=" + seedUpstreamGoproxy +
						" go mod download)"
				}
				out = append(out, instruction[:at]+"RUN set -eu; \\\n    "+
					strings.Join(downloadsInDirs, " && ")+"\n")
			}
			downloads++
		case seedGoBuild.MatchString(instruction[run:]):
			flags := seedRunFlags.FindString(instruction[run:])
			command := instruction[run+len(flags):]
			if flags != "" {
				// The flags end in a line break of the file's; the edit brings its own.
				command = " " + strings.TrimLeft(command, " \t\r\n\\")
			}
			if strings.HasPrefix(strings.TrimSpace(command), "[") {
				return "", fmt.Errorf("%s runs a Go build in exec form (%s), which the seed "+
					"rewrite cannot prefix with its go mod edit. Teach SeedDockerfile.localGo about it",
					origin, strings.TrimSpace(instruction))
			}
			if editText == "" {
				out = append(out, instruction)
			} else {
				out = append(out, instruction[:run]+" "+seedM2Mount+flags+" \\\n    "+editText+
					" && \\\n   "+command)
			}
		default:
			out = append(out, instruction)
		}
	}
	if downloads == 0 {
		return "", fmt.Errorf("%s has no RUN that runs `go mod download`, so the seed build cannot "+
			"point the platform's Go modules at the qits-maven-seed volume. The Dockerfile changed "+
			"shape: teach SeedDockerfile.localGo the new one rather than let the build fetch them "+
			"from the live registry", origin)
	}
	result := strings.Join(out, "")
	if _, err := SeedRefuseServers(result, origin); err != nil {
		return "", err
	}
	return result, nil
}

// seedCacheMounts is the cache mounts of a RUN, each on a line of its own: the only
// flags of a download step a seed build keeps, as it has no secrets.
func seedCacheMounts(run string) string {
	var out strings.Builder
	for _, flag := range strings.Fields(seedRunFlags.FindString(run)) {
		if strings.HasPrefix(flag, "--mount=type=cache,") {
			out.WriteString(" \\\n    " + flag)
		}
	}
	return out.String()
}

// seedDownloadDirs is the directories a download RUN changes into first, in order; empty for
// none.
func seedDownloadDirs(instruction string) []string {
	var dirs []string
	for _, match := range seedDownloadInDir.FindAllStringSubmatch(instruction, -1) {
		dirs = append(dirs, match[1])
	}
	return dirs
}

// SeedLocalToolchain is a native build's two ADD $<NAME>_URL <dest>, as copies out of the local
// file repository.
//
// The tarballs are where seed-toolchain deployed them, at their Maven path under the
// SeedM2Context context, so each ADD becomes COPY --from=qits-m2 /<store path> <dest> and the
// *_URL build-args go unread. Bytes that hashed to the Dockerfile's own pin when they were
// downloaded, then, and no server in between.
//
// tarballs is what ReadMuslToolchain found in the same Dockerfile; origin is what to name in a
// refusal. It is an error when a tarball's ADD is not there, or when any ADD of a *_URL or any
// platform host survives.
func SeedLocalToolchain(dockerfile, origin string, tarballs []MuslTarball) (string, error) {
	result := dockerfile
	for _, tarball := range tarballs {
		add := regexp.MustCompile(`(?m)^([ \t]*)ADD[ \t]+\$\{?` + regexp.QuoteMeta(tarball.Arg) +
			`\}?[ \t]+(\S+)[ \t]*$`)
		match := add.FindStringSubmatch(result)
		if match == nil {
			return "", fmt.Errorf("%s has no `ADD $%s <dest>` line, so the seed build cannot hand "+
				"it %s out of the qits-maven-seed volume. The Dockerfile changed shape: teach "+
				"SeedDockerfile.localToolchain the new one rather than let the build fetch the "+
				"tarball from a server", origin, tarball.Arg, tarball.StorePath())
		}
		// As Java's replaceAll with the first match's groups: every such ADD gets the same line.
		result = add.ReplaceAllLiteralString(result, match[1]+"COPY --from="+SeedM2Context+" /"+
			tarball.StorePath()+" "+match[2])
	}
	for _, instruction := range seedInstructions(result) {
		if seedIsInstruction(instruction, "ADD") && strings.Contains(instruction, "_URL") {
			return "", fmt.Errorf("%s still ADDs a *_URL after the seed rewrite (%s), which would "+
				"fetch from whatever that build-arg names. Teach SeedDockerfile.localToolchain about it",
				origin, strings.TrimSpace(instruction))
		}
	}
	if _, err := SeedRefuseServers(result, origin); err != nil {
		return "", err
	}
	return result, nil
}

// SeedRefuseServers is the last word on both rewrites, and the whole check for a seed image that
// resolves no jars: no RUN and no ADD of a seed build names a platform host. Comments, ARG
// defaults and FROM lines are not fetched from by the build and are not asked about — the FROM
// lines are SeedRewrite's. A name under .example passes. It returns the Dockerfile, unchanged.
func SeedRefuseServers(dockerfile, origin string) (string, error) {
	for _, instruction := range seedInstructions(dockerfile) {
		if !seedIsInstruction(instruction, "RUN") && !seedIsInstruction(instruction, "ADD") {
			continue
		}
		for _, line := range strings.Split(instruction, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "#") {
				continue
			}
			real := seedRemoveExampleHosts(line)
			for _, host := range seedPlatformHosts {
				if strings.Contains(real, host) {
					return "", fmt.Errorf("%s still reaches %s… in a build step after the seed "+
						"rewrite: `%s`. A seed build resolves from the qits-maven-seed volume and "+
						"from upstream only; teach SeedDockerfile about this line",
						origin, host, strings.TrimSpace(line))
				}
			}
		}
	}
	return dockerfile, nil
}

// SeedRequireStage stops on a Dockerfile without this stage, which a seed build exports by name.
func SeedRequireStage(dockerfile, origin, name string) (string, error) {
	for _, instruction := range seedInstructions(dockerfile) {
		if seedIsInstruction(instruction, "FROM") {
			stage := seedStageName.FindStringSubmatch(instruction[seedKeywordAt(instruction):])
			if stage != nil && strings.EqualFold(stage[1], name) {
				return dockerfile, nil
			}
		}
	}
	return "", fmt.Errorf("%s has no `FROM … AS %s` stage, which the seed build exports. The "+
		"Dockerfile changed shape", origin, name)
}

// --- platform-built bases, from this run's own builds (qits-889) ------------------------------

// SeedArgDefault is the committed default of a build argument — ARG <name>=<value> — and false
// when the file declares none. The FIRST declaration is the answer, because that is the global one
// a FROM reads; a stage's own ARG <name> redeclaration carries no default.
func SeedArgDefault(dockerfile, name string) (string, bool) {
	for _, match := range seedGlobalArg.FindAllStringSubmatch(dockerfile, -1) {
		if match[1] == name {
			return match[2], true
		}
	}
	return "", false
}

// SeedTagOf is the tag of an image reference — what follows its last : after the last / — and
// false for a reference without one.
func SeedTagOf(reference string) (string, bool) {
	slash := strings.LastIndexByte(reference, '/')
	colon := strings.LastIndexByte(reference, ':')
	if colon > slash {
		return reference[colon+1:], true
	}
	return "", false
}

// SeedLocalBase is a base image this platform builds, taken from THIS RUN's build and from no
// registry.
//
// The image Dockerfiles name their platform-built base as a build argument whose default is the
// live registry — ARG WORKSPACE_BASE=registry.qits.${QITS_DOMAIN}/qits/workspace-base:<pin> — and
// FROM ${WORKSPACE_BASE}. This rewrites every default of that argument to the LOCAL reference the
// bootstrap built the base under, which the build then resolves through a named context (Docker
// LocalBase): qits-buildkitd is its own daemon and cannot see the host's image store, so the
// reference alone would be a pull from Docker Hub.
//
// It refuses rather than guesses: a file that declares no default for the argument changed shape,
// and building it would reach for whatever its FROM now names.
func SeedLocalBase(dockerfile, origin, arg, localRef string) (string, error) {
	declared := regexp.MustCompile(`(?m)^(ARG[ \t]+` + regexp.QuoteMeta(arg) + `)=\S*[ \t]*$`)
	match := declared.FindStringSubmatch(dockerfile)
	if match == nil {
		return "", fmt.Errorf("%s declares no `ARG %s=<image>`, so the seed build cannot hand it "+
			"%s from this run's own build. The Dockerfile changed shape: teach "+
			"SeedDockerfile.localBase the new one rather than let the build pull its base from a "+
			"registry", origin, arg, localRef)
	}
	return declared.ReplaceAllLiteralString(dockerfile, match[1]+"="+localRef), nil
}

// SeedLocalCli is the qits binary of a qits-workspace-oci release before qits-4393, from the build
// context. Its RUN downloads the binary from the registry, at the version in the pom. A seed build
// has no registry, so a copy of qits takes the place of that RUN. Releases before qits-3748 copy
// qits themselves and stay as they are.
func SeedLocalCli(dockerfile, origin, version string) (string, error) {
	var out []string
	copied := false
	for _, instruction := range seedInstructions(dockerfile) {
		if seedIsInstruction(instruction, "RUN") && strings.Contains(instruction, seedCliDownload) {
			out = append(out, instruction[:seedKeywordAt(instruction)]+
				"COPY --chmod=0755 qits /usr/local/bin/qits\n"+
				"RUN qits --help >/dev/null && echo \"qits="+version+"\" > /etc/qits-cli-version\n")
			copied = true
		} else {
			out = append(out, instruction)
			copied = copied || (seedIsInstruction(instruction, "COPY") &&
				strings.Contains(instruction, "qits /usr/local/bin/qits"))
		}
	}
	if !copied {
		return "", fmt.Errorf("%s neither downloads nor copies the qits binary in a way this boot "+
			"knows. The Dockerfile changed shape: teach SeedDockerfile.localCli the new one", origin)
	}
	return strings.Join(out, ""), nil
}

// SeedLocalBaseUnset is SeedLocalBase for a base argument declared WITHOUT a default
// (ARG CI_SLOT_IMAGE): the declaration gets the local reference as its default. A file that
// declares the argument with a default is handed to SeedLocalBase; one that does not declare it is
// refused.
func SeedLocalBaseUnset(dockerfile, origin, arg, localRef string) (string, error) {
	bare := regexp.MustCompile(`(?m)^(ARG[ \t]+` + regexp.QuoteMeta(arg) + `)[ \t]*$`)
	match := bare.FindStringSubmatch(dockerfile)
	if match == nil {
		return SeedLocalBase(dockerfile, origin, arg, localRef)
	}
	return bare.ReplaceAllLiteralString(dockerfile, match[1]+"="+localRef), nil
}

// SeedRefusePlatformBases is that no stage of the file starts from a platform registry — neither
// a FROM that names registry.qits./mirror.qits. after SeedRewrite, nor a build argument a FROM
// reads whose default still does. SeedRefuseServers looks at the build steps; this is the same
// refusal for the bases, which a platform-built base needs and an upstream one never did.
func SeedRefusePlatformBases(dockerfile, origin string) (string, error) {
	for _, instruction := range seedInstructions(dockerfile) {
		if !seedIsInstruction(instruction, "FROM") {
			continue
		}
		// The instruction's own lines: the comment paragraph above it rides in the piece.
		var lines []string
		for _, line := range seedLines(instruction) {
			line = strings.TrimSpace(line)
			if line != "" && !strings.HasPrefix(line, "#") {
				lines = append(lines, line)
			}
		}
		from := strings.Join(lines, " ")
		named := []string{from}
		for _, arg := range seedFromArg.FindAllStringSubmatch(from, -1) {
			if value, ok := SeedArgDefault(dockerfile, arg[1]); ok {
				named = append(named, value)
			}
		}
		for _, text := range named {
			for _, host := range seedPlatformHosts {
				if strings.Contains(text, host) {
					return "", fmt.Errorf("%s still starts a stage from %s… after the seed rewrite: "+
						"`%s` (%s). A seed build takes a platform-built base from this run's own "+
						"build; teach SeedDockerfile.localBase about this argument",
						origin, host, from, text)
				}
			}
		}
	}
	return dockerfile, nil
}

// seedLines is Java's String.lines(): the lines, without their terminators, and no empty last one.
func seedLines(text string) []string {
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	for i, line := range lines {
		lines[i] = strings.TrimSuffix(line, "\r")
	}
	return lines
}

// seedInstructions is the file cut into instructions, each with its continuation lines and the
// comment and blank lines before it, so joining the pieces gives the file back byte for byte. A
// line ending in a backslash continues the instruction; a comment line inside one does not end
// it, which is how the Dockerfile parser reads it too.
func seedInstructions(dockerfile string) []string {
	var pieces []string
	var piece strings.Builder
	for _, line := range strings.SplitAfter(dockerfile, "\n") {
		if line == "" {
			continue
		}
		piece.WriteString(line)
		body := strings.TrimRightFunc(line, unicode.IsSpace)
		if body == "" || strings.HasPrefix(strings.TrimSpace(body), "#") {
			continue
		}
		if !strings.HasSuffix(body, "\\") {
			pieces = append(pieces, piece.String())
			piece.Reset()
		}
	}
	if piece.Len() > 0 {
		pieces = append(pieces, piece.String())
	}
	return pieces
}

// seedIsInstruction is whether a piece of seedInstructions is this instruction, comments before
// it aside.
func seedIsInstruction(piece, keyword string) bool {
	at := seedKeywordAt(piece)
	if at < 0 || len(piece) < at+len(keyword) || !strings.EqualFold(piece[at:at+len(keyword)], keyword) {
		return false
	}
	after := at + len(keyword)
	return after == len(piece) || unicode.IsSpace(rune(piece[after]))
}

// seedKeywordAt is where the instruction keyword of a piece starts: the first character of its
// first line that is neither blank nor a comment, or -1 for a piece that is only comments.
func seedKeywordAt(piece string) int {
	offset := 0
	for _, line := range strings.SplitAfter(piece, "\n") {
		body := strings.TrimSpace(line)
		if body != "" && !strings.HasPrefix(body, "#") {
			return offset + len(line) - len(strings.TrimLeftFunc(line, unicode.IsSpace))
		}
		offset += len(line)
	}
	return -1
}
