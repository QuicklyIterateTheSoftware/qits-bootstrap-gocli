package platform

import (
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// The seed file is a STACK file, and the four things swarm does not take are what this asserts
// (StackFileTest). Every one of them was measured against this host's docker rather than assumed:
// a root name: key and a group_add: key each REFUSE the whole file, container_name is accepted and
// ignored, and a publish with an ip in it is accepted with its address dropped.

// c1KeysOnly is the file with its comments taken out — what docker actually reads. The comments
// name every key this file must not carry, so a test that asserts an absence has to ask the keys.
func c1KeysOnly(stack string) string {
	var keys strings.Builder
	for _, line := range c1Settings(stack) {
		keys.WriteString(line + "\n")
	}
	return keys.String()
}

func c1Alias(app string) string { return model.WireAlias(app, c1Env) }

func c1CountLines(stack string, match func(string) bool) int {
	count := 0
	for _, line := range c1Lines(stack) {
		if match(line) {
			count++
		}
	}
	return count
}

// The stack name is the deploy command's argument, and the key is refused outright.
func TestStackFileThereIsNoProjectNameKey(t *testing.T) {
	if n := c1CountLines(c1Compose(t), func(line string) bool { return strings.HasPrefix(line, "name:") }); n != 0 {
		t.Errorf("%d root name: keys", n)
	}
}

// A stack ignores it and names the container <stack>_<service>.<slot>.<taskid>, so a name left
// here would read as an address that nothing answers to.
func TestStackFileNoServiceIsNamedByContainerName(t *testing.T) {
	c1NotContains(t, "keys", c1KeysOnly(c1Compose(t)), "container_name")
}

// Not merely unsupported: the loader refuses the file, so it cannot be left in to be ignored.
func TestStackFileNoServiceCarriesGroupAdd(t *testing.T) {
	c1NotContains(t, "keys", c1KeysOnly(c1Compose(t)), "group_add")
}

// The socket group is delivered as the PRIMARY group instead, and 1001 is the images' own user —
// naming a group means naming the user too.
//
// Two holders since qits-4264: the deployer and qits-system (the container orchestrator was the
// third until it retired). qits-system always held the socket in steady state (its deployments.yml
// binds it, see qits-system-plan.md decision 1); what changed is that it is a seed service now,
// because every CI run is a lease on one of its targets, so its seed block carries the same grant.
func TestStackFileTheSocketHoldersGetTheirGroupThroughUser(t *testing.T) {
	stack := c1Compose(t)
	c1Contains(t, "deployments", c1ServiceBlock(t, stack, c1Alias(model.Deployments)), "user: \"1001:988\"")
	c1Contains(t, "system", c1ServiceBlock(t, stack, c1Alias("system")), "user: \"1001:988\"")
	// And nobody else: a group this platform grants is a deliberate act, one service at a time.
	if n := c1CountLines(stack, func(line string) bool { return strings.Contains(line, "user: \"1001:") }); n != 2 {
		t.Errorf("%d user grants, want 2", n)
	}
}

// restart: is a compose word swarm ignores; the policy lives under deploy.
func TestStackFileEveryServiceRestartsThroughItsDeployBlock(t *testing.T) {
	stack := c1Compose(t)
	c1NotContains(t, "keys", c1KeysOnly(stack), "restart: unless-stopped")
	for _, app := range model.SeedStack {
		// model.SeedDeployOnly has no block in this file at all (qits-certificates,
		// qits-network-access): nothing hand-starts them, so there is no deploy block of their own
		// to check.
		if model.SeedDeployOnly[app] {
			continue
		}
		c1Contains(t, "the deploy block of "+app, c1ServiceBlock(t, stack, c1Alias(app)),
			"    deploy:", "      replicas: 1", "      restart_policy:", "        condition: any")
	}
}

// No update_config anywhere: swarm's default order is stop-first, which is the only one these
// services can take — each holds a volume or a host port a second task would collide on.
func TestStackFileNoServiceAsksForAnUpdateOrder(t *testing.T) {
	c1NotContains(t, "keys", c1KeysOnly(c1Compose(t)), "update_config")
}

// External, because the bootstrap creates both networks before any of this: qits-net as an
// attachable overlay, and qits-private as the deployer's encrypted one (qits-2811), which a stack
// would make with none of the deployer's flags.
func TestStackFileTheNetworksAreExternalAndDeclaredOnce(t *testing.T) {
	stack := c1Compose(t)
	c1Contains(t, "stack", stack, "  qits-net:\n", "    name: qits-net\n", "    external: true\n",
		"  qits-private:\n", "    name: qits-private\n")
	// Declared once each. The one other external object is the SEED qits-certificates' DNS-01
	// token, a swarm secret this run creates before the stack is deployed (the deployed one has
	// none: it calls through qits-egress).
	for line, want := range map[string]int{"  qits-net:": 1, "  qits-private:": 1, "    external: true": 3} {
		if n := c1CountLines(stack, func(l string) bool { return l == line }); n != want {
			t.Errorf("%q appears %d times, want %d", line, n, want)
		}
	}
	c1Contains(t, "stack", stack, "secrets:\n  qits-dns-hetzner-token-missing:\n    external: true")
	// The seed qits-certificates alone talks to Hetzner directly (qits-3273); the deployed one's
	// default is the egress gateway.
	c1Contains(t, "certificates", c1ServiceBlock(t, stack, c1Alias(model.Certificates)),
		"QITS_CERTIFICATES_ACME_HETZNER_API_URL: https://api.hetzner.cloud/v1/")
}

// The one host port that is nobody's now. Every consumer dials the alias on 5432, this CLI
// included, and a swarm publish could not have kept the loopback bind in any case.
func TestStackFilePostgresPublishesNothing(t *testing.T) {
	c1NotContains(t, "postgres", c1ServiceBlock(t, c1Compose(t), c1Alias(model.PrivatePostgres)), "ports:", "5433")
}

// The one host door the seed stack opens: the registry's 443 (qits-3273). Host mode: the task
// holds the port, so it is free the moment the registry's seed deploy removes this twin. No plain
// HTTP port: the edge that published one is retired, and the bootstrap ingress keeps 80 for the
// progress page.
func TestStackFileOnlyTheRegistryPublishesAndOnly443(t *testing.T) {
	stack := c1Compose(t)
	c1Contains(t, "artifacts", c1ServiceBlock(t, stack, c1Alias(model.Artifacts)),
		"      - target: 443\n        published: 443\n        protocol: tcp\n        mode: host")
	for _, app := range []string{model.Githost, model.Certificates, "idp"} {
		c1NotContains(t, "the ports of "+app, c1ServiceBlock(t, stack, c1Alias(app)), "ports:")
	}
	c1NotContains(t, "keys", c1KeysOnly(stack), "published: 8080", "published: 80\n")
}

// No publish can say 127.0.0.1 any more: neither publish mode has an ip field.
func TestStackFileNothingClaimsToBindLoopback(t *testing.T) {
	c1NotContains(t, "keys", c1KeysOnly(c1Compose(t)), "127.0.0.1")
}

// --- the subset a rerun deploys ---

// docker stack deploy takes a file and no service list, so what a rerun starts is decided by
// leaving services OUT of the file — and what is left out is what the deployer already manages.
func TestStackFileOnlyKeepsTheNamedServicesAndTheFileTheyNeed(t *testing.T) {
	subset := ComposeTemplateOnly(c1Compose(t),
		[]string{c1Env + "-qits-idp-goservice", c1Alias("system"), c1Alias(model.PrivatePostgres)})

	c1Contains(t, "subset", subset, "  "+c1Env+"-qits-idp-goservice:\n", "  "+c1Alias("system")+":\n",
		"  "+c1Alias(model.PrivatePostgres)+":\n")
	c1NotContains(t, "subset", subset, "  "+c1Alias("deployments")+":\n",
		"  "+c1Alias(model.Workspaces)+":\n", "qits/deployments:latest")
	// The file the kept services need is still whole: the header, the network and the volumes.
	c1Contains(t, "subset", subset, "networks:", "    external: true", "    name: qits-net\n",
		"    name: qits-private\n", "  qits-oci-postgresql-private-data:", "A STACK FILE")
}

// A service's comment paragraph is read with the service, so it travels with it.
func TestStackFileAKeptServiceKeepsTheCommentAboveIt(t *testing.T) {
	subset := ComposeTemplateOnly(c1Compose(t), []string{c1Alias("system")})
	c1Contains(t, "subset", subset, "THE TARGETS' OWNER")
	c1NotContains(t, "subset", subset, "THE BUS, and last in this file")
}

// Everything named, a bootstrap from nothing, is the file itself and not a copy of it.
func TestStackFileKeepingEveryServiceChangesNothingThatMatters(t *testing.T) {
	stack := c1Compose(t)
	// SeedStack: the private postgres (qits-3210) is a stack service with no Core entry.
	var all []string
	for _, app := range model.SeedStack {
		all = append(all, c1Alias(app))
	}
	trim := func(s string) string { return strings.TrimRight(s, " \t\n\r") }
	if trim(ComposeTemplateOnly(stack, all)) != trim(stack) {
		t.Error("keeping every service changed the file")
	}
}
