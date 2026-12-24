//go:build port_seed

package phases

import (
	"context"
	"encoding/base64"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-integrations-golib/docker"
)

// composeFile is the phase "compose-file": the seed compose file, filled with tokens.
func (s *seedPhases) composeFile() engine.Phase {
	return engine.Phase{ID: "compose-file", Title: "generate the seed compose file",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := s.boot
			values, err := s.tokens(ctx)
			if err != nil {
				return err
			}
			content := []byte(platform.ComposeTemplate(values))
			if err := os.WriteFile(b.State.ComposeFile, content, 0o644); err != nil {
				if !errors.Is(err, fs.ErrPermission) {
					return err
				}
				// Same migration relic as the state file: a pre-CLI bootstrap wrote it as root.
				if err := os.Remove(b.State.ComposeFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return err
				}
				if err := os.WriteFile(b.State.ComposeFile, content, 0o644); err != nil {
					return err
				}
			}
			pc.Log("  " + b.State.ComposeFile)
			pc.Note(filepath.Base(b.State.ComposeFile))
			return nil
		}}
}

// seedDockerConfigJSON is the docker CLI's own config.json: an auths entry per host, each one
// base64 of <id>:<secret> — the same bytes `docker login` would store. Hand-written, because
// base64 has no character JSON escapes and the only values that could need quoting are the hosts,
// which are deployment facts and escaped here anyway.
//
// THE CLI MATCHES AN ENTRY BY HOST AND NOTHING ELSE, which is why more than one is not a widening:
// a pull of registry.…/qits/x never presents the mirror's line. One secret behind both, because
// both are the same client at the same edge. Java: SeedPhases.dockerConfigJson.
func seedDockerConfigJSON(hosts []string, clientID, secret string) string {
	auth := seedDockerAuth(clientID, secret)
	entries := make([]string, 0, len(hosts))
	for _, host := range hosts {
		quoted := strings.ReplaceAll(strings.ReplaceAll(host, `\`, `\\`), `"`, `\"`)
		entries = append(entries, `"`+quoted+`":{"auth":"`+auth+`"}`)
	}
	return `{"auths":{` + strings.Join(entries, ",") + "}}\n"
}

// seedDockerAuth is base64 of <id>:<secret>, the auth of one config.json entry.
func seedDockerAuth(clientID, secret string) string {
	return base64.StdEncoding.EncodeToString([]byte(clientID + ":" + secret))
}

// --- what a domain adds -------------------------------------------------------------------------

// dnsHetznerSecret is the phase "acme-dns-secret": it creates the immutable, content-versioned
// Swarm secret the SEED qits-certificates reads for DNS-01 (qits-3273). Only the seed calls Hetzner
// directly; the deployed service goes through qits-egress, which gets the token as a deployer
// setting instead.
func (s *seedPhases) dnsHetznerSecret(domain string) engine.Phase {
	return engine.Phase{ID: "acme-dns-secret", Title: "store the DNS-01 credential in Swarm",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := s.boot
			mode, err := config.AcmeModeOf(b.Config)
			if err != nil {
				return err
			}
			if mode == config.AcmeOff {
				return engine.Skip("QITS_ACME_MODE=off — no DNS credential is needed")
			}
			if name := strings.TrimSpace(b.Config.DNSHetznerSecret); name != "" {
				if err := Must(b.Docker.SecretInspect(ctx, name, nil),
					"configured DNS-01 Swarm secret "+name+" does not exist"); err != nil {
					return err
				}
				pc.Note("kept " + name)
				return nil
			}
			token := strings.TrimSpace(b.Config.DNSHetznerToken)
			if token == "" {
				return errors.New("QITS_DNS_HETZNER_TOKEN is required for DNS-01 on " + domain)
			}
			name := platform.SecretName(token)
			if existing := b.Docker.SecretInspect(ctx, name, nil); existing.OK() {
				pc.Note("kept " + name)
				return nil
			}
			if err := Must(b.Docker.SecretCreate(ctx, name, token, pc.Log),
				"creating the DNS-01 Swarm secret failed"); err != nil {
				return err
			}
			pc.Note("created " + name)
			return nil
		}}
}

// SeedSeedTlsScript is THE SEED TLS VOLUME, OWNED BY THE SERVICES' USER (qits-3273).
// qits-certificates writes the certificate it serves there (export-dir) and the seed registry
// reads it. A new named volume mounted where the image has no directory is root's, and
// qits-certificates runs as 1001, so this phase creates it and gives it to 1001 before the seed
// stack starts. Nothing is written into it here: the registry waits, restarting, until
// qits-certificates has written the first pair.
const SeedSeedTlsScript = "set -eu\nchown 1001:0 /tls\nchmod 0755 /tls\n" +
	"echo \"seed TLS volume ready\"\n"

// seedTlsVolume is the phase "seed-tls" — see SeedSeedTlsScript.
func (s *seedPhases) seedTlsVolume() engine.Phase {
	return engine.Phase{ID: "seed-tls", Title: "create the volume qits-certificates writes the served " +
		"certificate to",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := s.boot
			b.Docker.EnsureVolume(ctx, platform.SeedTLSVolume, pc.Log)
			argv, err := platform.DockerHostRunArgv(docker.HostRunRemovedSpec("alpine/git").
				Volume(platform.SeedTLSVolume + ":/tls").
				Entrypoint("sh").
				Args("-c", SeedSeedTlsScript).
				Build())
			if err != nil {
				return err
			}
			if err := Must(b.Docker.Run(ctx, proc.CmdOf(argv), pc.Log),
				"preparing "+platform.SeedTLSVolume+" failed"); err != nil {
				return err
			}
			pc.Note(platform.SeedTLSVolume + " owned by 1001")
			return nil
		}}
}

