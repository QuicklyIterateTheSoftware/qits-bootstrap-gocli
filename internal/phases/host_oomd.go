//go:build port_rest

package phases

import (
	"strconv"
	"strings"
)

// The host's answer to memory pressure, as one idempotent shell script. Java: phases.HostOomd.
//
// A host with no early OOM killer and no swap does not lose a workload under pressure — it
// LIVELOCKS. On 2026-09-11 wohlben.eu (16 GB) answered ping and nothing else: ssh and the provider
// console both timed out and the machine needed a hard reset, and the kernel's own OOM killer never
// fired, because with swap the host crawled to a halt long before any allocation failed.
// oom_score_adj only orders the kernel's victims once it acts, so it did not help and could not. A
// failed build or a killed agent is always better than a host restart.
//
// systemd-oomd is what acts first: it reads pressure stall information per cgroup and kills a LEAF
// cgroup before the host stops answering. Docker uses the systemd cgroup driver here, so every
// container is system.slice/docker-<id>.scope and every build is a sub-cgroup of buildkitd's —
// which is why the pressure rule on system.slice kills the build that grew rather than the daemon
// that started it.
//
// Four facts this script writes, and each one is the state a person set by hand on the node that
// livelocked:
//
//  1. the package, where the unit is not installed and the host has apt-get;
//  2. ManagedOOMMemoryPressure=kill at HostOomdPressureLimit on system.slice — oomd's own
//     DefaultMemoryPressureDurationSec=20s is the dwell;
//  3. ManagedOOMSwap=kill on the root slice, which fires when RAM and swap are both over 90% and
//     kills the cgroup using the most swap;
//  4. ManagedOOMPreference=omit on the units that must survive the cure. containerd is the
//     load-bearing one: every container's shim lives in its cgroup, so killing it stops every
//     container on the host at once.
//
// And swap itself, because oomd's own documentation asks for it: without swap a host under
// pressure livelocks faster than oomd reacts.
//
// Everything here is written only when it differs, and that is what keeps a rerun quiet. The
// service is restarted only when a drop-in actually changed; an existing swap — of any kind, at any
// size — is left exactly as it is, and so is an existing /swapfile that is not on. The one thing
// this never does is take space it does not have: a swapfile is created only where the root
// filesystem has the file's size and HostOomdSwapHeadroomGB GB more to spare.
//
// Why a script and not a phase full of process calls: it runs in the HOST's namespaces through one
// throwaway privileged helper, the same seam SeedPhases.ipv6Loopback uses. One process crossing
// that seam is one thing to read in the run log, and the parts that are worth testing — what is
// written, what is asked afterwards — are strings this file builds.

// HostOomdMarker is what every line this script means to be read by carries, so the noise sorts
// itself out.
const HostOomdMarker = "qits-oom:"

// HostOomdPressureLimit is pressure above which, for oomd's default 20 seconds, counts as the host
// going under. It is the value measured on the node: a 100 MB-capped memory hog in a test slice
// was killed within 12 seconds, and nineteen platform services stayed up around it.
const HostOomdPressureLimit = "50%"

// HostOomdSwapGB is the swapfile, in gigabytes — a quarter of the node's RAM, and the size the hand
// setup used on 2026-08-22.
const HostOomdSwapGB = 8

// HostOomdSwapHeadroomGB is room left on the root filesystem AFTER the swapfile, or no swapfile is
// made.
const HostOomdSwapHeadroomGB = 8

// HostOomdOmitUnits is THE UNITS THAT MUST NEVER BE OOMD'S VICTIM. containerd holds every
// container's shim, docker holds the daemon that answers this run, ssh is how a person gets back
// in when it goes wrong at all, and journald is what says what happened. ManagedOOMPreference is
// the only priority knob oomd has — it ignores oom_score_adj entirely — and it cannot be set
// durably on a docker scope, because those come and go with the containers.
var HostOomdOmitUnits = []string{"docker.service", "containerd.service", "ssh.service", "systemd-journald.service"}

// HostOomdDropIn is where a drop-in of this program's goes, whatever it is a drop-in of.
const HostOomdDropIn = "50-qits-oomd.conf"

