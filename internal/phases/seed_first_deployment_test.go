package phases

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/graph"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// WHAT A FIRST DEPLOYMENT FINDS OF A HAND-STARTED SERVICE IS WHAT THE DEPLOYER DERIVES (qits-5902). The
// deployer reads names from the service's deployments.yml, and refuses, or starts on empty data, when
// the bootstrap used others. The rules here are written down from qits-deployments-goservice:
// internal/resources (Resolve), internal/swarm (ownPrivateVolume, HandStarted), internal/deploy
// (placementOf) and internal/domain (WireAlias).
//
// TestSeedSiblings holds every hand-started service against its real file, at its newest release.

// seedHandStarted is a service as the bootstrap starts it.
type seedHandStarted struct {
	name        string // without the stack's prefix
	labels      map[string]string
	environment map[string]string
	mounts      []string // source:path, and :ro
	networks    []string
	secrets     []string
	// recorded is its rows at the deployer, by resource: a database or a client. Nil: it has none.
	recorded map[string]string
}

var seedFirstDatabase = regexp.MustCompile(`^qits_[a-z0-9_]{1,58}$`)

// seedFirstDeployment is everything of h that the deployer derives otherwise from deploymentsYml.
func seedFirstDeployment(h seedHandStarted, repository, deploymentsYml, env string, databases []string) []string {
	declared := map[string]any{}
	if err := yaml.Unmarshal([]byte(deploymentsYml), &declared); err != nil {
		return []string{err.Error()}
	}
	text := func(key, otherwise string) string {
		if value, ok := declared[key]; ok {
			return fmt.Sprint(value)
		}
		return otherwise
	}
	var wrong []string
	is := func(what, has, wants string) {
		if has != wants {
			wrong = append(wrong, what+" is "+fmt.Sprintf("%q", has)+", and the deployer's is "+fmt.Sprintf("%q", wants))
		}
	}
	application := text("application", repository)
	alias := env + "-" + application
	is("the service", h.name, alias)
	is("the label "+PipelineApplicationLabel, h.labels[PipelineApplicationLabel], env+":"+application)
	for _, label := range []string{PipelineDeploymentLabel, PipelineNodesLabel} {
		if _, has := h.labels[label]; has {
			wrong = append(wrong, "it has the label "+label+", which only a deployment writes")
		}
	}
	network := map[string]string{"private": PrivateNetwork, "isolated": ""}[text("exposure", "public")]
	if text("exposure", "public") == "public" {
		network = Network
	}
	if network != "" && !slices.Contains(h.networks, network) {
		wrong = append(wrong, "it is not on "+network)
	}

	// The databases and the idp client, by their resource's name.
	derived := map[string]string{}
	for _, resource := range seedSibEntries(declared["resources"]) {
		parts := strings.Split(resource, ":")
		prefix := "QITS_RESOURCE_" + strings.ToUpper(strings.ReplaceAll(parts[1], "-", "_")) + "_"
		if parts[0] == "idp" {
			derived["idp"] = alias
			if application == model.Application("idp") {
				continue // it mints its tokens itself, and no client exists before it runs
			}
			is("the idp client", h.environment["QITS_RESOURCE_IDP_CLIENT_ID"], alias)
			seedFirstHas(h, &wrong, "QITS_RESOURCE_IDP_URL", "QITS_RESOURCE_IDP_CLIENT_SECRET")
			continue
		}
		if parts[0] != "postgresql" {
			wrong = append(wrong, "the resource "+resource+" is none this check knows")
			continue
		}
		database := "qits_" + strings.ReplaceAll(strings.ToLower(strings.TrimPrefix(application, "qits-")), "-", "_")
		if len(parts) > 2 {
			database = parts[2]
		}
		derived[parts[1]] = database
		if !seedFirstDatabase.MatchString(database) {
			wrong = append(wrong, "the deployer takes no database "+database)
		}
		is(prefix+"URL", h.environment[prefix+"URL"], "jdbc:postgresql://"+env+"-qits-oci-postgresql-private:5432/"+database)
		is(prefix+"USERNAME", h.environment[prefix+"USERNAME"], database)
		seedFirstHas(h, &wrong, prefix+"PASSWORD")
		if !slices.Contains(databases, database) {
			wrong = append(wrong, "seed-postgres creates no database "+database)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(h.environment)) {
		if resource, ok := strings.CutSuffix(name, "_URL"); ok && strings.HasPrefix(name, "QITS_RESOURCE_") &&
			derived[strings.ToLower(strings.TrimPrefix(resource, "QITS_RESOURCE_"))] == "" {
			wrong = append(wrong, name+" is of no declared resource")
		}
	}
	if h.recorded != nil && !maps.Equal(h.recorded, derived) {
		wrong = append(wrong, fmt.Sprintf("its rows at the deployer are %v, and a deployment has %v", h.recorded, derived))
	}

	// What it keeps its data on.
	for _, volume := range seedSibEntries(declared["volumes"]) {
		parts := strings.SplitN(volume, ":", 3)
		source := parts[1]
		if parts[0] == "private" {
			source = application + "-" + parts[1]
			// The deployer mounts the predecessor's volume as long as there is none of its own.
			if before := text("renamed_from", ""); before != "" && !seedFirstMounts(h, source) {
				source = before + "-" + parts[1]
			}
		}
		if mount := source + ":" + parts[2]; !slices.Contains(h.mounts, mount) {
			wrong = append(wrong, "it does not mount "+mount)
		}
	}
	for _, bind := range seedSibEntries(declared["binds"]) {
		if !slices.Contains(h.mounts, bind) {
			wrong = append(wrong, "the bind "+bind+" is not mounted")
		}
	}
	for _, secret := range h.secrets {
		if strings.HasPrefix(secret, "qits-tls-") {
			wrong = append(wrong, "the secret "+secret+" has a name that the deployer gives")
		}
	}
	return wrong
}

// seedFirstHas asks for the presence: a password or a secret has no value before its phase ran.
func seedFirstHas(h seedHandStarted, wrong *[]string, names ...string) {
	for _, name := range names {
		if _, ok := h.environment[name]; !ok {
			*wrong = append(*wrong, name+" is missing")
		}
	}
}

func seedFirstMounts(h seedHandStarted, source string) bool {
	return slices.ContainsFunc(h.mounts, func(mount string) bool { return strings.HasPrefix(mount, source+":") })
}

// seedFirstOfStack is a service of the seed stack's file.
func seedFirstOfStack(name string, service map[string]any) seedHandStarted {
	h := seedHandStarted{name: name, labels: map[string]string{}, environment: map[string]string{}}
	list := func(value any) (entries []string) {
		switch of := value.(type) {
		case []any:
			for _, entry := range of {
				if secret, ok := entry.(map[string]any); ok {
					entry = secret["source"]
				}
				entries = append(entries, fmt.Sprint(entry))
			}
		case map[string]any:
			entries = slices.Sorted(maps.Keys(of))
		}
		return entries
	}
	into := func(to map[string]string, value any) {
		of, _ := value.(map[string]any)
		for key, one := range of {
			to[key] = fmt.Sprint(one)
		}
	}
	into(h.environment, service["environment"])
	if deploy, ok := service["deploy"].(map[string]any); ok {
		into(h.labels, deploy["labels"])
	}
	h.mounts, h.networks, h.secrets = list(service["volumes"]), list(service["networks"]), list(service["secrets"])
	return h
}

// seedFirstNodesControl is nodes-control as the phase of its name starts and records it: not the constants, but
// the command and the statements.
func seedFirstNodesControl(t *testing.T) seedHandStarted {
	t.Helper()
	var create []string
	b := testBoot(t, map[string]string{"QITS_DOMAIN": "example.org", "QITS_ENV_NAME": "prod"},
		proctest.NewScripted(func(argv []string) proc.ProcessResult {
			if strings.HasPrefix(strings.Join(argv, " "), "docker service create") {
				create = argv
			}
			return proctest.OK()
		}), nil)
	h := seedHandStarted{labels: map[string]string{}, environment: map[string]string{}, recorded: map[string]string{}}
	b.connectPostgres = func(context.Context, string, string, string) (bootPostgres, error) {
		return seedFirstRows{h.recorded}, nil
	}
	b.State.PgNodesControlPassword, b.State.PgNodesControlEventstreamPassword = nodesWorldDB, nodesWorldStream
	b.State.ServiceClientSecrets[model.Application(model.NodesControl)] = nodesWorldClient
	if err := newPipelinePhases(b).startNodesControl(context.Background(), &recorder{},
		model.WireAlias(model.NodesControl, "prod")); err != nil {
		t.Fatal(err)
	}
	for i := 0; i+1 < len(create); i++ {
		name, value, _ := strings.Cut(create[i+1], "=")
		switch create[i] {
		case "--name":
			h.name = create[i+1]
		case "--label":
			h.labels[name] = value
		case "--env":
			h.environment[name] = value
		case "--network":
			h.networks = append(h.networks, create[i+1])
		case "--mount":
			fields := map[string]string{}
			for _, field := range strings.Split(create[i+1], ",") {
				key, value, _ := strings.Cut(field, "=")
				fields[key] = value
			}
			mount := fields["source"] + ":" + fields["target"]
			if _, readOnly := fields["readonly"]; readOnly {
				mount += ":ro"
			}
			h.mounts = append(h.mounts, mount)
		}
	}
	return h
}

// seedFirstRows is the deployer's registry: the database or the client that is recorded, by resource.
type seedFirstRows struct{ rows map[string]string }

func (seedFirstRows) PgExec(context.Context, string) error { return errors.New("only rows here") }
func (seedFirstRows) Close(context.Context) error          { return nil }
func (r seedFirstRows) PgQuery(_ context.Context, _ string, args ...any) ([][]string, error) {
	// id, application, environment, resource, type, the name, the password: PgRecordDatabase and PgWriteIdpClient.
	r.rows[args[3].(string)] = args[5].(string)
	return nil, nil
}

// firstDeployments is every service that the bootstrap starts by hand, against its deployments.yml at the
// release that a bootstrap deploys.
func (r *seedSibRun) firstDeployments(t *testing.T) error {
	env := r.b.Config.EnvName
	tokens, err := r.s.tokens(r.ctx)
	if err != nil {
		return err
	}
	stack := map[string]any{}
	if err := yaml.Unmarshal([]byte(platform.ComposeTemplate(tokens)), &stack); err != nil {
		return err
	}
	services, _ := stack["services"].(map[string]any)
	started := map[string]seedHandStarted{}
	for name, service := range services {
		of, _ := service.(map[string]any)
		started[name] = seedFirstOfStack(name, of)
	}
	nodes := seedFirstNodesControl(t)
	started[nodes.name] = nodes

	var wrong []string
	for _, name := range model.Core {
		if model.SeedDeployOnly[name] && name != model.NodesControl {
			continue
		}
		alias := model.WireAlias(name, env)
		if name == "oci-postgresql" {
			alias = model.WireAlias(model.PrivatePostgres, env)
		}
		version := model.NewestRelease(r.b.Git.TagsNewestFirst(r.ctx, r.b.State.RepoDir(name), "main"))
		text, err := r.fileAt(name, version, graph.DeploymentsPath)
		if err != nil {
			return err
		}
		h, ok := started[alias]
		if !ok {
			wrong = append(wrong, "nothing starts "+alias)
			continue
		}
		delete(started, alias)
		for _, one := range seedFirstDeployment(h, model.Repo(name), text, env, SeedSeedDatabases) {
			wrong = append(wrong, alias+" at "+version+": "+one)
		}
		fmt.Println("        " + alias + " <- " + version)
	}
	for _, name := range slices.Sorted(maps.Keys(started)) {
		wrong = append(wrong, name+" is started by hand and compared with nothing")
	}
	if len(wrong) > 0 {
		return errors.New(strings.Join(wrong, "; "))
	}
	return nil
}

// seedFirstNodesYml is what counts of nodes-control's deployments.yml at 2026.1229.73343.
const seedFirstNodesYml = "application: nodes-control\nexposure: private\n" +
	"resources: postgresql:db, postgresql:eventstream:qits_nodes_control_eventstream, idp:client\n"

func TestSeedFirstDeploymentOfNodesControlFindsWhatTheDeployerDerives(t *testing.T) {
	h := seedFirstNodesControl(t)
	if wrong := seedFirstDeployment(h, "nodes-control-goservice", seedFirstNodesYml, "prod", SeedSeedDatabases); len(wrong) != 0 {
		t.Error(strings.Join(wrong, "\n"))
	}
	for _, database := range SeedSeedDatabases {
		if !seedFirstDatabase.MatchString(database) {
			t.Errorf("the deployer takes no database %s", database)
		}
	}
}

// Each difference is named.
func TestSeedFirstDeploymentNamesEveryDifference(t *testing.T) {
	const yml = "exposure: private\nrenamed_from: qits-old\nbinds: /a:/b:ro\n" +
		"volumes: private:data:/data\nresources: postgresql:db, idp:client\n"
	right := func() seedHandStarted {
		return seedHandStarted{name: "prod-qits-x-y", labels: map[string]string{PipelineApplicationLabel: "prod:qits-x-y"},
			environment: map[string]string{
				"QITS_RESOURCE_DB_URL":      "jdbc:postgresql://prod-qits-oci-postgresql-private:5432/qits_x_y",
				"QITS_RESOURCE_DB_USERNAME": "qits_x_y", "QITS_RESOURCE_DB_PASSWORD": "",
				"QITS_RESOURCE_IDP_URL": "u", "QITS_RESOURCE_IDP_CLIENT_ID": "prod-qits-x-y", "QITS_RESOURCE_IDP_CLIENT_SECRET": ""},
			mounts: []string{"qits-x-y-data:/data", "/a:/b:ro"}, networks: []string{Network, PrivateNetwork},
			recorded: map[string]string{"db": "qits_x_y", "idp": "prod-qits-x-y"}}
	}
	for want, change := range map[string]func(h *seedHandStarted){
		"":            func(*seedHandStarted) {},
		"the service": func(h *seedHandStarted) { h.name = "prod-x-y" },
		"the label":   func(h *seedHandStarted) { h.labels[PipelineApplicationLabel] = "prod:x-y" },
		"only a deployment writes": func(h *seedHandStarted) {
			h.labels[PipelineDeploymentLabel] = "1"
		},
		"not on qits-private":        func(h *seedHandStarted) { h.networks = []string{Network} },
		"QITS_RESOURCE_DB_URL is":    func(h *seedHandStarted) { h.environment["QITS_RESOURCE_DB_URL"] = "jdbc:postgresql://x:5432/x_y" },
		"QITS_RESOURCE_DB_USERNAME":  func(h *seedHandStarted) { h.environment["QITS_RESOURCE_DB_USERNAME"] = "x_y" },
		"DB_PASSWORD is missing":     func(h *seedHandStarted) { delete(h.environment, "QITS_RESOURCE_DB_PASSWORD") },
		"of no declared resource":    func(h *seedHandStarted) { h.environment["QITS_RESOURCE_MORE_URL"] = "" },
		"the idp client":             func(h *seedHandStarted) { h.environment["QITS_RESOURCE_IDP_CLIENT_ID"] = "qits-x-y" },
		"its rows at the deployer":   func(h *seedHandStarted) { h.recorded["db"] = "x_y" },
		"does not mount qits-old-da": func(h *seedHandStarted) { h.mounts[0] = "x-y-data:/data" },
		"the bind /a:/b:ro":          func(h *seedHandStarted) { h.mounts[1] = "/a:/b" },
		"a name that the deployer":   func(h *seedHandStarted) { h.secrets = []string{"qits-tls-x"} },
	} {
		h := right()
		change(&h)
		wrong := seedFirstDeployment(h, "qits-x-y", yml, "prod", []string{"qits_x_y"})
		if want == "" && len(wrong) != 0 || want != "" && (len(wrong) != 1 || !strings.Contains(wrong[0], want)) {
			t.Errorf("%q: %q", want, wrong)
		}
	}
	// The predecessor's volume is the one, as long as there is none of its own; and the database has to be made.
	h := right()
	h.mounts[0] = "qits-old-data:/data"
	if wrong := seedFirstDeployment(h, "qits-x-y", yml, "prod", nil); len(wrong) != 1 ||
		wrong[0] != "seed-postgres creates no database qits_x_y" {
		t.Errorf("%q", wrong)
	}
}
