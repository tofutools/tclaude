package agentd

import (
	"runtime"

	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
)

// dashboardSandboxImpl is the sandbox-IMPLEMENTATION catalog the spawn dialog
// and profile editor render: the closed set of implementations, which one is
// the default, and whether this host has the tooling to run each one.
//
// Option copy and availability disclosure live together so the descriptions
// stay consistent with what the host probes report.
type dashboardSandboxImpl struct {
	// Platform is the OS agentd is running on. The sandbox-profile editor uses
	// it as the default target for effective-policy evaluation; the dashboard
	// may be open in a remote browser whose own OS is different.
	Platform string `json:"platform"`
	// Options is the catalog in presentation order. Never null, so the page's
	// .map() is safe.
	Options []dashboardSandboxImplOption `json:"options"`
	// Default is the implementation a launch resolves to when nothing pins one.
	Default string `json:"default"`
	// HostAvailable reports whether the interactive tclaude-layer's TOOLING IS
	// INSTALLED — bubblewrap on PATH plus pidfd for the terminal relay (Linux),
	// or sandbox-exec (macOS). It is disclosure, never permission: the dialog
	// keeps an unavailable implementation selectable and warns, because the
	// launch-time refusal is the authority and a dialog that quietly removed
	// the option would have replaced it.
	//
	// It is deliberately NOT a promise, and the gap is wider than it looks: a
	// true here means the tool is present, not that it works. A host with bwrap
	// installed but unprivileged user namespaces disabled reports true and
	// still fails the launch. That is the accepted cost of keeping this off the
	// 2-second poll — verifying it means FORKING the sandbox engine, which is
	// what the launch does, posture-exact, where the answer decides something.
	// So a false here rules out an obviously-doomed launch; a true rules
	// nothing in.
	HostAvailable bool `json:"host_available"`
	// HostUnavailableReason names the concrete missing tool (no bwrap on PATH,
	// no pidfd, not Linux) so the operator can fix it rather than guess. "" when
	// HostAvailable is true.
	HostUnavailableReason string `json:"host_unavailable_reason,omitempty"`
	// ServerHostAvailable and ServerHostUnavailableReason are the same
	// installed-not-working disclosure for a relay-free, non-interactive server
	// boundary. Keeping the topology answers separate prevents a missing
	// terminal-relay capability from being presented as an OpenCode executor
	// refusal.
	ServerHostAvailable         bool   `json:"server_host_available"`
	ServerHostUnavailableReason string `json:"server_host_unavailable_reason,omitempty"`
}

type dashboardSandboxImplOption struct {
	Value string `json:"value"`
	// Label and Descr may contain the literal "{harness}" placeholder, which the
	// renderer substitutes with the DISPLAY NAME of the harness currently
	// selected in the dialog ("Claude Code", "Codex CLI", "OpenCode"). The
	// catalog is host-wide while the harness selection changes client-side
	// without a refetch, so the substitution cannot happen here — but the copy
	// still lives in exactly one place, which is what keeps the option text from
	// drifting away from what the implementation does. The placeholder is the
	// only templating this copy has; nothing else is interpolated.
	//
	// Both fields are substituted by the dashboard's shared renderer, so a Descr
	// written with the placeholder is safe. Today only Label reaches the screen
	// (the dialogs render a bare <select>); any new surface that starts showing
	// Descr must go through that renderer rather than the raw catalog.
	Label string `json:"label"`
	Descr string `json:"descr"`
}

func buildSandboxImplCatalog() dashboardSandboxImpl {
	out := dashboardSandboxImpl{
		Platform: runtime.GOOS,
		Options: []dashboardSandboxImplOption{
			{
				Value: string(sandboxpolicy.ImplementationHarnessBuiltin),
				Label: "{harness} built-in",
				Descr: "Current behavior: {harness} owns OS-level containment, using whatever sandbox it provides.",
			},
			{
				Value: string(sandboxpolicy.ImplementationTclaudeLayer),
				Label: "tclaude’s built-in sandbox",
				Descr: "Runs the authoritative tool executor inside a sandbox that tclaude sets up " +
					"(the whole pane for interactive harnesses, or OpenCode's managed server). On Linux it " +
					"uses bubblewrap and needs bwrap and unprivileged user namespaces; on macOS it uses Seatbelt.",
			},
			{
				Value: string(sandboxpolicy.ImplementationResourceOnly),
				Label: "Resource limits only",
				Descr: "No OS-level access confinement, but the launch runs in its own cgroup " +
					"carrying the profile's CPU, memory and PID limits, so one runaway agent cannot " +
					"exhaust the host. Linux only; needs no bwrap or namespaces. Pair the limits " +
					"with {harness} built-in instead if you also want its access confinement.",
			},
			{
				Value: string(sandboxpolicy.ImplementationOff),
				Label: "Off",
				Descr: "Disables OS-level sandbox confinement for this launch.",
			},
		},
		Default: string(sandboxpolicy.ImplementationHarnessBuiltin),
	}
	if err := sandboxToolPresence(sandboxToolLayerHost, tclaudeLayerHostPresence); err != nil {
		out.HostUnavailableReason = err.Error()
	} else {
		out.HostAvailable = true
	}
	if err := sandboxToolPresence(
		sandboxToolLayerServerHost, tclaudeLayerServerHostPresence,
	); err != nil {
		out.ServerHostUnavailableReason = err.Error()
	} else {
		out.ServerHostAvailable = true
	}
	return out
}
