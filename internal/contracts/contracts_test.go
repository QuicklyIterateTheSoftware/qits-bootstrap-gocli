package contracts_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"qits.wohlben.eu/qits-integrations-golib/contracts"
)

// pact is one provider's pact and the rows it was built from, in the table's order.
type pact struct {
	contracts.ConsumerPact
	masters *contracts.GoldenMasters
	rows    []row
}

// ownPacts is one pact per provider, every row of the table in it. A row whose recording the
// provider does not hold yet is left out with a log rather than failing the build: the Java
// table's pending rows, which the provider's next golden masters bring in.
func ownPacts(t *testing.T) []pact {
	t.Helper()
	all := rows()
	var out []pact
	for _, p := range providers {
		masters := contracts.MustReadGoldenMasters(t, p.fsys, p.repository)
		var mine []row
		var golden []contracts.GoldenRow
		for _, r := range all {
			if r.provider.repository != p.repository {
				continue
			}
			if !masters.Recorded(r.State, r.OperationID) {
				t.Logf("pending: %s records no %s in '%s' yet; the row joins the pact when it does", p.repository, r.OperationID, r.State)
				continue
			}
			r := r
			r.Call = func(ctx context.Context, base string, op contracts.Operation) error {
				answer, err := recordedAnswer(p, op)
				if err != nil {
					return err
				}
				return r.do(ctx, base, op, answer)
			}
			mine = append(mine, r)
			golden = append(golden, r.GoldenRow)
		}
		out = append(out, pact{ConsumerPact: masters.Pact(t, consumerName, nil, golden...), masters: masters, rows: mine})
	}
	return out
}

func consumerPacts(ps []pact) []contracts.ConsumerPact {
	var out []contracts.ConsumerPact
	for _, p := range ps {
		out = append(out, p.ConsumerPact)
	}
	return out
}

// TestOwnPacts runs every row against a pact mock server and writes pacts/.
func TestOwnPacts(t *testing.T) {
	for _, p := range ownPacts(t) {
		p.Run(t)
	}
}

// TestTheTableHoldsEveryJavaCase: the 61 cases of BootstrapContract, by provider, less the mint of a
// register token (qits-5482) and the removed signing-key create/export calls (qits-2406), and with
// the deployment requests (qits-5531) the name nothing holds (qits-4955) the services' homes
// (qits-5767) and the calls to nodes-control (qits-5772). A row added or dropped changes this on purpose.
func TestTheTableHoldsEveryJavaCase(t *testing.T) {
	want := map[string]int{
		"qits-projects-goservice": 4, "qits-events-service": 2, "qits-release-service": 12,
		"qits-maintenance-service": 2, "qits-deployments-goservice": 11, "qits-idp-service": 8,
		"qits-githost-goservice": 5, "qits-artifacts-goservice": 8,
		"qits-certificates-service": 1, "nodes-control-goservice": 25,
	}
	got := map[string]int{}
	total := 0
	for _, r := range rows() {
		got[r.provider.repository]++
		total++
	}
	for provider, n := range want {
		if got[provider] != n {
			t.Errorf("%s: %d rows, want %d", provider, got[provider], n)
		}
	}
	if total != 78 {
		t.Errorf("%d rows, want 78", total)
	}
}

// TestEveryCallHasAPact is the platform's guard: no net/http call site without a row naming it,
// and every provider declared under contracts.pacts in .config/qits/release.yml.
func TestEveryCallHasAPact(t *testing.T) {
	root := contracts.RepositoryRoot(".")
	if _, err := os.Stat(filepath.Join(root, contracts.ReleaseConfig)); errors.Is(err, fs.ErrNotExist) {
		// TODO(qits-4295): the orchestrator writes .config/qits/release.yml; drop this skip then.
		t.Skipf("%s is not written yet: the guard reads the pacts it declares", contracts.ReleaseConfig)
	}
	contracts.Guard(t, contracts.GuardOptions{Pacts: consumerPacts(ownPacts(t)), Excluded: map[string]string{
		"internal/ingress.Server.handle": "a reverse proxy, not an API call: the bootstrap ingress relays a" +
			" progress-page request its policy permits to this run's own UI upstream and streams back" +
			" whatever that answered, holding no credential; it reads no qits service's API, so no" +
			" row is owed for what it passes through",
		"internal/restore.ExecRunner.HasRegistryImage": "standard OCI Distribution Spec HEAD /v2/<repo>/manifests/<tag>" +
			" existence probe used during total-loss disaster recovery (qits-6000) to detect 404 images in an" +
			" empty qits-artifacts registry; not an OpenAPI JSON endpoint with a golden-master recording",
	}})
}

// The recorded request of each row, for the method guard.
func recordedRequests(t *testing.T) []contracts.Operation {
	t.Helper()
	var out []contracts.Operation
	for _, p := range providers {
		masters := contracts.MustReadGoldenMasters(t, p.fsys, p.repository)
		for _, r := range rows() {
			if r.provider.repository != p.repository || !masters.Recorded(r.State, r.OperationID) {
				continue
			}
			op, err := masters.Operation(r.State, r.OperationID)
			if err != nil {
				t.Fatal(err)
			}
			if r.Query != nil {
				op.Query = map[string][]string{}
				for k, v := range r.Query {
					op.Query[k] = []string{v}
				}
			}
			out = append(out, op)
		}
	}
	return out
}
