package api

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// PdAPI is qits-deployments: the environments it owns and the deployment rows it records. One
// component now — the merge-back of qits-cd and qits-serviceregistry — so an environment write is a
// row here rather than a proxied call to a second service.
//
// Every route sits under /deployments/api, which is what the edge projects verbatim; the base this
// is built with carries the segment and nothing repeats it. It was /platform-deployments/api until
// the platform tier the word named was retired; the service still reroutes that spelling
// internally, with a WARN per hit, but the base below is the only place it would have to be said
// and there is no reason for it to say the old one.
type PdAPI struct {
	http Requester
	// base is asked per call: the alias, or a PUBLIC application's name once the edge proved it —
	// EdgeAddresses.
	base Supplier
	// bearer is the bootstrap's own machine token, minted against the platform-wide audience.
	// Owner ruling 2026-10-18: every call here presents it alone — no forwarded identity pair, and
	// no pair as a fallback when there is none to present.
	bearer Credential
}

// NewPdAPI: deploymentsURL is where to dial, asked per call — see EdgeAddresses.Route.
func NewPdAPI(http Requester, deploymentsURL Supplier, bearer Credential) *PdAPI {
	return &PdAPI{http: http, base: deploymentsURL, bearer: bearer}
}

func (p *PdAPI) headers() (map[string]string, error) {
	return bearerHeaders("qits-deployments", p.bearer)
}

// Health is the readiness probe, with the bearer.
func (p *PdAPI) Health(ctx context.Context) (Response, error) {
	h, err := p.headers()
	if err != nil {
		return Response{}, err
	}
	return p.http.Get(ctx, p.base()+"/q/health/ready", h), nil
}

// Ready is Health answering 2xx.
func (p *PdAPI) Ready(ctx context.Context) (bool, error) {
	r, err := p.Health(ctx)
	return r.OK(), err
}

// HasEnvironment tells whether there is an environment with this name. The name is all a caller
// needs: the deployer takes it wherever it takes an environment's id (from 2026.1222.185525 on).
func (p *PdAPI) HasEnvironment(ctx context.Context, name string) (bool, error) {
	all, err := p.environments(ctx)
	for _, e := range all {
		if Text(e, "name") == name {
			return true, err
		}
	}
	return false, err
}

// PlatformEnvironment is the environment the platform plane deploys from, if one is designated.
// Exactly one row carries the flag — the deployer holds that, by moving it rather than setting it.
//
// The bootstrap asks so it can REFUSE rather than rename. A platform whose environment is called
// something else is not this one under a new name: every running container holds <old>-qits-*
// aliases and the recorded idp secrets are keyed by the old name, so a rename would leave the
// platform answering to two at once.
func (p *PdAPI) PlatformEnvironment(ctx context.Context) (Node, bool, error) {
	all, err := p.environments(ctx)
	for _, e := range all {
		if e.Path("platform").AsBool(false) {
			return e, true, err
		}
	}
	return Missing, false, err
}

// environments is every environment, and an error when the deployer does not list them, or lists
// one without a name: read as "there is none", either would have the caller create one.
func (p *PdAPI) environments(ctx context.Context) ([]Node, error) {
	h, err := p.headers()
	if err != nil {
		return nil, err
	}
	environments, err := listed(p.http.Get(ctx, p.base()+"/api/environments", h), "environments")
	if err != nil {
		return nil, err
	}
	for _, row := range environments {
		if strings.TrimSpace(Text(row, "name")) == "" {
			return nil, &Unread{"the deployer listed an environment without a name"}
		}
	}
	return environments, nil
}

// Unread is the deployer not answering a listing it was asked for — the Java's
// IllegalStateException from PdApi.listed. A caller that can wait or warn tells it apart from any
// other failure with errors.As.
type Unread struct{ Message string }

func (u *Unread) Error() string { return u.Message }

// listed is the rows of a listing's answer; an answer that holds no such list is an error, not
// "none".
func listed(response Response, field string) ([]Node, error) {
	rows := Parse(response.Body).Path(field)
	if !response.OK() || !rows.IsArray() {
		return nil, &Unread{fmt.Sprintf("the deployer did not list its %s: %s", field, response.Describe())}
	}
	return rows.Elements(), nil
}