// hostOomdScriptTemplate is the script with its %PLACEHOLDERS%, as the Java text block spelled it.
const hostOomdScriptTemplate = `set -u
say() { echo "%MARKER% $*"; }

# A host with no systemd has none of this to configure, and that is not a failure:
# the platform runs, it just has no early killer. Said once and left alone.
if ! command -v systemctl >/dev/null 2>&1; then
  say "systemd=absent"
  exit 0
fi

changed=0
write() {
  path=$1
  mkdir -p "$(dirname "$path")"
  cat > "$path.qits-new"
  if [ -f "$path" ] && cmp -s "$path.qits-new" "$path"; then
    rm -f "$path.qits-new"
  else
    mv "$path.qits-new" "$path"
    changed=1
    say "wrote $path"
  fi
}

# The package ships the unit already enabled, and it carries
# DefaultMemoryPressureDurationSec=20s — the dwell the limit below is measured
# against. Only apt-get is known here; anything else is reported for a person.
if ! systemctl cat systemd-oomd.service >/dev/null 2>&1; then
  if command -v apt-get >/dev/null 2>&1; then
    say "installing systemd-oomd"
    DEBIAN_FRONTEND=noninteractive apt-get install -y systemd-oomd >/dev/null 2>&1 \
      || { apt-get update >/dev/null 2>&1 \
           && DEBIAN_FRONTEND=noninteractive apt-get install -y systemd-oomd \
              >/dev/null 2>&1; } \
      || say "the systemd-oomd package would not install"
  else
    say "systemd-oomd is not installed and this host has no apt-get"
  fi
fi

write /etc/systemd/system/system.slice.d/%DROP_IN% <<'EOF'
# Written by the qits bootstrap. Memory pressure in system.slice above the limit
# for oomd's dwell kills the leaf cgroup reclaiming hardest — the build or the
# agent that grew, never the daemon that started it.
[Slice]
ManagedOOMMemoryPressure=kill
ManagedOOMMemoryPressureLimit=%PRESSURE_LIMIT%
EOF

write /etc/systemd/system/-.slice.d/%DROP_IN% <<'EOF'
# Written by the qits bootstrap. RAM and swap both over 90% kills whatever is
# using the most swap.
[Slice]
ManagedOOMSwap=kill
EOF

for unit in %OMIT_UNITS%; do
  systemctl cat "$unit" >/dev/null 2>&1 || continue
  write "/etc/systemd/system/$unit.d/%DROP_IN%" <<'EOF'
# Written by the qits bootstrap. This unit is never oomd's victim. containerd is
# why the list exists: every container's shim lives in its cgroup, so killing it
# stops every container on the host at once.
[Service]
ManagedOOMPreference=omit
EOF
done

# A reload is what puts user.oomd_omit on the RUNNING units' cgroups, so neither
# docker nor containerd is restarted for any of this.
if [ "$changed" = 1 ]; then
  systemctl daemon-reload || say "daemon-reload failed"
fi
if systemctl cat systemd-oomd.service >/dev/null 2>&1; then
  systemctl enable --now systemd-oomd >/dev/null 2>&1 \
    || say "systemd-oomd would not start"
  if [ "$changed" = 1 ]; then
    systemctl restart systemd-oomd >/dev/null 2>&1 \
      || say "systemd-oomd would not restart"
  fi
fi

# ANY swap is enough swap: what is already on was somebody's decision about this
# machine, and oomd only needs the kernel to have somewhere to go before it acts.
if [ -n "$(swapon --show=NAME --noheadings 2>/dev/null)" ]; then
  say "swap already on"
elif [ -e /swapfile ]; then
  # Off but present is a half-made or deliberately disabled one. Overwriting it
  # would destroy whatever it holds for a gain nobody asked for.
  say "/swapfile exists and is not on — left alone"
else
  avail=$(df -Pk / | awk 'NR==2 {print $4}')
  need=$(( (%SWAP_GB% + %SWAP_HEADROOM_GB%) * 1024 * 1024 ))
  if [ "${avail:-0}" -lt "$need" ]; then
    say "no swap, and / has ${avail:-0}k free — a %SWAP_GB%G swapfile needs ${need}k"
  else
    { fallocate -l %SWAP_GB%G /swapfile 2>/dev/null \
        || dd if=/dev/zero of=/swapfile bs=1M count=$(( %SWAP_GB% * 1024 )) \
           status=none; } \
      && chmod 600 /swapfile \
      && mkswap /swapfile >/dev/null 2>&1 \
      && swapon /swapfile \
      && say "made and turned on a %SWAP_GB%G /swapfile" \
      || say "the %SWAP_GB%G /swapfile could not be made"
    grep -qs '^/swapfile ' /etc/fstab \
      || echo '/swapfile none swap sw 0 0' >> /etc/fstab
  fi
fi

# Appended rather than written: 99-qits.conf is the host's file and may hold
# settings this program knows nothing about. A swappiness already spelled there is
# a person's answer and stands.
if ! grep -qs '^vm.swappiness' /etc/sysctl.d/99-qits.conf; then
  mkdir -p /etc/sysctl.d
  echo 'vm.swappiness=20' >> /etc/sysctl.d/99-qits.conf
  sysctl -w vm.swappiness=20 >/dev/null 2>&1 || say "vm.swappiness would not apply"
  say "wrote vm.swappiness=20 to /etc/sysctl.d/99-qits.conf"
fi

# THE VERDICT IS THE HOST'S OWN ANSWER, not a summary of what was attempted.
say "state" \
  "oomd=$(systemctl is-active systemd-oomd 2>/dev/null || echo unknown)" \
  "pressure=$(systemctl show system.slice -p ManagedOOMMemoryPressure --value \
     2>/dev/null)" \
  "limit=$(systemctl show system.slice -p ManagedOOMMemoryPressureLimit --value \
     2>/dev/null)" \
  "swap-kill=$(systemctl show -- -.slice -p ManagedOOMSwap --value 2>/dev/null)" \
  "swap=$(swapon --show=NAME --noheadings 2>/dev/null | tr '\n' ' ' | tr -s ' ' \
     | sed 's/ $//')"
`

