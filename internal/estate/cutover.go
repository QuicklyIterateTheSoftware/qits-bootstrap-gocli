package estate

import "qits.wohlben.eu/qits-bootstrap-gocli/internal/model"

// CutoverRules are the deploy-order constraints no declaration carries (qits-3): the cutover
// reasons the hand-kept deploy list used to give in prose, as pairs in MODEL names. BootOrder
// sorts the deploys over these plus the RUNTIME edges the declarations derive, and nothing else.
//
// A rule says only "before", never "immediately before". Every adjacency the javadoc claims —
// the edge second to last, the byte plane's three side by side — is dropped on purpose: a
// topological sort guarantees order, and an adjacency that matters would be a constraint on what
// may sit between, which nothing here says. "Observability first" is dropped too: quieting OTLP
// warnings early is a preference, not a cutover hazard.
//
// A rule a RUNTIME edge already implies is deleted, not kept as documentation (the cutover rules
// test): the declaration is the authority, and a duplicate would outlive it.
//
// EveryOther expands at evaluation time, against the deploy set. A rule * -> X is every deploy
// before X — except X itself and every target of a wildcard rule listed ABOVE it, which goes
// later still. So * -> deployments then * -> edge reads "the deployer last, the edge last of the
// rest".
//
// The reasons in full, which the rules below quote:
//
//   - The idp before everything that mints against it — every later application's tokens are
//     minted by it, and its own cutover must not fall inside another application's deploy window.
//     That is no rule here: every deployable that needs it declares idp:client, which is a
//     RUNTIME edge.
//   - qits-deployments last: its deployment is the self-update handoff.
//   - The edge last of the rest. It is the door, so its cutover is the one deployment that takes
//     THIS PROGRAM's own door away for a beat: every remaining public request depends on it. Not
//     early — an edge deployed first would carry every later phase's traffic on a binder this run
//     has not yet watched serve anything; late, the applications it fronts are already deployed
//     and a broken edge is the only thing left to look at. And before qits-deployments, whose
//     deployment has to stay last — the edge's cutover is better performed by the seed deployer
//     that has already done every other cutover in this run than by a successor whose first act
//     it would be. The edge's own deploy wait needs no host port: its liveness is read from
//     docker ps rather than from a deployment row.
//   - The byte plane: mirror, then artifacts, then githost. Every image build and every
//     dependency resolution after the mirror goes through it, so its cutover belongs before the
//     services whose builds it feeds rather than in the middle of them. qits-githost comes after
//     qits-artifacts, because the githost's own deployment re-hosts the repository this train
//     pushes to, the same self-referential class as the deployer. It came before qits-ci too,
//     until qits-ci was retired (qits-3382, qits-4058). "artifacts" here is the registry, the Go
//     qits-artifacts-goservice since qits-3560; the Java service it replaced is bound by no rule.
//   - qits-orchestrator after every service it calls. It runs technical processes — multi-step
//     jobs that only send requests to peers — so it is a caller and nothing calls it. Its first
//     process is the unified deletion run, which drives qits-artifacts and the deployer (and drove
//     qits-ci until it retired); its host-cleanup steps ask every target through qits-system
//     (qits-4263). Not a startup dependency: it holds a scheduler, so a cutover that lands while a
//     peer is mid-cutover is a run whose steps fail against a service that is being replaced.
//   - qits-maintenance after the five it reads — the catalog from qits-projects, the manifests
//     from qits-githost, the versions from qits-artifacts and qits-mirror (it asked qits-ci to
//     apply a bump until qits-ci retired) — for the orchestrator's reason: it holds a scheduler
//     too. It is not in the seed: nothing calls it, so nothing waits on it.
//   - qits-system last of the platform's applications. It calls no peer at all — its panels read
//     the host's docker daemon — so nothing constrains it from above; it goes after orchestrator
//     and maintenance because its own cutover DROPS every open terminal, and put earlier the
//     successor would take the sessions of an operator watching the rest of the train go by.
//   - qits-configuration was fourth, and is gone (qits-765, qits-1396): the deployer reads its
//     own settings store, which deployment-settings fills before the first deployment, so no
//     position is load-bearing for configuration any more.
//   - qits-oci-postgresql-private is no deploy at all — see SeedHeldResources.

// Rule is one constraint.
type Rule struct {
	// Before is the model name that deploys first, or EveryOther.
	Before string
	// After is the model name that deploys after it.
	After string
	// Reason is why, quoted from the reasons above.
	Reason string
}

// EveryOther is the Before of a rule that puts every other deploy before After.
const EveryOther = "*"

// Rules is the rules, wildcards first in the order their targets go LAST to first.
var Rules = []Rule{
	{EveryOther, model.Deployments,
		"qits-deployments at the very end — its deployment is the self-update handoff."},
	{model.Artifacts, model.Githost,
		"The byte plane's three sit together, and their order inside it is forced." +
			" qits-githost comes after qits-artifacts"},
	orchestratorRule(model.Artifacts),
	maintenanceRule(model.Projects),
	maintenanceRule(model.Artifacts),
	maintenanceRule(model.Githost),
	systemRule(model.Orchestrator),
	systemRule(model.Maintenance),
}

func orchestratorRule(before string) Rule {
	return Rule{before, model.Orchestrator,
		"Its first process is the platform's unified deletion run, which drives" +
			" qits-artifacts and the deployer, and each of" +
			" those is above it here. [...] it holds a scheduler, so a cutover" +
			" that lands while a peer is mid-cutover is a run whose steps fail against" +
			" a service that is being replaced."}
}

func maintenanceRule(before string) Rule {
	return Rule{before, model.Maintenance,
		"It reads the catalog from qits-projects, the manifests from qits-githost, the" +
			" versions from qits-artifacts and qits-platform-mirror — four callees," +
			" every one of them above it here."}
}

func systemRule(before string) Rule {
	return Rule{before, "system",
		"It is last of the platform-tier applications because its own cutover DROPS every" +
			" open terminal: put earlier, the successor would take the sessions of an" +
			" operator watching the rest of the train go by."}
}

// ExpandRules is rules with every wildcard expanded into concrete pairs over deploys, which is
// iterated in the order given.
func ExpandRules(rules []Rule, deploys []string) []Rule {
	var concrete []Rule
	laterTargets := map[string]bool{}
	for _, rule := range rules {
		if rule.Before != EveryOther {
			concrete = append(concrete, rule)
			continue
		}
		for _, deploy := range deploys {
			if deploy != rule.After && !laterTargets[deploy] {
				concrete = append(concrete, Rule{deploy, rule.After, rule.Reason})
			}
		}
		laterTargets[rule.After] = true
	}
	return concrete
}
