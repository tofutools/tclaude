package session

import (
	"fmt"
	"strings"
	"syscall"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
)

func resourceLimitOverrideNotice(err error) sandboxpolicy.AccessNotice {
	return sandboxpolicy.AccessNotice{
		Class:  sandboxpolicy.AccessNoticeClassDegradation,
		Axis:   "resource_limits",
		Reason: sandboxpolicy.AccessNoticeReasonOperatorUnenforcedLaunchOverride,
		Effect: sandboxpolicy.AccessNoticeEffectNotEnforced,
		Detail: fmt.Sprintf(
			"the human operator used the dashboard launch override; configured resource limits are not enforced: %v",
			err,
		),
	}
}

// ResourceCgroupFailurePolicy is what a launch does when the per-agent cgroup it
// asked for could not be created.
type ResourceCgroupFailurePolicy int

const (
	// RefuseResourceCgroupFailure fails the launch. This is the answer whenever
	// the operator can act on it: a fresh launch is a live decision, and its
	// error names the missing delegation and how to fix it.
	RefuseResourceCgroupFailure ResourceCgroupFailurePolicy = iota
	// DiscloseUnenforcedResourceOverride launches anyway because the operator
	// authorized that for this spawn through the dashboard.
	DiscloseUnenforcedResourceOverride
	// DiscloseMissingResourceAccounting launches anyway because no ceiling was
	// authored and refusing would strand the agent rather than inform anyone. It
	// covers every continuation of an existing agent — a resume, a reincarnation,
	// a no-copy clone — none of which carries the dashboard's fresh-spawn
	// override, so a refusal there would make an agent already recorded as
	// resource-only permanently unlaunchable. It also covers every launch whose
	// cgroup was only opportunistic. A ceiling still fails closed.
	DiscloseMissingResourceAccounting
)

// ResourceCgroupFailureAction picks between refusing and disclosing. It is the
// one place that decides, because the pane seam and the managed-server seam must
// answer identically for the same launch.
//
// continuation means this launch carries a sandbox posture recorded earlier
// rather than one the operator is choosing right now. That is the whole
// distinction: a refusal is worth raising only where someone can act on it.
func ResourceCgroupFailureAction(
	limits sandboxpolicy.ResourceLimits,
	implementation sandboxpolicy.Implementation,
	continuation bool,
	allowUnenforced bool,
) ResourceCgroupFailurePolicy {
	if !limits.Enabled() {
		// Nothing authored is going unenforced, so the override has nothing to
		// authorize here — and claiming it did would record the wrong reason AND
		// make it sticky, since an override notice suppresses the probe on every
		// later launch. Disclose the missing counters instead.
		//
		// A boundary that was never required — the one a tclaude-layer launch asks
		// for opportunistically — takes the same disclosure unconditionally. Its
		// confinement is enforced either way, so there is no posture an operator
		// could be choosing here that a refusal would inform.
		if continuation || allowUnenforced ||
			!sandboxpolicy.ResourceCgroupRequired(limits, implementation) {
			return DiscloseMissingResourceAccounting
		}
		return RefuseResourceCgroupFailure
	}
	if allowUnenforced {
		return DiscloseUnenforcedResourceOverride
	}
	return RefuseResourceCgroupFailure
}

// launchIsSandboxContinuation reports whether this launch carries a sandbox
// posture recorded earlier rather than one an operator is choosing now. A resume
// says so with -r; a reincarnated successor and a no-copy clone fork
// `session new` without it and carry the explicit marker instead.
func launchIsSandboxContinuation(params *NewParams) bool {
	return strings.TrimSpace(params.Resume) != "" || params.SandboxContinuation
}

// ResourceCgroupUnavailableNotice discloses a limitless launch that could not get
// its accounting boundary. No ceiling was authored, so nothing the operator asked
// to enforce is being widened — but the counters, the OOM attribution and the
// kill handle they selected the implementation for are absent, and only a notice
// can say so.
func ResourceCgroupUnavailableNotice(err error) sandboxpolicy.AccessNotice {
	return sandboxpolicy.AccessNotice{
		Class:  sandboxpolicy.AccessNoticeClassDegradation,
		Axis:   "resource_limits",
		Reason: sandboxpolicy.AccessNoticeReasonResourceCgroupUnavailable,
		Effect: sandboxpolicy.AccessNoticeEffectNotEnforced,
		Detail: fmt.Sprintf(
			"no ceiling was authored and this host has no delegated cgroup for the per-agent boundary, so accounting, OOM attribution and the workload kill handle are unavailable: %v",
			err,
		),
	}
}

func recordResourceLimitRuntimeOverride(sessionID string, cause error) error {
	return db.AppendSessionSandboxAccessNotice(sessionID, resourceLimitOverrideNotice(cause))
}

var recordResourceLimitRuntimeOverrideForExec = recordResourceLimitRuntimeOverride

// recordResourceCgroupUnavailableForExec is the pane wrapper's half of the
// disclosure the launch seams make when a boundary nothing depended on could
// not be had. A variable so a test can drive the wrapper without a database.
var recordResourceCgroupUnavailableForExec = func(sessionID string, cause error) error {
	return db.AppendSessionSandboxAccessNotice(sessionID, ResourceCgroupUnavailableNotice(cause))
}

const ResourceLimitOOMExitReason = "resource_limit_oom"

// resourceLimitKilledExitCode is the status a shell reports for a command its
// own child died on SIGKILL for, by the conventional 128+signal encoding that
// resourceLimitChildExitCode also produces.
const resourceLimitKilledExitCode = 128 + int(syscall.SIGKILL)

// ResourceCgroupOOMCount is one reading of a cgroup's cumulative OOM kill
// counter. The zero value means the counter could not be read, which attributes
// nothing: a launch that never established a baseline must not later manufacture
// a rise out of the absence of one.
type ResourceCgroupOOMCount struct {
	kills uint64
	known bool
}

// Kills reports the counter value and whether it could be read at all.
func (c ResourceCgroupOOMCount) Kills() (uint64, bool) { return c.kills, c.known }

var recordResourceLimitOOMForExec = func(sessionID string) error {
	return db.SetSessionExitReason(sessionID, ResourceLimitOOMExitReason)
}

// ResourceLimitsAlreadyOverridden reports whether the operator let a launch go on
// without its resource limits.
func ResourceLimitsAlreadyOverridden(notices []sandboxpolicy.AccessNotice) bool {
	for _, notice := range notices {
		if notice.Axis == "resource_limits" &&
			notice.Reason == sandboxpolicy.AccessNoticeReasonOperatorUnenforcedLaunchOverride &&
			notice.Effect == sandboxpolicy.AccessNoticeEffectNotEnforced {
			return true
		}
	}
	return false
}

// replaceAccessDegradationNotices preserves the dashboard-authorized resource
// fallback recorded by agentd for this launch. The generic replacement still
// discards stale target-derived network/socket degradation notices.
func replaceAccessDegradationNotices(
	existing []sandboxpolicy.AccessNotice,
	current ...sandboxpolicy.AccessNotice,
) []sandboxpolicy.AccessNotice {
	for _, notice := range existing {
		if notice.Axis == "resource_limits" &&
			notice.Reason == sandboxpolicy.AccessNoticeReasonOperatorUnenforcedLaunchOverride &&
			notice.Effect == sandboxpolicy.AccessNoticeEffectNotEnforced {
			current = append(current, notice)
		}
	}
	return sandboxpolicy.ReplaceAccessDegradationNotices(existing, current...)
}