// hostOomdScript is THE WHOLE ACT: install, write, reload, swap, and then ASK the host what it now
// says. The verdict line is the last thing printed and the only thing the phase decides on — a
// script that reported what it wrote rather than what the host answers would call a failed restart
// a success.
func hostOomdScript() string {
	return strings.NewReplacer(
		"%MARKER%", HostOomdMarker,
		"%DROP_IN%", HostOomdDropIn,
		"%PRESSURE_LIMIT%", HostOomdPressureLimit,
		"%OMIT_UNITS%", strings.Join(HostOomdOmitUnits, " "),
		"%SWAP_GB%", strconv.Itoa(HostOomdSwapGB),
		"%SWAP_HEADROOM_GB%", strconv.Itoa(HostOomdSwapHeadroomGB),
	).Replace(hostOomdScriptTemplate)
}

// hostOomdState is what the host answered, read back off the script's own verdict line.
// Java: HostOomd.State.
type hostOomdState struct {
	// Oomd is "active" when the service is running.
	Oomd string
	// Pressure is the pressure action on system.slice — "kill" when it is set.
	Pressure string
	// Limit is the pressure limit that action fires at, for the log.
	Limit string
	// SwapKill is the swap action on the root slice — "kill" when it is set.
	SwapKill string
	// Swap is what is swapped on, empty when nothing is.
	Swap string
	// Systemdless is a host with no systemd, where none of this applies.
	Systemdless bool
}

// Complete is everything the ticket asked for, as the host itself now reports it.
func (s hostOomdState) Complete() bool {
	return s.Oomd == "active" && s.Pressure == "kill" && s.SwapKill == "kill" &&
		strings.TrimSpace(s.Swap) != ""
}

// Describe is the one line the run's header carries, and the first half of any warning.
func (s hostOomdState) Describe() string {
	if s.Systemdless {
		return "no systemd — nothing to configure"
	}
	swap := s.Swap
	if strings.TrimSpace(swap) == "" {
		swap = "none"
	}
	return "oomd " + s.Oomd + ", system.slice " + s.Pressure + " at " + s.Limit + ", swap " + swap
}

// hostOomdRead is the verdict, out of everything the helper printed. The LAST marked state line
// wins for the same reason the ipv6 helper's does: a rerun of the helper inside one phase would
// otherwise be judged on its first answer.
func hostOomdRead(output []string) hostOomdState {
	systemdless := false
	line := ""
	for _, text := range output {
		if strings.Contains(text, "systemd=absent") {
			systemdless = true
		}
		if strings.Contains(text, HostOomdMarker+" state ") {
			line = text
		}
	}
	return hostOomdState{
		Oomd:        hostOomdField(line, "oomd"),
		Pressure:    hostOomdField(line, "pressure"),
		Limit:       hostOomdField(line, "limit"),
		SwapKill:    hostOomdField(line, "swap-kill"),
		Swap:        hostOomdField(line, "swap"),
		Systemdless: systemdless,
	}
}

// hostOomdField is one key=value out of the verdict. swap is last on the line and may be several
// words, so it reads to the end; every other key stops at the next space.
func hostOomdField(line, key string) string {
	at := strings.Index(line, key+"=")
	if at < 0 {
		return ""
	}
	rest := line[at+len(key)+1:]
	if key == "swap" {
		return strings.TrimSpace(rest)
	}
	if space := strings.IndexByte(rest, ' '); space >= 0 {
		rest = rest[:space]
	}
	return strings.TrimSpace(rest)
}
