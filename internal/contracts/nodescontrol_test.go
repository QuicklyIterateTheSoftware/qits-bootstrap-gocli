package contracts_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/pact-foundation/pact-go/v2/matchers"
	"qits.wohlben.eu/qits-integrations-golib/contracts"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/phases"
)

func nodesAPI(base string, b api.Credential) *api.NodesAPI {
	return api.NewNodesAPI(api.NewHTTP(), base+"/nodes", b)
}

// nodesControlRows are the calls to nodes-control (qits-5767, qits-5772), from the copy of its golden masters. Its
// states are asked by an admin; the bootstrap comes with qits:system, which passes the same routes.
//
// NOT HELD BY A ROW, because nodes-control records neither: the confirmation of a passed trial with the trial's
// id (the recorded one has no id, and the state does not say it, so the id's row is its refusal), and the text
// with which it says why it switched the entrance for devices off (phases.entranceLostWith).
func nodesControlRows() []row {
	const admin = ", asked by an admin"
	var out []row
	add := func(trigger contracts.Trigger, state, operation string, consumes []string, do func(ctx context.Context, n *api.NodesAPI,
		op contracts.Operation, recorded api.Node) error) *contracts.GoldenRow {
		out = append(out, row{provider: nodesControl, GoldenRow: contracts.GoldenRow{
			Trigger: trigger, State: state, OperationID: operation, Consumes: consumes, RequestHeaders: caller, Client: viaHTTP,
		}, do: func(ctx context.Context, base string, op contracts.Operation, recorded api.Node) error {
			token := strings.TrimPrefix(op.Params["authorization"], "Bearer ")
			return do(ctx, nodesAPI(base, api.FixedCredential(token)), op, recorded)
		}})
		return &out[len(out)-1].GoldenRow
	}
	// body is what the bootstrap sends where that is not the provider's example. {param} is the state's.
	body := func(r *contracts.GoldenRow, params map[string]string, fields map[string]any) {
		for field, param := range params {
			masters, err := contracts.ReadGoldenMasters(nodesControl.fsys, nodesControl.repository)
			if err != nil {
				panic(err)
			}
			op, err := masters.Operation(r.State, r.OperationID)
			if err != nil {
				panic(err)
			}
			fields[field] = matchers.FromProviderState(op.Expression("{"+param+"}"), op.Params[param])
		}
		raw, err := json.Marshal(fields)
		if err != nil {
			panic(err)
		}
		r.Body, r.BodyType = raw, "application/json"
	}
	refused := func(a api.Response, err error, code string) error {
		if err := status(a, err, 409); err != nil {
			return err
		}
		return want(api.Text(api.Parse(a.Body), "code") == code, "refused with %s", a.Body)
	}
	refusal := func(r *contracts.GoldenRow) { r.Consumes, r.Exact = []string{"$.code"}, []string{"$.code"} }

	r := add(phase("node-localhost"), "nodes"+admin, "listNodes", []string{"$[*].id", "$[*].target"},
		func(ctx context.Context, n *api.NodesAPI, _ contracts.Operation, recorded api.Node) error {
			a, err := n.Nodes(ctx)
			if err := status(a, err, 200); err != nil {
				return err
			}
			return want(api.Text(api.Parse(a.Body).At(0), "id") == api.Text(recorded.At(0), "id") &&
				phases.NodeClaim(a) != "", "the nodes read %s", a.Body)
		})
	r.AnyLength = []string{"$"}

	r = add(phase("node-agent"), "a healthy service in a swarm that is away"+admin, "listSwarms",
		[]string{"$[*].id", "$[*].actingManager.id", "$[*].actingManager.target", "$[*].away", "$[*].nodes[*].node.id"},
		func(ctx context.Context, n *api.NodesAPI, _ contracts.Operation, _ api.Node) error {
			a, err := n.Swarms(ctx)
			if err := status(a, err, 200); err != nil {
				return err
			}
			swarm := api.Parse(a.Body).At(0)
			return want(api.Text(swarm, "id") != "" && api.Text(swarm.Path("actingManager"), "id") != "" &&
				swarm.Path("away").AsBool(false) && api.Text(swarm.Path("nodes").At(0).Path("node"), "id") != "", "the swarms read %s", a.Body)
		})
	r.AnyLength = []string{"$", "$[*].nodes"}

	r = add(phase("node-agent"), "a healthy service in a swarm that is away"+admin, "listServices",
		[]string{"$[*].id", "$[*].swarm", "$[*].name", "$[*].wanted", "$[*].state", "$[*].problem"},
		func(ctx context.Context, n *api.NodesAPI, _ contracts.Operation, _ api.Node) error {
			a, err := n.Services(ctx)
			if err := status(a, err, 200); err != nil {
				return err
			}
			service := api.Parse(a.Body).At(0)
			return want(api.Text(service, "id") != "" && api.Text(service, "swarm") != "" && api.Text(service, "name") != "" &&
				api.Text(service, "wanted") == "running" && api.Text(service, "state") != "", "the services read %s", a.Body)
		})
	r.AnyLength = []string{"$"}

	add(phase("node-agent"), "a healthy service in a swarm that is away"+admin, "removeService", nil,
		func(ctx context.Context, n *api.NodesAPI, op contracts.Operation, _ api.Node) error {
			a, err := n.WithdrawService(ctx, op.Params["service"])
			return status(a, err, 202)
		})

	r = add(phase("node-agent, node-agent-home"), "a target that has not joined"+admin, "createJoinToken", []string{"$.token"},
		func(ctx context.Context, n *api.NodesAPI, op contracts.Operation, _ api.Node) error {
			a, err := n.CreateJoinToken(ctx, op.Params["node"], 15)
			if err != nil {
				return err
			}
			return want(a.Status == 201 && api.Text(api.Parse(a.Body), "token") != "", "answered %d without a token", a.Status)
		})
	body(r, map[string]string{"target": "node"}, map[string]any{"outside": false, "ttlMinutes": 15})

	share := func(ctx context.Context, n *api.NodesAPI, op contracts.Operation) (api.Response, error) {
		return n.PutShare(ctx, op.Params["node"], "qits-private", "10.231.0.0/20", []string{"443"}, "dev-dns:5300")
	}
	add(phase("network-share"), "a network that can be shared, asked by an admin about its node", "putShare", nil,
		func(ctx context.Context, n *api.NodesAPI, op contracts.Operation, _ api.Node) error {
			a, err := share(ctx, n, op)
			return status(a, err, 200)
		})
	refusal(add(phase("network-share (not reported yet)"), "a node without the network to share, asked by an admin about its node", "putShare", nil,
		func(ctx context.Context, n *api.NodesAPI, op contracts.Operation, _ api.Node) error {
			a, err := share(ctx, n, op)
			return refused(a, err, "no-such-network")
		}))
	refusal(add(phase("network-share (no manager yet)"), "a shared network, and a node that has not joined"+admin, "putShare", nil,
		func(ctx context.Context, n *api.NodesAPI, op contracts.Operation, _ api.Node) error {
			a, err := share(ctx, n, op)
			return refused(a, err, "no-manager")
		}))

	r = add(phase("network-share, network-use"), "a shared network whose trial has passed"+admin, "listShares",
		[]string{"$.shares[*].node.id", "$.shares[*].network", "$.shares[*].subnet", "$.shares[*].ports", "$.shares[*].dns",
			"$.shares[*].state", "$.shares[*].check", "$.shares[*].problem", "$.shares[*].uses[*].node.id",
			"$.shares[*].uses[*].setting", "$.shares[*].uses[*].trial", "$.shares[*].uses[*].state", "$.shares[*].uses[*].problem"},
		func(ctx context.Context, n *api.NodesAPI, _ contracts.Operation, _ api.Node) error {
			a, err := n.Shares(ctx)
			if err := status(a, err, 200); err != nil {
				return err
			}
			share := api.Parse(a.Body).Path("shares").At(0)
			use := share.Path("uses").At(0)
			for _, field := range []string{"network", "subnet", "dns", "check"} {
				if api.Text(share, field) == "" {
					return fmt.Errorf("no %s in %s", field, a.Body)
				}
			}
			return want(api.Text(share.Path("node"), "id") != "" && share.Path("ports").At(0).IsInt() && api.Text(share, "state") == "working" &&
				api.Text(use.Path("node"), "id") != "" && api.Text(use, "setting") == "trial" && api.Text(use, "state") == "passed" &&
				api.Text(use, "trial") != "", "the shares read %s", a.Body)
		})
	r.AnyLength = []string{"$.shares", "$.shares[*].ports", "$.shares[*].uses"}
	r.Exact = nil

	try := func(ctx context.Context, n *api.NodesAPI, op contracts.Operation) (api.Response, error) {
		return n.TryShare(ctx, op.Params["node"], op.Params["other"], 600)
	}
	add(phase("network-use, the trial"), "a shared network that nobody uses"+admin, "putShareUse", nil,
		func(ctx context.Context, n *api.NodesAPI, op contracts.Operation, _ api.Node) error {
			a, err := try(ctx, n, op)
			return status(a, err, 200)
		})
	refusal(add(phase("network-use, the trial (it is on)"), "a shared network that a node uses"+admin, "putShareUse", nil,
		func(ctx context.Context, n *api.NodesAPI, op contracts.Operation, _ api.Node) error {
			a, err := try(ctx, n, op)
			return refused(a, err, "already-on")
		}))
	refusal(add(phase("network-use, the trial (not joined yet)"), "a shared network, and a node that has not joined"+admin, "putShareUse", nil,
		func(ctx context.Context, n *api.NodesAPI, op contracts.Operation, _ api.Node) error {
			a, err := try(ctx, n, op)
			return refused(a, err, "not-joined")
		}))
	const trial = "00000000-0000-4000-8000-0000000000aa"
	r = add(phase("network-use, for good (the trial is over)"), "a shared network whose trial has expired"+admin, "putShareUse", nil,
		func(ctx context.Context, n *api.NodesAPI, op contracts.Operation, _ api.Node) error {
			a, err := n.ConfirmShare(ctx, op.Params["node"], op.Params["other"], trial)
			return refused(a, err, "no-passed-trial")
		})
	refusal(r)
	body(r, nil, map[string]any{"state": "on", "id": trial})

	add(phase("device-entrance"), "an entrance for devices"+admin, "getDeviceEntrance", []string{"$.node.id", "$.node.target", "$.endpoint", "$.problem"},
		func(ctx context.Context, n *api.NodesAPI, _ contracts.Operation, _ api.Node) error {
			a, err := n.DeviceEntrance(ctx)
			if err := status(a, err, 200); err != nil {
				return err
			}
			entrance := api.Parse(a.Body)
			return want(api.Text(entrance.Path("node"), "id") != "" && api.Text(entrance, "endpoint") != "" &&
				api.Text(entrance, "problem") == "", "the entrance reads %s", a.Body)
		})
	add(phase("device-entrance (it is off)"), "devices, asked by an agent of the platform", "getDeviceEntrance", []string{"$.node", "$.problem"},
		func(ctx context.Context, n *api.NodesAPI, _ contracts.Operation, _ api.Node) error {
			a, err := n.DeviceEntrance(ctx)
			if err := status(a, err, 200); err != nil {
				return err
			}
			entrance := api.Parse(a.Body)
			return want(api.Text(entrance.Path("node"), "id") == "" && api.Text(entrance, "problem") == "", "the entrance reads %s", a.Body)
		})
	open := func(ctx context.Context, n *api.NodesAPI, op contracts.Operation) (api.Response, error) {
		return n.OpenDeviceEntrance(ctx, op.Params["node"])
	}
	add(phase("device-entrance"), "a node that can be the entrance for devices"+admin, "putDeviceEntrance", nil,
		func(ctx context.Context, n *api.NodesAPI, op contracts.Operation, _ api.Node) error {
			a, err := open(ctx, n, op)
			return status(a, err, 200)
		})
	refusal(add(phase("device-entrance (no address reported yet)"), "nodes"+admin, "putDeviceEntrance", nil,
		func(ctx context.Context, n *api.NodesAPI, op contracts.Operation, _ api.Node) error {
			a, err := open(ctx, n, op)
			return refused(a, err, "no-public-address")
		}))
	refusal(add(phase("device-entrance (not joined yet)"), "a target that has not joined"+admin, "putDeviceEntrance", nil,
		func(ctx context.Context, n *api.NodesAPI, op contracts.Operation, _ api.Node) error {
			a, err := open(ctx, n, op)
			return refused(a, err, "not-joined")
		}))
	refusal(add(phase("device-entrance (no shared DNS yet)"), "a network that can be shared, asked by an admin about its node", "putDeviceEntrance", nil,
		func(ctx context.Context, n *api.NodesAPI, op contracts.Operation, _ api.Node) error {
			a, err := open(ctx, n, op)
			return refused(a, err, "no-shared-dns")
		}))
	refusal(add(phase("device-entrance (at another node)"), "an entrance for devices"+admin, "putDeviceEntrance", nil,
		func(ctx context.Context, n *api.NodesAPI, op contracts.Operation, _ api.Node) error {
			a, err := n.OpenDeviceEntrance(ctx, op.Params["other"])
			return refused(a, err, "entrance-elsewhere")
		}))

	// Direct node creation, agent mirror, and memory allotments (qits-5922).
	add(phase("node-localhost"), "nodes without the one that is to be created"+admin, "createNode",
		[]string{"$.id", "$.target"},
		func(ctx context.Context, n *api.NodesAPI, op contracts.Operation, _ api.Node) error {
			a, err := n.CreateNode(ctx, op.Params["node"])
			if err := status(a, err, 201); err != nil {
				return err
			}
			node := api.Parse(a.Body)
			return want(api.Text(node, "id") != "" && api.Text(node, "target") != "", "created %s", a.Body)
		})
	add(phase("node-mirror"), "a node whose mirror its agent has"+admin, "getNodeMirror",
		[]string{"$.manager", "$.reported.manager", "$.reported.state",
			"$.reported.serves.git", "$.reported.serves.packages", "$.reported.serves.images"},
		func(ctx context.Context, n *api.NodesAPI, op contracts.Operation, _ api.Node) error {
			a, err := n.NodeMirror(ctx, op.Params["node"])
			if err := status(a, err, 200); err != nil {
				return err
			}
			_, ready := phases.NodeMirrorReady(a)
			return want(ready, "mirror not ready: %s", a.Body)
		})
	add(phase("node-mirror"), "a node whose mirror the runner of qits-system has"+admin, "putNodeMirror", nil,
		func(ctx context.Context, n *api.NodesAPI, op contracts.Operation, _ api.Node) error {
			a, err := n.SwitchMirror(ctx, op.Params["node"], "agent")
			return status(a, err, 200)
		})
	r = add(phase("node-allotments"), "a node with allotments"+admin, "listAllotments",
		[]string{"$[*].service", "$[*].percent"},
		func(ctx context.Context, n *api.NodesAPI, op contracts.Operation, _ api.Node) error {
			a, err := n.Allotments(ctx, op.Params["node"])
			if err := status(a, err, 200); err != nil {
				return err
			}
			return want(api.Text(api.Parse(a.Body).At(0), "service") != "", "allotments %s", a.Body)
		})
	r.AnyLength = []string{"$"}
	add(phase("node-allotments"), "a node with allotments"+admin, "putAllotment", nil,
		func(ctx context.Context, n *api.NodesAPI, op contracts.Operation, _ api.Node) error {
			a, err := n.PutAllotment(ctx, op.Params["node"], "dev-qits-release", 45)
			return status(a, err, 200)
		})
	return slices.Clip(out)
}
