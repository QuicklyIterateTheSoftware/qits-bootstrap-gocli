package contracts_test

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"qits.wohlben.eu/qits-integrations-golib/contracts"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
)

// No call to a qits service without its row (qits-1149; Java: BootstrapCallGuardTest): the set
// of calls is read off the code, never off the table itself.
//
// THE API TYPES, BY RUNNING THEM. Every exported method of every internal/api *API type, of
// BootstrapPublishCredential and of TokenClient is invoked against a local server that records
// each request and answers 200 with a body every reader accepts. A request is covered when a row
// of the same method has a path template it fits and the same query names. A method that sends
// nothing (an accessor, a url builder) records nothing and needs nothing. A new *API type fails
// here until it has a factory below, so it cannot slip past by not being constructed.
//
// THE PHASES, BY READING THEM. A phase that dials a Requester directly is not inside an API type
// for the first half to run; every such site outside internal/api has to be one of directSites,
// each naming the row it is or why it is none.
//
// THE EXCLUSIONS ARE NAMED, EACH WITH ITS REASON, and a stale one fails like a missing row.

// excludedPaths are requests no row is owed for, by the path they end in, or begin with where the key
// ends in a slash, and why.
var excludedPaths = map[string]string{
	"/q/health/ready": "a readiness probe: Quarkus' own health route, no API of the service",
	"/home": "PdAPI.MoveHome names the application and, in ?environment=, its environment (qits-5767):" +
		" the provider's recording asks by the id <environment>:<application>, which refuses that query",
	"/nodes/api/": "nodes-control is of the project nodes, and no repository of qits takes a Go module of" +
		" another project: its golden masters cannot be read here (qits-5767). What is sent and read is" +
		" held to its docs/contract.md by the fakes of pipeline_nodes_test.go",
}

// uncalledMethods are exported API methods no phase calls, so no request of theirs is ever made.
var uncalledMethods = map[string]string{
	"ServiceClientsAPI.Source": "called by no phase, only by its unit test",
}

// directSites are the direct call sites outside the API types: a fragment of the call's own text,
// and the row it is ("row: <provider> <operationId> <status>") or the reason it is none. Each is
// named as the Java's DIRECT_SITES named its counterpart; the Go window is the call's line, so a
// fragment is the receiver and the call rather than the path, which sits on the next line.
//
// The Java's pattern matched only http.<verb>( and HttpRequest.newBuilder(, so two of its
// counterparts are no direct site there: Boot.releasePublishCredential's publishCredential.delete()
// and the zone's zone.delete(…). The Go pattern matches any .<Verb>(ctx, so those two — and the
// one git call it also catches — are named here with what they are.
var directSites = map[string]string{
	"return func(ctx context.Context) api.Response { return b.HTTP.Get(ctx, url, map[string]string{}) }": "excluded: a readiness probe" +
		" (seed-health's get, every url it is handed ends in /q/health/ready)",
	"pipelineWarmWhenGuardRefused(b.HTTP.PostJSON(ctx,": "row: qits-deployments-goservice softwareReleased 401",
	"b.HTTP.Get(ctx, probe.What": "excluded: names-ready asks whether a public name answers over TLS at all —" +
		" any status is an answer, so no service's API is read. Its private" +
		" hosts are asked the same way by api/HttpProbe, in a helper",
	"b.HTTP.Get(ctx, anchorsURL": "excluded: docker-anchor reads qits-certificates' public CA bundle" +
		" (GET /api/anchors, open to all, PEM text): no credential and no" +
		" JSON body to hold a contract row against (qits-3273)",
	"return credential.Delete(ctx)": "excluded: BootstrapPublishCredential.Delete, an API type's own method" +
		" (the Java's publishCredential.delete()): its request is made inside internal/api," +
		" and the first half of this guard holds it to a row",
	"answer = zone.Delete(ctx, relative, step.Type)": "excluded: the Hetzner DNS zone (the Java's" +
		" zone.delete): a third party's API, which publishes no golden masters to hold a row against",
	"sha := b.Git.Head(ctx, webui)": "excluded: git rev-parse HEAD in a checkout, not an HTTP call",
}

// directCall is a Requester method called outside internal/api, or the package's Post.
var directCall = regexp.MustCompile(`\.(Get|Head|Delete|PostForm|PostJSON|PatchJSON|PutJSON|PutFile)\(ctx|\bapi\.Post\(`)

