//go:build port_pipeline || pipeline_s1 || pipeline_s2 || pipeline_s3 || pipeline_s4 || pipeline_s5

package phases

import (
	"sync"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/estate"
)

// The helpers the PipelinePhases test slices share. Java: PipelinePhasesTest's statics.

var pipelineEstateOnce struct {
	sync.Once
	estate *estate.Estate
	err    error
}

// pipelineFixture is the estate fixture's checkouts: EstateFixture.checkouts(), for
// b.deriveEstateFrom.
func pipelineFixture() estate.Checkouts { return estate.Fixture("../estate/testdata/estate") }

// pipelineEstate is what the platform is made of, as the estate fixture declares it (qits-3):
// PipelinePhasesTest.ESTATE.
func pipelineEstate(t *testing.T) *estate.Estate {
	t.Helper()
	pipelineEstateOnce.Do(func() {
		pipelineEstateOnce.estate, pipelineEstateOnce.err = estate.DeriveEstate(pipelineFixture())
	})
	if pipelineEstateOnce.err != nil {
		t.Fatal(pipelineEstateOnce.err)
	}
	return pipelineEstateOnce.estate
}

// pipelineJSON is PipelinePhasesTest.json: the parsed body.
func pipelineJSON(body string) api.Node { return api.Parse(body) }

// pipelineCommissioning is PipelinePhasesTest.commissioning: an idp that answers, commissions a
// publishing credential and mints for it.
func pipelineCommissioning(http *apitest.Canned) *apitest.Canned {
	return http.Answer("GET http://prod-qits-idp-goservice:8080/idp/q/health/ready", 200, "").
		Answer("FORM http://prod-qits-idp-goservice:8080/idp/token", 200,
			`{"access_token":"publish-token","expires_in":3600}`).
		Answer("POST http://prod-qits-idp-goservice:8080/idp/api/clients", 201,
			`{"clientId":"dyn-bootstrap-publish-1","secret":"s3cr3t-pair"}`)
}
