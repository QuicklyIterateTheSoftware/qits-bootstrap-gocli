//go:build port_seed && !port_rest

package phases

// STAND-INS FOR HostOomd and HostBbr, for the host-oom and host-bbr phases of SeedPhases, so the
// port compiles on its own tag. Named and typed as host_oomd.go and host_bbr.go (port_rest) define
// them; those files replace these, and this file drops out of any build that has that tag.

import "strings"

// hostOomdState stands in for HostOomd.State.
type hostOomdState struct {
	Oomd        string
	Pressure    string
	Limit       string
	SwapKill    string
	Swap        string
	Systemdless bool
}

func (s hostOomdState) Complete() bool {
	return s.Oomd == "active" && s.Pressure == "kill" && s.SwapKill == "kill" &&
		strings.TrimSpace(s.Swap) != ""
}

func (s hostOomdState) Describe() string { return "HostOomd is ported under port_rest" }

// hostOomdScript stands in for HostOomd.script().
func hostOomdScript() string { return "echo 'HostOomd is ported under port_rest'; exit 1" }

// hostOomdRead stands in for HostOomd.read(lines).
func hostOomdRead(output []string) hostOomdState { return hostOomdState{} }

// hostBbrState stands in for HostBbr.State.
type hostBbrState struct {
	Available bool
	Live      string
	Conflicts []string
}

func (s hostBbrState) Describe() string { return "HostBbr is ported under port_rest" }

// hostBbrScript stands in for HostBbr.script().
func hostBbrScript() string { return "echo 'HostBbr is ported under port_rest'; exit 1" }

// hostBbrRead stands in for HostBbr.read(lines).
func hostBbrRead(output []string) hostBbrState { return hostBbrState{} }