// guardAnswer is the body every reader in the API types accepts as a success.
const guardAnswer = `{"access_token":"t","refresh_token":"r","expires_in":60,"clientId":"c","secret":"s","token":"t"}`

type guardServer struct {
	*httptest.Server
	mu       sync.Mutex
	requests []string
}

func startGuardServer(t *testing.T) *guardServer {
	g := &guardServer{}
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		request := r.Method + " " + r.URL.EscapedPath()
		if r.URL.RawQuery != "" {
			request += "?" + r.URL.RawQuery
		}
		g.mu.Lock()
		g.requests = append(g.requests, request)
		g.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte(guardAnswer))
		}
	}))
	t.Cleanup(g.Close)
	return g
}

func (g *guardServer) take() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := g.requests
	g.requests = nil
	return out
}

// factories build each client type at the address its rows are written against.
func factories(base string) map[string]any {
	h := api.NewHTTP()
	return map[string]any{
		"ArtifactsAPI":      artifactsAPI(base),
		"CertificatesAPI":   certificatesAPI(base, api.FixedCredential("guard")),
		"EventsAPI":         eventsAPI(base),
		"GitHostAPI":        githostAPI(base),
		"IdpAPI":            idpAPI(base),
		"NodesAPI":          api.NewNodesAPI(h, base+"/nodes", bearer),
		"PdAPI":             pdAPI(base),
		"ProjectsAPI":       projectsAPI(base),
		"ReleaseAPI":        releaseAPI(base),
		"MaintenanceAPI":    maintenanceAPI(base),
		"ServiceClientsAPI": api.NewServiceClientsAPI(h, base+"/idp", "qits-bootstrap", "secret"),
		"SystemAPI":         systemAPI(base),
		"BootstrapPublishCredential": api.NewBootstrapPublishCredential(h, api.NewIdpAPI(h, base+"/idp"), base+"/idp",
			"qits-bootstrap", "secret", "dev", "qits-platform"),
		"TokenClient": api.NewTokenClient(),
	}
}

func TestEveryRequestAnAPITypeMakesHasARow(t *testing.T) {
	server := startGuardServer(t)
	ops := recordedRequests(t)
	built := factories(server.URL)
	var failures []string
	types, err := apiTypes()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range types {
		if _, ok := built[name]; !ok {
			failures = append(failures, name+" is an API type the guard cannot build: give it a factory in factories()")
		}
	}
	uncalled := map[string]bool{}
	for m := range uncalledMethods {
		uncalled[m] = true
	}
	excludedSeen := map[string]bool{}
	for _, typeName := range sortedNames(built) {
		client := reflect.ValueOf(built[typeName])
		for _, method := range exportedMethods(client.Type()) {
			name := typeName + "." + method.Name
			if uncalledMethods[name] != "" {
				delete(uncalled, name)
				continue
			}
			server.take()
			if err := invoke(t, server.URL, client, name, method); err != nil {
				failures = append(failures, err.Error())
				continue
			}
			for _, request := range server.take() {
				path, _, _ := strings.Cut(strings.SplitN(request, " ", 2)[1], "?")
				excluded := ""
				for p := range excludedPaths {
					if strings.HasSuffix(path, p) || strings.HasSuffix(p, "/") && strings.HasPrefix(path, p) {
						excluded = p
					}
				}
				if excluded != "" {
					excludedSeen[excluded] = true
				} else if !covered(ops, request) {
					failures = append(failures, name+" sends "+request+", and no row of the table is that call")
				}
			}
		}
	}
	for m := range uncalled {
		failures = append(failures, "uncalledMethods names "+m+", which no API type has any more")
	}
	for p := range excludedPaths {
		if !excludedSeen[p] {
			failures = append(failures, "excludedPaths names "+p+", which nothing sends")
		}
	}
	if len(failures) > 0 {
		sort.Strings(failures)
		t.Fatal(strings.Join(failures, "\n"))
	}
}