// CreateEnvironment creates the standing environment, as THE PLATFORM ENVIRONMENT. That flag is
// the whole of what makes it deploy anything: the deployer's entry tier is the one row carrying
// it, and an environment created without it is a row nothing is ever deployed into.
//
// IT CARRIES NO BRANCH, AND ONE MUST NEVER BE SENT AGAIN. The column is gone — pd_environment lost
// it, and the create and update requests lost the field with it — because a deployment is entered
// by a SoftwareRelease rather than matched against a ref. An older sender's branch is ignored by
// the deserializer rather than refused, which is exactly why sending one would be invisible: the
// boot would look green and the value would mean nothing.
func (p *PdAPI) CreateEnvironment(ctx context.Context, name, network string) (Response, error) {
	h, err := p.headers()
	if err != nil {
		return Response{}, err
	}
	return p.http.PostJSON(ctx, p.base()+"/api/environments",
		Object("name", name, "network", network, "platform", Verbatim("true")), h), nil
}

// PatchEnvironment is RECONCILE, NEVER RECREATE. A DELETE tears down every container of the
// environment, which here is the whole platform, the deployer included.
func (p *PdAPI) PatchEnvironment(ctx context.Context, environment, json string) (Response, error) {
	h, err := p.headers()
	if err != nil {
		return Response{}, err
	}
	return p.http.PatchJSON(ctx, p.base()+"/api/environments/"+environment, json, h), nil
}

// SoftwareReleased is POST /deployments/api/events/software-released: THE MANUAL DOOR. One
// released version of one application, entered exactly as the deployer's bus subscriber enters a
// SoftwareRelease — except that this door is not collapsed to the newest version, so naming a
// version that already has a request is a second deployment of it rather than nothing. That is
// what makes it the door for putting a SEED image live under its release tag, and again for
// replacing it with the release run's own image of the same version.
//
// projectSlug and repoName are the repository's public address: with both, the deployer reads the
// spec name-addressed at the tag. The field is called projectId and takes the slug, as a
// SoftwareRelease carries it. qits:system and a machine token — the bootstrap's own client
// holds that role. 202 whether or not anything deploys.
func (p *PdAPI) SoftwareReleased(ctx context.Context, repoID, projectSlug, repoName, application, version string) (Response, error) {
	h, err := p.headers()
	if err != nil {
		return Response{}, err
	}
	fields := []string{"repoId", repoID}
	if strings.TrimSpace(projectSlug) != "" {
		fields = append(fields, "projectId", projectSlug)
	}
	fields = append(fields, "repoName", repoName, "application", application, "version", version)
	return p.http.PostJSON(ctx, p.base()+"/api/events/software-released", Object(fields...), h), nil
}

// PutSetting is PUT /deployments/api/settings/{application}/{environment}/{key}: ONE ROW OF THE
// SETTINGS STORE, which is where every deployment takes its environment from. An upsert, so a
// rerun writes the same row again and changes nothing. qits:admin or qits:system — the
// bootstrap's own client holds the second. The answer echoes the row with a secret's value null;
// nothing here reads it.
func (p *PdAPI) PutSetting(ctx context.Context, application, environment, key, value string, secret bool) (Response, error) {
	h, err := p.headers()
	if err != nil {
		return Response{}, err
	}
	return p.http.PutJSON(ctx, p.base()+"/api/settings/"+application+"/"+environment+"/"+key,
		Object("value", value, "secret", Verbatim(strconv.FormatBool(secret))), h), nil
}

