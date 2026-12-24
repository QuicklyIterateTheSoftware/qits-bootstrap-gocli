//go:build pipeline_s2 && !port_pipeline

package phases

// STAND-INS FOR THE NAMES OF OTHER PipelinePhases SLICES that the train calls, so slice 2 compiles
// and tests on its own tag. The lead deletes this file at the join.

import "qits.wohlben.eu/qits-bootstrap-gocli/internal/model"

// pipelineClientCurl stands in for PipelinePhases.clientCurl (slice 1, the first account), ported
// faithfully: one curl on the private network as the bootstrap's own client, whose secret goes from
// the state file to curl's standard input, so no command line shows it.
func pipelineClientCurl(envName, stateFile string, arguments ...string) []string {
	client := model.BootstrapClientID(envName)
	lines := []string{
		"             sed -n 's/^IDP_SECRET_" + model.ClientKey(client) +
			`=\(.*\)$/user = "` + client + `:\1"/p' \`,
		"               " + stateFile + ` \`,
		"               | docker run -i --rm --network " + PrivateNetwork +
			` curlimages/curl -sS -K - \`,
	}
	for _, argument := range arguments {
		lines = append(lines, "                 "+argument)
	}
	return lines
}