// What uncalledMethods says, checked: no non-test source outside internal/api calls one.
func TestTheUncalledMethodsAreCalledByNothing(t *testing.T) {
	sources, err := mainSources()
	if err != nil {
		t.Fatal(err)
	}
	for qualified := range uncalledMethods {
		_, method, _ := strings.Cut(qualified, ".")
		call := regexp.MustCompile(`\.` + regexp.QuoteMeta(method) + `\(`)
		for _, source := range sources {
			if strings.Contains(filepath.ToSlash(source), "/internal/api/") {
				continue
			}
			raw, err := os.ReadFile(source)
			if err != nil {
				t.Fatal(err)
			}
			if call.Match(raw) {
				t.Errorf("%s is called from %s: it needs a row, not an exclusion", qualified, filepath.Base(source))
			}
		}
	}
}

func TestEveryDirectCallSiteIsNamed(t *testing.T) {
	sources, err := mainSources()
	if err != nil {
		t.Fatal(err)
	}
	ops := rows()
	seen := map[string]bool{}
	for _, source := range sources {
		if strings.Contains(filepath.ToSlash(source), "/internal/api/") {
			continue
		}
		raw, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		for _, m := range directCall.FindAllStringIndex(text, -1) {
			// The call's own text: from the receiver to the end of its line.
			start := max(strings.LastIndex(text[:m[0]], "\n"), m[0]-200, 0)
			end := strings.Index(text[m[1]:], "\n")
			if end < 0 {
				end = len(text) - m[1]
			}
			call := text[start : m[1]+end]
			site := ""
			for fragment := range directSites {
				if strings.Contains(call, fragment) {
					site = fragment
				}
			}
			if site == "" {
				t.Errorf("%s: %s\n  is an HTTP call outside the API types that directSites does not name", filepath.Base(source), strings.TrimSpace(call))
				continue
			}
			seen[site] = true
			if verdict := directSites[site]; strings.HasPrefix(verdict, "row: ") && !rowExists(ops, strings.TrimPrefix(verdict, "row: ")) {
				t.Errorf("%s: %s names %s, which the table does not hold", filepath.Base(source), site, verdict)
			}
		}
	}
	for _, s := range sortedNames(directSites) {
		if !seen[s] {
			t.Errorf("directSites names '%s', which no call has", s)
		}
	}
	// The row a site names exists even while no code has the site.
	for _, verdict := range directSites {
		if strings.HasPrefix(verdict, "row: ") && !rowExists(ops, strings.TrimPrefix(verdict, "row: ")) {
			t.Errorf("directSites names %s, which the table does not hold", verdict)
		}
	}
}

// --- the comparison ------------------------------------------------------------------------------

// covered: whether a row is this request — the method, a path the template fits, the same query
// names.
func covered(ops []contracts.Operation, request string) bool {
	method, target, _ := strings.Cut(request, " ")
	path, rawQuery, _ := strings.Cut(target, "?")
	var query []string
	if rawQuery != "" {
		for _, pair := range strings.Split(rawQuery, "&") {
			name, _, _ := strings.Cut(pair, "=")
			query = append(query, name)
		}
	}
	sort.Strings(query)
	for _, op := range ops {
		names := sortedNames(op.Query)
		if op.Method == method && template(op.Path).MatchString(path) && slices.Equal(names, query) {
			return true
		}
	}
	return false
}

var templateParam = regexp.MustCompile(`\{[A-Za-z0-9_]+\}`)

func template(path string) *regexp.Regexp {
	var b strings.Builder
	at := 0
	for _, m := range templateParam.FindAllStringIndex(path, -1) {
		b.WriteString(regexp.QuoteMeta(path[at:m[0]]))
		b.WriteString("[^/]+")
		at = m[1]
	}
	b.WriteString(regexp.QuoteMeta(path[at:]))
	return regexp.MustCompile("^" + b.String() + "$")
}

// rowExists: "<provider> <operationId> <status>" is a row of the table.
func rowExists(all []row, spec string) bool {
	parts := strings.Fields(spec)
	if len(parts) != 3 {
		return false
	}
	for _, r := range all {
		if r.provider.repository != parts[0] || r.OperationID != parts[1] {
			continue
		}
		masters, err := contracts.ReadGoldenMasters(r.provider.fsys, r.provider.repository)
		if err != nil {
			continue
		}
		if op, err := masters.Operation(r.State, r.OperationID); err == nil && fmt.Sprint(op.Status) == parts[2] {
			return true
		}
	}
	return false
}

// --- running the clients -------------------------------------------------------------------------

