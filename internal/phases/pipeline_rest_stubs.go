//go:build port_pipeline && !port_rest

package phases

// STAND-INS FOR THE HostOomd AND HostBbr NAMES THE CLOSING REPORT PRINTS (host_oomd.go and
// host_bbr.go, tag port_rest), with their values, so the PipelinePhases port compiles on its own
// tag. The orchestrator deletes this file when it joins the tags.

const (
	HostOomdPressureLimit = "50%"
	HostOomdDropIn        = "50-qits-oomd.conf"
	HostBbrModulesFile    = "/etc/modules-load.d/qits-bbr.conf"
	HostBbrSysctlFile     = "/etc/sysctl.d/90-qits-bbr.conf"
)

var HostOomdOmitUnits = []string{"docker.service", "containerd.service", "ssh.service",
	"systemd-journald.service"}