// Setting is one plain row's value, and false when there is no such row. A secret's value is never
// answered. An error when the deployer does not list the rows.
func (p *PdAPI) Setting(ctx context.Context, application, environment, key string) (string, bool, error) {
	h, err := p.headers()
	if err != nil {
		return "", false, err
	}
	response := p.http.Get(ctx, p.base()+"/api/settings?application="+application+"&environment="+environment, h)
	if !response.OK() {
		return "", false, fmt.Errorf("the deployer did not list the settings of %s: %s", application, response.Describe())
	}
	for _, row := range Parse(response.Body).Path("settings").Elements() {
		if Text(row, "key") == key {
			return Text(row, "value"), true, nil
		}
	}
	return "", false, nil
}

// DeleteSetting removes one row: the next deployment of the application starts without it.
func (p *PdAPI) DeleteSetting(ctx context.Context, application, environment, key string) (Response, error) {
	h, err := p.headers()
	if err != nil {
		return Response{}, err
	}
	return p.http.Delete(ctx, p.base()+"/api/settings/"+application+"/"+environment+"/"+key, h), nil
}

// NewestDeployment is the newest deployment row of an application in an environment, which is
// asked for by its name. An error when the deployer does not list the deployments.
func (p *PdAPI) NewestDeployment(ctx context.Context, environment, applicationName string) (Node, bool, error) {
	return p.deployment(ctx, environment, applicationName, "")
}

// ActiveDeployment is the row that is live, which an attempt that failed after it leaves ACTIVE.
// An error when the deployer does not list the deployments.
func (p *PdAPI) ActiveDeployment(ctx context.Context, environment, applicationName string) (Node, bool, error) {
	return p.deployment(ctx, environment, applicationName, "ACTIVE")
}

// deployment is the newest row in status, or in any when that is "". The listing is newest first.
func (p *PdAPI) deployment(ctx context.Context, environment, applicationName, status string) (Node, bool, error) {
	h, err := p.headers()
	if err != nil {
		return Missing, false, err
	}
	deployments, err := listed(p.http.Get(ctx, p.base()+"/api/deployments?environmentId="+environment, h), "deployments")
	if err != nil {
		return Missing, false, err
	}
	for _, d := range deployments {
		if Text(d, "applicationName") == applicationName && (status == "" || Text(d, "status") == status) {
			return d, true, nil
		}
	}
	return Missing, false, nil
}

// NewestRequest is the newest deployment request of a version of an application: what a hand-over
// at the manual door became. A refused version has this and no deployment row. repoID is the one the
// version was handed over with. An error when the deployer does not list the requests.
func (p *PdAPI) NewestRequest(ctx context.Context, repoID, applicationName, version string) (Node, bool, error) {
	h, err := p.headers()
	if err != nil {
		return Missing, false, err
	}
	// Newest first, and without the requests of the release's variants.
	requests, err := listed(p.http.Get(ctx, p.base()+"/api/deployment-requests?repoId="+repoID+
		"&version="+version, h), "deploymentRequests")
	if err != nil {
		return Missing, false, err
	}
	for _, r := range requests {
		if Text(r, "applicationName") == applicationName {
			return r, true, nil
		}
	}
	return Missing, false, nil
}

// HomeNodes is the home of a service that nodes-control runs, in ServiceHomes and MoveHome.
const HomeNodes = "nodes"

// ServiceHomes is GET /deployments/api/service-homes (qits-5767): who runs each service, "docker" or
// "nodes", or one of the states between them, and as problem why the last move did not happen.
func (p *PdAPI) ServiceHomes(ctx context.Context) ([]Node, error) {
	h, err := p.headers()
	if err != nil {
		return nil, err
	}
	return listed(p.http.Get(ctx, p.base()+"/api/service-homes", h), "services")
}

// MoveHome is PUT /deployments/api/applications/{application}/home (qits-5767): nodes-control takes
// the running service over. It keeps running, and only gets labels. The 202 comes before anything is
// done, and ServiceHomes says how far it is. The same call again is right at any time.
func (p *PdAPI) MoveHome(ctx context.Context, application, environment, home string) (Response, error) {
	h, err := p.headers()
	if err != nil {
		return Response{}, err
	}
	return p.http.PutJSON(ctx, p.base()+"/api/applications/"+PathEncode(application)+"/home?environment="+
		FormEncode(environment), Object("home", home), h), nil
}