// exportedMethods are the methods of the type itself; lifecycle ends (Close, Delete) last.
func exportedMethods(t reflect.Type) []reflect.Method {
	var out []reflect.Method
	for i := 0; i < t.NumMethod(); i++ {
		m := t.Method(i)
		if m.Name == "String" || m.Name == "GoString" {
			continue
		}
		out = append(out, m)
	}
	last := func(m reflect.Method) bool { return m.Name == "Close" || m.Name == "Delete" }
	sort.SliceStable(out, func(i, j int) bool {
		if last(out[i]) != last(out[j]) {
			return !last(out[i])
		}
		return out[i].Name < out[j].Name
	})
	return out
}

var (
	contextType    = reflect.TypeOf((*context.Context)(nil)).Elem()
	supplierType   = reflect.TypeOf(api.Supplier(nil))
	rerunType      = reflect.TypeOf(api.RerunQA)
	credentialType = reflect.TypeOf(api.WorkstationCredential{})
	durationType   = reflect.TypeOf(time.Duration(0))
)

// invoke calls one method with a value of each parameter type the clients take. Go keeps no
// parameter names, so the strings that are not free text are named per method in fixed: a url is
// this server's idp (TokenClient is told where the idp is per call), a maven file's extension is
// jar, the only one any phase asks for, and a daemon's binary is a file that exists.
func invoke(t *testing.T, base string, client reflect.Value, name string, method reflect.Method) error {
	fixed := map[string]map[int]any{
		"TokenClient.Exchange":        {1: base + "/idp"},
		"ArtifactsAPI.MavenPublished": {4: "jar"},
		"ArtifactsAPI.PublishDaemon":  {3: guardFile(t)},
	}
	mt := method.Type
	args := []reflect.Value{client}
	for i := 1; i < mt.NumIn(); i++ {
		index := i - 1
		in := mt.In(i)
		if v, ok := fixed[name][index]; ok {
			args = append(args, reflect.ValueOf(v))
			continue
		}
		switch {
		case in == contextType:
			args = append(args, reflect.ValueOf(context.Background()))
		case in == rerunType:
			args = append(args, reflect.ValueOf(api.RerunQA))
		case in == supplierType:
			args = append(args, reflect.ValueOf(api.Fixed("Bearer guard")))
		case in == credentialType:
			args = append(args, reflect.ValueOf(api.WorkstationCredential{IdpURL: base + "/idp", Audience: "qits-platform", RefreshToken: "r"}))
		case in == durationType:
			args = append(args, reflect.ValueOf(time.Second))
		case in == reflect.TypeOf([]string{}):
			args = append(args, reflect.ValueOf([]string{"443/tcp"}))
		case in.Kind() == reflect.String:
			args = append(args, reflect.ValueOf(fmt.Sprintf("p%d", index)).Convert(in))
		case in.Kind() == reflect.Int:
			args = append(args, reflect.ValueOf(2).Convert(in))
		case in.Kind() == reflect.Bool:
			args = append(args, reflect.ValueOf(true))
		default:
			return fmt.Errorf("%s takes a %s, which the guard cannot make up", name, in)
		}
	}
	// A client that errs on what it was answered has still made its request.
	method.Func.Call(args)
	return nil
}

func guardFile(t *testing.T) string {
	file := filepath.Join(t.TempDir(), "qits-guard")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

// apiTypes are every exported type of internal/api whose name ends in API, read off its sources.
func apiTypes() ([]string, error) {
	dir := filepath.Join(contracts.RepositoryRoot("."), "internal", "api")
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	var out []string
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fset, f, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		for _, decl := range parsed.Decls {
			g, ok := decl.(*ast.GenDecl)
			if !ok || g.Tok != token.TYPE {
				continue
			}
			for _, spec := range g.Specs {
				ts := spec.(*ast.TypeSpec)
				if ts.Name.IsExported() && strings.HasSuffix(ts.Name.Name, "API") {
					out = append(out, ts.Name.Name)
				}
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// mainSources are the repository's non-test Go files.
func mainSources() ([]string, error) {
	var out []string
	err := filepath.WalkDir(contracts.RepositoryRoot("."), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "vendor" || d.Name() == "testdata") {
			return filepath.SkipDir
		}
		if !d.IsDir() && strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
			out = append(out, path)
		}
		return nil
	})
	return out, err
}

func sortedNames[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
