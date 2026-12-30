package api

import (
	"context"
	"strings"
)

// NodesAPI is nodes-control (qits-5767), the control service of the nodes network: the machines, the
// services it runs on them, and the tokens that join a machine. nodes-control-goservice's
// docs/openapi.yml is the contract.
//
// It is dialled at its alias for the whole run, with the bootstrap's own bearer:
// qits:system may use every door.
type NodesAPI struct {
	http   Requester
	base   string
	bearer Credential
}

// NewNodesAPI is nodes-control at nodesURL (…/nodes).
func NewNodesAPI(http Requester, nodesURL string, bearer Credential) *NodesAPI {
	return &NodesAPI{http: http, base: nodesURL, bearer: bearer}
}

func (n *NodesAPI) headers() (map[string]string, error) {
	return bearerHeaders("nodes-control", n.bearer)
}

func (n *NodesAPI) get(ctx context.Context, path string) (Response, error) {
	h, err := n.headers()
	if err != nil {
		return Response{}, err
	}
	return n.http.Get(ctx, n.base+path, h), nil
}

// Health is the readiness probe, with the bearer.
func (n *NodesAPI) Health(ctx context.Context) (Response, error) {
	return n.get(ctx, "/q/health/ready")
}

// Nodes is GET /nodes/api/nodes: an array of every node nodes-control holds, joined or not.
func (n *NodesAPI) Nodes(ctx context.Context) (Response, error) { return n.get(ctx, "/api/nodes") }

// CreateNode is POST /nodes/api/nodes: create a node directly in nodes-control (nodes-143).
func (n *NodesAPI) CreateNode(ctx context.Context, name string) (Response, error) {
	h, err := n.headers()
	if err != nil {
		return Response{}, err
	}
	return n.http.PostJSON(ctx, n.base+"/api/nodes", Object("name", name), h), nil
}

// NodeMirror is GET /nodes/api/nodes/{node}/mirror: who runs the node's mirror and what it serves.
func (n *NodesAPI) NodeMirror(ctx context.Context, node string) (Response, error) {
	return n.get(ctx, "/api/nodes/"+PathEncode(node)+"/mirror")
}

// SwitchMirror is PUT /nodes/api/nodes/{node}/mirror: switch the node's mirror manager (e.g. "agent").
func (n *NodesAPI) SwitchMirror(ctx context.Context, node, manager string) (Response, error) {
	return n.put(ctx, "/api/nodes/"+PathEncode(node)+"/mirror", Object("manager", manager))
}

// Allotments is GET /nodes/api/allotments?node={node}: the memory allotments configured on node.
func (n *NodesAPI) Allotments(ctx context.Context, node string) (Response, error) {
	return n.get(ctx, "/api/allotments?node="+FormEncode(node))
}

// PutAllotment is PUT /nodes/api/nodes/{node}/allotments/{service}: set a service's memory allotment
// percentage on node.
func (n *NodesAPI) PutAllotment(ctx context.Context, node, service string, percent int) (Response, error) {
	return n.put(ctx, "/api/nodes/"+PathEncode(node)+"/allotments/"+PathEncode(service),
		Object("percent", Verbatim(itoa(percent))))
}

// Swarms is GET /nodes/api/swarms: an array of the swarms that the agents report.
func (n *NodesAPI) Swarms(ctx context.Context) (Response, error) { return n.get(ctx, "/api/swarms") }

// Services is GET /nodes/api/services: an array of the services that nodes-control runs.
func (n *NodesAPI) Services(ctx context.Context) (Response, error) {
	return n.get(ctx, "/api/services")
}

// Shares is GET /nodes/api/shares: an object with the networks that nodes share, each with the nodes that
// use it.
func (n *NodesAPI) Shares(ctx context.Context) (Response, error) { return n.get(ctx, "/api/shares") }

// PutShare is PUT /nodes/api/nodes/{node}/share: node shares a network of its swarm, so that other
// nodes and the machine itself reach the services in it. The same share again changes nothing.
func (n *NodesAPI) PutShare(ctx context.Context, node, network, subnet string, ports []string, dns string) (Response, error) {
	return n.put(ctx, "/api/nodes/"+PathEncode(node)+"/share", Object("network", network, "subnet", subnet,
		"ports", Verbatim("["+strings.Join(ports, ",")+"]"), "dns", dns))
}

// TryShare is PUT /nodes/api/nodes/{node}/shares/{sharer} with a trial: node uses the network that sharer
// shares for so many seconds, and for longer only once ConfirmShare says so.
func (n *NodesAPI) TryShare(ctx context.Context, node, sharer string, seconds int) (Response, error) {
	return n.put(ctx, sharePath(node, sharer), Object("state", "trial", "seconds", Verbatim(itoa(seconds))))
}

// ConfirmShare is the same door with on: node goes on using the network after the trial, which has
// passed.
func (n *NodesAPI) ConfirmShare(ctx context.Context, node, sharer, trial string) (Response, error) {
	return n.put(ctx, sharePath(node, sharer), Object("state", "on", "id", trial))
}

func sharePath(node, sharer string) string {
	return "/api/nodes/" + PathEncode(node) + "/shares/" + PathEncode(sharer)
}

// DeviceEntrance is GET /nodes/api/device-entrance: the node that devices connect through, null when no
// device can.
func (n *NodesAPI) DeviceEntrance(ctx context.Context) (Response, error) {
	return n.get(ctx, "/api/device-entrance")
}

// OpenDeviceEntrance is PUT /nodes/api/device-entrance: devices connect through node.
func (n *NodesAPI) OpenDeviceEntrance(ctx context.Context, node string) (Response, error) {
	return n.put(ctx, "/api/device-entrance", Object("node", node))
}

func (n *NodesAPI) put(ctx context.Context, path, body string) (Response, error) {
	h, err := n.headers()
	if err != nil {
		return Response{}, err
	}
	return n.http.PutJSON(ctx, n.base+path, body, h), nil
}

// WithdrawService is DELETE /nodes/api/services/{id}: 202 while it is being removed, 204 when it is
// gone.
func (n *NodesAPI) WithdrawService(ctx context.Context, id string) (Response, error) {
	h, err := n.headers()
	if err != nil {
		return Response{}, err
	}
	return n.http.Delete(ctx, n.base+"/api/services/"+PathEncode(id), h), nil
}

// CreateJoinToken is POST /nodes/api/join-tokens: a one-time token that joins one machine as the node
// of target.
//
// NEVER Describe A SUCCESSFUL ANSWER: its body carries the token, and the line with it.
func (n *NodesAPI) CreateJoinToken(ctx context.Context, target string, ttlMinutes int) (Response, error) {
	h, err := n.headers()
	if err != nil {
		return Response{}, err
	}
	return n.http.PostJSON(ctx, n.base+"/api/join-tokens",
		Object("target", target, "outside", Verbatim("false"), "ttlMinutes", Verbatim(itoa(ttlMinutes))), h), nil
}
