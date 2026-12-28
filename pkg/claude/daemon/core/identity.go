package core

const PermAgentPR = "agent.pr"

const PermMessageDirect = "message.direct"

const PermHumanNotify = "human.notify"

// PermResolution is the verdict of the non-interactive permission
// sources — everything the daemon consults before the human-approval
// popup. requirePermission and its cross-agent / boolean siblings all
// route through resolvePermission so the precedence is defined once.
type PermResolution int

const (
	// PermUndecided: no source spoke for this (conv, slug). The caller
	// falls through to its own extra checks (e.g. group-owner bypass)
	// and finally the popup / 403.
	PermUndecided PermResolution = iota
	// PermAllow: an allow-source granted it — an active sudo grant, a
	// per-conv grant override, or the config default-permissions list.
	PermAllow
	// PermDeny: an explicit per-conv deny override. Authoritative below
	// sudo: it suppresses the config default and any structural bypass.
	// The caller still offers the human-approval popup as the one-off
	// escape hatch.
	PermDeny
)

const PermSelfProcess = "self.process"

const PermAgentProcess = "agent.process"

const PermGroupsMembersProcess = "groups.members.process"

const PermProcessTemplatesRead = "process.templates.read"

const PermProcessTemplatesManage = "process.templates.manage"

const PermProcessRunsRead = "process.runs.read"

const PermProcessRunsManage = "process.runs.manage"

const PermProcessRunsStart = "process.runs.start"