// tokens is the values the seed stack file is filled with.
func (s *seedPhases) tokens(ctx context.Context) (*platform.TokenValues, error) {
	b := s.boot
	env := b.Config.EnvName
	values := platform.NewTokenValues()
	values.Put("ENV_NAME", env)
	// EVERY WIRE ALIAS, EVERY CLIENT-ID KEY AND EVERY TIER LINE, derived rather than written
	// into the templates. All three move when an application changes plane — qits-deployments
	// and qits-events did on 2026-08-17 — so a template that spelled
	// `${ENV_NAME}-qits-deployments` was a second copy of model.WireAlias that could
	// not follow it, and one that spelled QITS_ENVIRONMENT told a platform service it had a
	// tier.
	e, err := b.Estate(ctx)
	if err != nil {
		return nil, err
	}
	values.PutTokens(model.ModelTokens(env, e.Repos(), e.Deploys()))
	composeFile := "docker-compose.qits.yml"
	if b.State.ComposeFile != "" {
		composeFile = filepath.Base(b.State.ComposeFile)
	}
	values.Put("COMPOSE_FILE", composeFile)
	values.Put("PORT", strconv.Itoa(b.Config.Port))
	// Neither generated file publishes this one any more — the byte plane is behind the edge —
	// but it is still filled, so a comment or a line that names it renders a number rather
	// than a placeholder.
	values.Put("GIT_HOST_PORT", strconv.Itoa(b.Config.GitHostPort))
	// Resolved by seed-postgres, which runs before the stack file is written.
	st := b.State
	values.Put("PG_SUPERUSER_PASSWORD", st.PgSuperuserPassword)
	values.Put("PG_DEPLOYMENTS_PASSWORD", st.PgDeploymentsPassword)
	values.Put("PG_DEPLOYMENTS_EVENTSTREAM_PASSWORD", st.PgDeploymentsEventstreamPassword)
	values.Put("PG_PLATFORM_IDP_PASSWORD", st.PgPlatformIdpPassword)
	values.Put("PG_PLATFORM_IDP_EVENTSTREAM_PASSWORD", st.PgPlatformIdpEventstreamPassword)
	values.Put("PG_EVENTS_PASSWORD", st.PgEventsPassword)
	// The Go registry's volume (qits-3560); its databases are spelled in the template.
	values.Put("ARTIFACTS_VOLUME", SeedArtifactsVolume)
	values.Put("PG_ARTIFACTS_PASSWORD", st.PgArtifactsPassword)
	values.Put("PG_ARTIFACTS_EVENTSTREAM_PASSWORD", st.PgArtifactsEventstreamPassword)
	// THE GO GIT HOST'S STORAGE, as its own deployments.yml names it (qits-3155): the seed
	// container has to use what the deployer hands its successor.
	declared, err := s.githostDeclaration()
	if err != nil {
		return nil, err
	}
	githost, err := declared.RequireSeedApplication()
	if err != nil {
		return nil, err
	}
	values.Put("GITHOST_DATABASE", githost.Database)
	values.Put("GITHOST_EVENTSTREAM_DATABASE", githost.EventstreamDatabase)
	values.Put("GITHOST_VOLUME", githost.Volume)
	values.Put("GITHOST_DATA_PATH", githost.DataPath)
	values.Put("PG_GITHOST_PASSWORD", st.PgGithostPassword)
	values.Put("PG_GITHOST_EVENTSTREAM_PASSWORD", st.PgGithostEventstreamPassword)
	values.Put("PG_PROJECTS_PASSWORD", st.PgProjectsPassword)
	values.Put("PG_PROJECTS_EVENTSTREAM_PASSWORD", st.PgProjectsEventstreamPassword)
	values.Put("PG_CERTIFICATES_PASSWORD", st.PgCertificatesPassword)
	values.Put("PG_CERTIFICATES_EVENTSTREAM_PASSWORD", st.PgCertificatesEventstreamPassword)
	values.Put("PG_SYSTEM_PASSWORD", st.PgSystemPassword)
	values.Put("PG_SYSTEM_EVENTSTREAM_PASSWORD", st.PgSystemEventstreamPassword)
	// The Go workspaces service's volume (qits-3354); its databases are spelled in the template.
	values.Put("WORKSPACES_VOLUME", SeedWorkspacesVolume)
	values.Put("PG_WORKSPACES_PASSWORD", st.PgWorkspacesPassword)
	values.Put("PG_WORKSPACES_EVENTSTREAM_PASSWORD", st.PgWorkspacesEventstreamPassword)
	// The idp derives its own issuer from QITS_DOMAIN now (qits-730) and reads no
	// environment variable for it, so this program writes nothing for it any more. IDP_DIAL
	// is the ADDRESS, environment-qualified like every other. See BootstrapConfig.IdpDialURL.
	values.Put("IDP_DIAL", b.Config.IdpDialURL())
	values.Put("PUSH_TOKEN", b.Config.PushToken)
	values.Put("MACHINE_REQUIRED", strconv.FormatBool(b.Config.MachineAuth))
	values.Put("DOCKER_GID", st.DockerGID)
	// THE IDP'S OWN SEED PAIR, and the only credential this program still records itself. The
	// seed stack hands it to qits-platform-idp as QITS_IDP_SEED_CLIENT_ID/_SECRET, which is
	// what the idp seeds its first database service client from — once, gated by an idp_seed
	// marker row rather than by these values, so rendering them on every boot seeds nothing
	// twice. They must be rendered on every boot: `seed-idp` writes this same stack file to
	// bring the idp up alone, before there is a client to create any other client with.
	values.Put("BOOTSTRAP_CLIENT_ID", st.BootstrapClientID)
	values.Put("BOOTSTRAP_CLIENT_SECRET", st.BootstrapSecret)
	// THE FIVE SEED SERVICES' OWN CREDENTIALS, resolved by `idp-clients` against the RUNNING
	// idp and recorded in qits-deployments' pd_resource registry — the same row the deployer
	// will inject as QITS_RESOURCE_IDP_* when it replaces each seed container.
	//
	// Keyed by the APPLICATION, because the id carries the environment name and a placeholder
	// cannot be spelled with a value the template does not know yet. There is deliberately NO
	// matching id token: a client id IS the wire alias, ${ALIAS_<APP>} already renders it, and
	// a second spelling would be a copy of model.WireAlias that cannot follow a plane
	// change. Empty until the phase has run, which is what a rerun of an earlier phase renders.
	for _, app := range model.SeedIdpClientApps {
		values.Put("IDP_CLIENT_SECRET_"+model.ClientKey(app), st.ServiceClientSecrets[model.Application(app)])
	}
	// NO BROWSER NAME IS A TOKEN ANY MORE. The door, the login host, the return-host
	// allow-list, the cookie domain, the rp id and the ceremony's origins were six tokens here
	// and seven keys across the two generated files — six readings of the ONE domain this run
	// is told, each free to go stale on its own. Two of them did, and sign-in broke on the live
	// platform. The domain is stated once, rendered once (below, for qits-deployments alone),
	// and every service derives its own names from the QITS_DOMAIN the deployer injects.
	// The accessors on BootstrapConfig that survive — PublicOrigin, IdpOrigin, EnvAuthority,
	// WebauthnRpID, BrowserSsoCookieDomain — are the CLOSING REPORT's, which tells a person
	// where to go and what their passkey is bound to. Telling a person is not configuring a
	// service.
	//
	// What QITS_DOMAIN adds: the seed TLS wiring and the domain itself, stated once.
	domain, err := b.Config.RequiredDomain()
	if err != nil {
		return nil, err
	}
	mode, err := config.AcmeModeOf(b.Config)
	if err != nil {
		return nil, err
	}
	// The names the derived wildcards cannot reach, and there are usually none: the
	// edge works the per-environment AND per-project wildcards out for itself, so
	// this is ad-hoc names only. Checked here, where a refusal is a message about a
	// knob rather than a failed order.
	extraSans, err := config.ExtraSans(b.Config, domain)
	if err != nil {
		return nil, err
	}
	// The address the edge writes node.<domain> with (qits-2292). Checked the same way
	// the host half checked it: four octets, never a name resolved here.
	publicIP, err := config.PublicIP(b.Config)
	if err != nil {
		return nil, err
	}
	values.PutAll(platform.DomainTokensOf(domain, mode.Word(), config.AcmeEmail(b.Config, domain),
		b.Config.DNSHetznerToken, b.Config.DNSHetznerSecret, extraSans, publicIP))
	// What the sources call the platform (qits-4823), for the services of the stack told it.
	names, err := b.SourceNames(ctx)
	if err != nil {
		return nil, err
	}
	for _, app := range []string{model.Artifacts, "system", model.Workspaces, model.Projects} {
		values.Put("SOURCE_NAMES_"+model.ClientKey(app), names.StackLines(app, domain))
	}
	// THE SEED REGISTRY ALWAYS HOLDS 443 (qits-3273). Every image push of the boot goes to
	// registry.qits.<domain>, and the seed deploys pull through the same name, so the seed
	// registry (qits-artifacts-goservice since qits-3560) answers it on 443 from the moment the seed stack is up, with the
	// certificate qits-certificates writes. The bootstrap ingress keeps port 80 (the progress
	// page) and hands 443 over in registry-tls-handoff.
	return values, nil
}
