module qits.wohlben.eu/qits-bootstrap-gocli

go 1.27.0

// DEVELOPMENT ONLY (qits-4295): the docker builders the bootstrap needs are being added to
// qits-integrations-golib on ticket/qits-4295. This replace goes once that release is out.
replace qits.wohlben.eu/qits-integrations-golib => ../../qits-integrations/qits-integrations-golib

require (
	github.com/hashicorp/go-version v1.9.0 // indirect
	github.com/hashicorp/logutils v1.0.0 // indirect
	github.com/inconshreveable/mousetrap v1.1.0 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/pgx/v5 v5.13.0 // indirect
	github.com/pact-foundation/pact-go/v2 v2.9.1 // indirect
	github.com/spf13/afero v1.15.0 // indirect
	github.com/spf13/cobra v1.10.2 // indirect
	github.com/spf13/pflag v1.0.9 // indirect
	github.com/ulikunitz/xz v0.5.17 // indirect
	golang.org/x/sys v0.48.0 // indirect
	golang.org/x/term v0.46.0 // indirect
	golang.org/x/text v0.42.0 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
	qits.wohlben.eu/qits-artifacts-goservice-golden-masters v0.20261223.160504 // indirect
	qits.wohlben.eu/qits-certificates-golden-masters v0.20261223.204742 // indirect
	qits.wohlben.eu/qits-deployments-goservice-golden-masters v0.20261224.21411 // indirect
	qits.wohlben.eu/qits-events-golden-masters v0.20261223.61331 // indirect
	qits.wohlben.eu/qits-githost-golden-masters v0.20261223.235725 // indirect
	qits.wohlben.eu/qits-idp-golden-masters v0.20261219.212634 // indirect
	qits.wohlben.eu/qits-integrations-golib v0.20261223.233133 // indirect
	qits.wohlben.eu/qits-maintenance-golden-masters v0.20261224.23758 // indirect
	qits.wohlben.eu/qits-projects-goservice-golden-masters v0.20261224.25411 // indirect
	qits.wohlben.eu/qits-release-golden-masters v0.20261224.3455 // indirect
	qits.wohlben.eu/qits-system-golden-masters v0.20261224.2216 // indirect
)
