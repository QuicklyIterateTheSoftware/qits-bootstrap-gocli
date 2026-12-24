module qits.wohlben.eu/qits-bootstrap-gocli

go 1.27.0

// DEVELOPMENT ONLY (qits-4295): the docker builders the bootstrap needs are being added to
// qits-integrations-golib on ticket/qits-4295. This replace goes once that release is out.
replace qits.wohlben.eu/qits-integrations-golib => ../../qits-integrations/qits-integrations-golib

require (
	golang.org/x/sys v0.48.0 // indirect
	golang.org/x/term v0.46.0 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
	qits.wohlben.eu/qits-integrations-golib v0.20261223.233133 // indirect
)
