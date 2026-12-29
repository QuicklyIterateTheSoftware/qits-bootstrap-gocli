package api

import (
	"context"
)

// NodesAPI is nodes-control (qits-5767), the control service of the nodes network: the machines, the
// services it runs on them, and the tokens that join a machine. nodes-control-goservice's
// docs/openapi.yml is the contract.
//
// Like SystemAPI it is dialled at its alias for the whole run, with the bootstrap's own bearer:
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

// Nodes is GET /nodes/api/nodes: an array, a node per target of qits-system, joined or not. A node's
// id is its target's id.
func (n *NodesAPI) Nodes(ctx context.Context) (Response, error) { return n.get(ctx, "/api/nodes") }

// Swarms is GET /nodes/api/swarms: an array of the swarms that the agents report.
func (n *NodesAPI) Swarms(ctx context.Context) (Response, error) { return n.get(ctx, "/api/swarms") }

// Services is GET /nodes/api/services: an array of the services that nodes-control runs.
func (n *NodesAPI) Services(ctx context.Context) (Response, error) {
	return n.get(ctx, "/api/services")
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
