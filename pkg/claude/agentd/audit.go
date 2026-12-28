package agentd

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// audit.go records the persistent trail of daemon-proxied tclaude
// commands (JOH-268). agentd already funnels every `tclaude agent` (CLI)
// and dashboard action through one of two muxes; the auditRequests
// middleware wraps both and writes a symbolic audit_log row for each
// command — WHO ran WHAT against WHICH target, plus the raw method/path/
// status for the generic case.
//
// Scope (v1): only daemon-proxied commands are captured (the operator
// chose this; direct non-daemon CLI invocations are a later expansion).
// Capture is an allowlist — a request is audited iff its (method, path)
// matches an entry in auditRoutes. That keeps the dashboard's many
// cosmetic/poll endpoints (snapshot, prefs, slop, …) out of the trail
// while still covering every real coordination command.
//
// All outcomes are recorded, not just successes: a 403 (permission
// denied) or a 4xx/5xx error produces a row too, so the trail answers
// "who *tried* to do what", not only "what landed". The UI filters on
// the status field.

// auditFields are the symbolic columns a route's describer fills in. The
// middleware seeds Verb / GroupName / target from the path captures, then
// the describer (if any) refines them from the request body.
type auditFields struct {
	Verb        string
	TargetConv  string
	TargetLabel string
	GroupName   string
	Detail      string
}

// auditCtx is handed to a describer: the path captures, the buffered
// request body, and the fields-in-progress to mutate.
type auditCtx struct {
	vars   map[string]string
	body   []byte
	fields *auditFields
}

// auditResult carries safe handler-produced attribution back to the audit
// middleware after a command succeeds. It deliberately cannot carry request
// request bodies.
type auditResult struct {
	targetConv    string
	targetLabel   string
	groupName     string
	eventID       string
	detail        string
	spawnResolved any
	// requestBody is the message at the head of a request with files, which is not read
	// before its handler.
	requestBody       []byte
	responseBody      []byte
	responseTruncated bool
	// permScope records the grant scope that authorized this command, when
	// the caller passed the gate on a SCOPED grant. Empty on every unscoped
	// decision, which is what makes its presence meaningful.
	permScope string
	// settled says that the middleware writes no row of its own: the handler
	// wrote one, or the request turned out to change nothing.
	settled bool
	// record writes the middleware's row at once (auditOpened).
	record func(status int)
}

type auditResultContextKey struct{}

func setAuditTargetLabel(r *http.Request, label string) {
	if result, ok := r.Context().Value(auditResultContextKey{}).(*auditResult); ok {
		result.targetLabel = auditClip(label, 120)
	}
}

// setAuditGroup names the group a command acted in, for a route whose path
// does not carry it (a task board task id names no group).
func setAuditGroup(r *http.Request, group string) {
	if result, ok := r.Context().Value(auditResultContextKey{}).(*auditResult); ok {
		result.groupName = auditClip(group, 120)
	}
}

// setAuditBody gives the describer the JSON of a request that has files behind it.
func setAuditBody(r *http.Request, body []byte) {
	if result, ok := r.Context().Value(auditResultContextKey{}).(*auditResult); ok {
		result.requestBody = body
	}
}

// auditRowWritten tells the middleware that the handler has written, or will
// write, the row of this action itself, so that it gets one and not two. A
// refusal before that point still gets the middleware's.
func auditRowWritten(r *http.Request) { settleAudit(r) }

// auditNothingDone tells the middleware that the request changed nothing: it
// asked what a change would do, or only put off a decision.
func auditNothingDone(r *http.Request) { settleAudit(r) }

// auditOpened writes the row of a request that stays open, such as a terminal,
// at its start.
func auditOpened(r *http.Request) { auditAtOnce(r, http.StatusOK) }

// auditAtOnce writes the row now, with a status that the answer itself can't
// carry, as on a socket.
func auditAtOnce(r *http.Request, status int) {
	if result, ok := r.Context().Value(auditResultContextKey{}).(*auditResult); ok && !result.settled && result.record != nil {
		result.record(status)
		result.settled = true
	}
}

func settleAudit(r *http.Request) {
	if result, ok := r.Context().Value(auditResultContextKey{}).(*auditResult); ok {
		result.settled = true
	}
}

func setAuditTargetConv(r *http.Request, conv string) {
	if result, ok := r.Context().Value(auditResultContextKey{}).(*auditResult); ok {
		result.targetConv = auditClip(conv, 120)
	}
}

// setAuditDetail lets a handler attach a short, privacy-bounded diagnostic to
// its command row. It is intentionally a string-only, tightly capped channel:
// handlers must never place pane content, prompts, environment, argv, or
// subprocess output here.
func setAuditDetail(r *http.Request, detail string) {
	if result, ok := r.Context().Value(auditResultContextKey{}).(*auditResult); ok {
		result.detail = auditClip(detail, 240)
	}
}

// recordAuditPermissionScope notes that a SCOPED grant authorized this
// request, and which scope matched. A scoped grant narrows an agent to part
// of what a slug can reach, so the audit trail has to say which part was
// exercised — "spawned into dev" reads very differently once the same agent
// is barred from prod. A no-op for the unscoped decisions (scope == "") and
// on routes the audit middleware does not record.
//
// First writer wins: a handler that clears several gates records the one that
// admitted it, not the last one it happened to touch.
func recordAuditPermissionScope(r *http.Request, perm, scope string) {
	if scope == "" {
		return
	}
	if result, ok := r.Context().Value(auditResultContextKey{}).(*auditResult); ok && result.permScope == "" {
		result.permScope = auditClip(perm+" ["+scope+"]", 200)
	}
}

// setAuditSpawnResolved records the server-side launch shape that was built
// after request/profile/default resolution. It is kept separate from the
// short table detail and is only serialized for spawn audit rows.
func setAuditSpawnResolved(r *http.Request, resolved any) {
	if result, ok := r.Context().Value(auditResultContextKey{}).(*auditResult); ok {
		result.spawnResolved = resolved
	}
}

// auditRequestEventID is available to an authorized lifecycle handler before
// it attempts termination. The middleware writes the same id on the command
// audit row after the handler returns, letting the later exit observation link
// back to the actual requester without pretending the system observer was it.
func auditRequestEventID(r *http.Request) string {
	if result, ok := r.Context().Value(auditResultContextKey{}).(*auditResult); ok {
		return result.eventID
	}
	return ""
}

// describer refines auditFields from the request body. nil means the
// path-derived defaults (verb + group + target selector) are enough.
type describer func(c *auditCtx)

// auditRoute is one allowlist entry. segs is the canonical path (the
// /v1 or /api prefix already stripped, and the two dashboard spellings
// normalised — see canonicalizeAuditSegs). A token of the form {x}
// captures that segment into vars["x"]; any other token is a literal.
// method "" matches any mutating method.
type auditRoute struct {
	method   string
	segs     []string
	verb     string // fixed verb; "" → use the {verb} capture
	describe describer
	// pathOnly says this route's describer reads the PATH and nothing else, so
	// the middleware need not buffer the body for it at all.
	//
	// It matters because the buffering happens before the handler — before its
	// permission gate — so a route that carries megabytes makes the daemon
	// allocate for a caller that may be refused a moment later. The AWB proxy's
	// attachment upload is exactly that route, and its describer names the verb
	// from the path capture, so there is nothing to read.
	//
	// The git, GitHub and Linear describers are path-only too and could carry
	// this; they are left alone here because their bodies are small command
	// payloads, so the saving would be theoretical and the change would touch
	// three surfaces this branch has no other reason to.
	pathOnly bool
	// refusedOnly: the thing keeps a history of its own of what was done, so a
	// row is written only for a request that was refused or failed.
	refusedOnly bool
	// path, when set, is what a row stores as the path.
	path string
	// target names the capture that is the thing acted on. Its value becomes
	// the row's target.
	target string
}

// auditRoutes is the allowlist of daemon-proxied commands. Canonical
// (prefix-stripped) segments, so one entry serves both the CLI (/v1) and
// dashboard (/api) surfaces. New commands that should appear in the trail
// add an entry here; a command with no entry is simply not audited.
var auditRoutes = []auditRoute{
	// Enrollment bearer bodies and creation responses are never buffered.
	{method: http.MethodPost, segs: []string{"federation", "enroll-tokens"}, verb: "federation.enroll.token.create", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "enroll-tokens", "{id}", "revoke"}, verb: "federation.enroll.token.revoke", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "enroll", "preview"}, verb: "federation.enroll.preview", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "enroll"}, verb: "federation.enroll", pathOnly: true},
	// Explicit PR presentation triggers a credentialed GitHub read from the
	// dashboard refresh path, so presenting is part of the audit trail too.
	{method: http.MethodPost, segs: []string{"whoami", "prs"}, verb: "present-pr"},
	// What is shown of an agent or the operator. The body can be an image.
	{method: http.MethodPatch, segs: []string{"about", "{conv}"}, verb: "about", pathOnly: true, describe: describeAboutTarget},
	{method: http.MethodPost, segs: []string{"about", "{conv}", "picture"}, verb: "about", pathOnly: true, describe: describeAboutTarget},
	{method: http.MethodPost, segs: []string{"agent", "{conv}", "prs"}, verb: "present-pr", describe: describeAgentTarget},
	// Agents: before the patterns below that take any verb.
	{method: http.MethodDelete, segs: []string{"agent", "aliases", "{alias}"}, verb: "alias.delete", pathOnly: true, target: "alias"},
	{method: http.MethodDelete, segs: []string{"agent", "{conv}", "exports"}, verb: "export.delete", pathOnly: true},
	{method: http.MethodPost, segs: []string{"agent", "{conv}", "export"}, verb: "export.request", pathOnly: true},
	{method: http.MethodPost, segs: []string{"agent", "{conv}", "dir"}, verb: "terminal.open", pathOnly: true},
	{method: http.MethodPost, segs: []string{"agent", "{conv}", "fast-mode", "enable"}, verb: "fast-mode.enable", pathOnly: true},
	{method: http.MethodPost, segs: []string{"agent", "{conv}", "fast-mode", "disable"}, verb: "fast-mode.disable", pathOnly: true},
	{method: http.MethodPost, segs: []string{"agent", "{conv}", "tags"}, verb: "tags.set", pathOnly: true},
	{method: http.MethodPut, segs: []string{"agent", "{conv}", "tags"}, verb: "tags.set", pathOnly: true},
	{method: http.MethodPost, segs: []string{"agent", "{conv}", "task"}, verb: "task-link.set", pathOnly: true},
	{method: http.MethodPost, segs: []string{"whoami", "tags"}, verb: "tags.set", pathOnly: true},
	{method: http.MethodPut, segs: []string{"whoami", "tags"}, verb: "tags.set", pathOnly: true},
	{method: http.MethodPost, segs: []string{"whoami", "task"}, verb: "task-link.set", pathOnly: true},
	{method: http.MethodPost, segs: []string{"whoami", "dir"}, verb: "terminal.open", pathOnly: true},
	// Before the patterns below that take any verb.
	{method: http.MethodPost, segs: []string{"agent", "{conv}", "teleport"}, verb: "teleport.send", pathOnly: true},
	{method: http.MethodPost, segs: []string{"whoami", "teleport"}, verb: "teleport.send", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"agent", "{conv}", "claude-subscription"}, verb: "claude-subscription.agent", pathOnly: true},
	// Messaging.
	{method: http.MethodPost, segs: []string{"messages"}, verb: "message", describe: describeMessage},
	// Reply to a received message — `tclaude agent reply` / `inbox watch`,
	// which POST /v1/messages/{id}/reply (CLI/TUI only; the dashboard has
	// no reply path). Without this entry the single-segment "messages"
	// route above never matches the three-segment reply path, so replies
	// went unrecorded. The reply's recipient is not in the body (the daemon
	// derives it from the original message), so describeReply resolves it.
	{method: http.MethodPost, segs: []string{"messages", "{id}", "reply"}, verb: "reply", describe: describeReply},
	// Message deletions — we audit sends, so we audit deletions too (else
	// the trail can be erased untracked). DELETE /v1/messages/{id} is the
	// CLI/inbox-watch single-delete; POST /v1/inbox/prune is the CLI bulk
	// prune; the two /api/mailbox/* routes are the dashboard's operator-side
	// delete (a list of ids) and wipe (whole mailboxes by conv-id).
	{method: http.MethodDelete, segs: []string{"messages", "{id}"}, verb: "message.delete", describe: describeMessageDelete},
	{method: http.MethodDelete, segs: []string{"message-files"}, verb: "message-files.delete", pathOnly: true},
	{method: http.MethodPost, segs: []string{"inbox", "prune"}, verb: "inbox.prune", describe: describeInboxPrune},
	{method: http.MethodPost, segs: []string{"mailbox", "delete"}, verb: "message.delete", describe: describeMailboxDelete},
	{method: http.MethodPost, segs: []string{"mailbox", "wipe"}, verb: "mailbox.wipe", describe: describeMailboxWipe},

	// Self-lifecycle. The `tclaude agent {reincarnate,clone,rename,compact,
	// remote-control}` verbs hit /v1/whoami/{verb} when acting on SELF and
	// /v1/agent/{conv}/{verb} when acting on a peer (--target). Only the
	// latter is covered by the agent/{conv}/{verb} route below, so a
	// self-reincarnate/clone/rename went unaudited. describeWhoamiVerb gates
	// to the real lifecycle verbs (sibling /v1/whoami/{context,dir} are GET
	// reads, never audited) and the target stays blank — the actor column
	// already names the agent acting on itself.
	{segs: []string{"whoami", "{verb}"}, describe: describeWhoamiVerb},
	// A séance plan is a free read-like POST and remains outside the audit
	// allowlist. The /run child route is billable daemon-owned execution, so it
	// gets an explicit row; the handler supplies only predecessor + harness as
	// safe detail and never records the prompt or subprocess output.
	{method: http.MethodPost, segs: []string{"whoami", "seance", "run"}, verb: "seance"},
	{method: http.MethodPost, segs: []string{"whoami", "morph", "handoff"}, verb: "morph-handoff"},

	// Per-agent lifecycle verbs. The CLI is /v1/agent/{sel}/{verb}; the
	// dashboard is /api/agents/{conv}/{verb} (canonicalised agents→agent).
	{segs: []string{"agent", "{conv}", "{verb}"}, describe: describeAgentVerb},
	// Dashboard agent edit/delete with no verb segment.
	{method: http.MethodDelete, segs: []string{"agent", "{conv}"}, verb: "delete", describe: describeAgentTarget},

	// Spawn.
	{method: http.MethodPost, segs: []string{"groups", "{name}", "spawn"}, verb: "spawn", describe: describeSpawn},
	{method: http.MethodDelete, segs: []string{"spawn-queue", "{id}"}, verb: "spawn.queue.cancel"},
	// Re-applying an edited spawn profile can stop and resume the agent and
	// changes what it launches with: one row per agent.
	{method: http.MethodPost, segs: []string{"spawn-profiles", "{name}", "reapply"}, verb: "spawn-profile.reapply"},

	// Group lifecycle.
	{method: http.MethodPost, segs: []string{"groups"}, verb: "group.create", describe: describeGroupCreate},
	{method: http.MethodPost, segs: []string{"groups", "import"}, verb: "group.import"},
	{method: http.MethodDelete, segs: []string{"groups", "{name}"}, verb: "group.delete"},
	{method: http.MethodDelete, segs: []string{"drawing-boards", "{id}"}, verb: "drawing-board.delete"},
	{method: http.MethodPost, segs: []string{"drawing-boards", "{id}", "title"}, verb: "drawing-board.rename"},
	{method: http.MethodPost, segs: []string{"drawing-boards", "{id}", "group"}, verb: "drawing-board.move"},
	// Live pages: an agent showing or closing its own page (/v1/pages), and
	// the operator closing one from the dashboard (/api/pages/{id}).
	{method: http.MethodPost, segs: []string{"pages"}, verb: "page.show"},
	{method: http.MethodDelete, segs: []string{"pages", "{id}"}, verb: "page.close"},
	{method: http.MethodPost, segs: []string{"pages", "{id}", "reopen"}, verb: "page.reopen"},
	{method: http.MethodPost, segs: []string{"pages", "{id}", "delete"}, verb: "page.delete"},
	{method: http.MethodPost, segs: []string{"pages", "{id}", "reload"}, verb: "page.reload"},
	{method: http.MethodPost, segs: []string{"pages", "{id}", "title"}, verb: "page.rename"},
	{method: http.MethodPost, segs: []string{"pages", "{id}", "group"}, verb: "page.move"},
	// The operator sending marks on a page to its agent (/api/pages/{id}/marks).
	{method: http.MethodPost, segs: []string{"pages", "{id}", "marks"}, verb: "page.marks"},
	// An agent's page snapshot starts a browser on the host (/v1/pages/{name}/snapshot).
	{method: http.MethodPost, segs: []string{"pages", "{id}", "snapshot"}, verb: "page.snapshot"},
	{method: http.MethodPost, segs: []string{"pages", "{id}", "snapshot", "watch"}, verb: "page.snapshot.watch"},
	// An agent's live patches and evals change what the operator's open view
	// of its page shows, and an eval runs the agent's script there (tcl-14z3fq).
	{method: http.MethodPost, segs: []string{"pages", "{id}", "patches"}, verb: "page.patch"},
	{method: http.MethodDelete, segs: []string{"pages", "{id}", "patches"}, verb: "page.patch.reset"},
	{method: http.MethodPost, segs: []string{"pages", "{id}", "eval"}, verb: "page.eval"},
	{method: http.MethodPatch, segs: []string{"groups", "{name}"}, verb: "group.update"},
	{method: http.MethodPost, segs: []string{"groups", "{name}", "rename"}, verb: "group.rename", describe: describeNewName},
	{method: http.MethodPost, segs: []string{"groups", "{name}", "clone"}, verb: "group.clone"},
	{method: http.MethodPost, segs: []string{"groups", "{name}", "archive"}, verb: "group.archive"},
	{method: http.MethodPost, segs: []string{"groups", "{name}", "unarchive"}, verb: "group.unarchive"},
	{method: http.MethodPost, segs: []string{"groups", "{name}", "retire"}, verb: "group.retire"},
	{method: http.MethodPost, segs: []string{"groups", "{name}", "stand-down"}, verb: "group.stand-down"},
	{method: http.MethodPost, segs: []string{"groups", "{name}", "stop"}, verb: "group.stop"},
	{method: http.MethodPost, segs: []string{"groups", "{name}", "resume"}, verb: "group.resume"},
	// The handler adds the validated new URL (or "cleared") after a successful
	// write. Keeping this route describer-free avoids buffering or recording
	// arbitrary denied/invalid request bodies.
	{method: http.MethodPost, segs: []string{"groups", "{name}", "attachment"}, verb: "group.attachment"},
	// The chat (docs/chat-reference.md): the channel, never a post's text. What was read
	// (chat/read) is left out, like all reading.
	{method: http.MethodPost, segs: []string{"chat", "posts"}, verb: "chat.post"},
	{method: http.MethodPost, segs: []string{"chat", "skill"}, verb: "chat.skill.install"},
	{method: http.MethodPatch, segs: []string{"chat", "posts"}, verb: "chat.post.edit"},
	{method: http.MethodDelete, segs: []string{"chat", "posts"}, verb: "chat.post.delete"},
	{method: http.MethodPost, segs: []string{"chat", "reactions"}, verb: "chat.reaction.add"},
	{method: http.MethodDelete, segs: []string{"chat", "reactions"}, verb: "chat.reaction.remove"},
	{method: http.MethodPatch, segs: []string{"chat", "threads"}, verb: "chat.thread.state"},
	{method: http.MethodPost, segs: []string{"chat", "mutes"}, verb: "chat.mute"},
	{method: http.MethodDelete, segs: []string{"chat", "mutes"}, verb: "chat.unmute"},
	{method: http.MethodPost, segs: []string{"chat", "members"}, verb: "chat.member.add"},
	{method: http.MethodDelete, segs: []string{"chat", "members"}, verb: "chat.member.remove"},
	{method: http.MethodPost, segs: []string{"chat", "admins"}, verb: "chat.admin.add"},
	{method: http.MethodDelete, segs: []string{"chat", "admins"}, verb: "chat.admin.remove"},
	{method: http.MethodPost, segs: []string{"chat", "invitations"}, verb: "chat.invite"},
	{method: http.MethodDelete, segs: []string{"chat", "invitations"}, verb: "chat.invite.cancel"},
	{method: http.MethodPost, segs: []string{"chat", "invitations", "answer"}, verb: "chat.invite.answer"},
	{method: http.MethodPost, segs: []string{"chat", "channels"}, verb: "chat.channel.create"},
	{method: http.MethodPatch, segs: []string{"chat", "channels"}, verb: "chat.channel.edit"},

	// Group task board (docs/taskboard.md): every change, with the task id
	// and the group in the row.
	{method: http.MethodPost, segs: []string{"groups", "{name}", "taskboard", "tasks"}, verb: "taskboard.add"},
	{method: http.MethodPost, segs: []string{"groups", "{name}", "taskboard", "writers"}, verb: "taskboard.writers"},
	{method: http.MethodPut, segs: []string{"groups", "{name}", "taskboard", "options"}, verb: "taskboard.options"},
	{method: http.MethodPatch, segs: []string{"groups", "{name}", "taskboard", "options"}, verb: "taskboard.options"},
	{method: http.MethodPatch, segs: []string{"taskboard", "tasks", "{id}"}, verb: "taskboard.edit"},
	{method: http.MethodPost, segs: []string{"taskboard", "tasks", "{id}", "move"}, verb: "taskboard.move"},
	{method: http.MethodPost, segs: []string{"taskboard", "tasks", "{id}", "stage"}, verb: "taskboard.stage"},
	{method: http.MethodPost, segs: []string{"taskboard", "tasks", "{id}", "status"}, verb: "taskboard.status"},
	{method: http.MethodPost, segs: []string{"taskboard", "tasks", "{id}", "assign"}, verb: "taskboard.assign"},
	{method: http.MethodPost, segs: []string{"taskboard", "tasks", "{id}", "unassign"}, verb: "taskboard.unassign"},
	{method: http.MethodPost, segs: []string{"taskboard", "tasks", "{id}", "report"}, verb: "taskboard.report"},
	{method: http.MethodPost, segs: []string{"taskboard", "tasks", "{id}", "move-to-group"}, verb: "taskboard.move-to-group"},
	{method: http.MethodPost, segs: []string{"taskboard", "tasks", "{id}", "moved-away"}, verb: "taskboard.moved-away"},
	{method: http.MethodPost, segs: []string{"groups", "{name}", "taskboard", "transfer-in"}, verb: "taskboard.transfer-in"},

	// Membership + ownership.
	{method: http.MethodPost, segs: []string{"groups", "{name}", "members"}, verb: "member.add", describe: describeMemberTarget},
	{method: http.MethodDelete, segs: []string{"groups", "{name}", "members", "{conv}"}, verb: "member.remove", describe: describeAgentTarget},
	{method: http.MethodPatch, segs: []string{"groups", "{name}", "members", "{conv}"}, verb: "member.update", describe: describeAgentTarget},
	{method: http.MethodPost, segs: []string{"groups", "{name}", "owners"}, verb: "owner.add", describe: describeMemberTarget},
	{method: http.MethodDelete, segs: []string{"groups", "{name}", "owners", "{conv}"}, verb: "owner.remove", describe: describeAgentTarget},

	// Federation (human-only operator surface).
	{method: http.MethodPost, segs: []string{"federation", "config"}, verb: "federation.config"},
	{method: http.MethodPost, segs: []string{"federation", "peers", "trust"}, verb: "federation.trust"},
	{method: http.MethodPost, segs: []string{"federation", "peers", "untrust"}, verb: "federation.untrust"},
	{method: http.MethodPost, segs: []string{"federation", "send"}, verb: "federation.send"},
	{method: http.MethodPost, segs: []string{"federation", "notify"}, verb: "federation.notify"},
	{method: http.MethodPost, segs: []string{"federation", "spawn-requests"}, verb: "federation.spawn.request"},
	{method: http.MethodPost, segs: []string{"federation", "spawn-requests", "{id}", "approve"}, verb: "federation.spawn.approve"},
	{method: http.MethodPost, segs: []string{"federation", "spawn-requests", "{id}", "deny"}, verb: "federation.spawn.deny"},
	// Inter-group links.
	{method: http.MethodPost, segs: []string{"groups", "{name}", "links"}, verb: "link.add"},
	{method: http.MethodPatch, segs: []string{"groups", "{name}", "links", "{id}"}, verb: "link.update"},
	{method: http.MethodDelete, segs: []string{"groups", "{name}", "links", "{id}"}, verb: "link.delete"},

	// Cron.
	{method: http.MethodPost, segs: []string{"cron"}, verb: "cron.add", describe: describeCron},
	{method: http.MethodPatch, segs: []string{"cron", "{id}"}, verb: "cron.update"},
	{method: http.MethodDelete, segs: []string{"cron", "{id}"}, verb: "cron.delete"},

	// Permissions.
	{method: http.MethodPost, segs: []string{"permissions", "grant"}, verb: "permissions.grant", describe: describePerm},
	{method: http.MethodPost, segs: []string{"steward", "handover"}, verb: "steward.handover", describe: describeStewardHandover},
	{method: http.MethodPost, segs: []string{"steward", "step-down"}, verb: "steward.step-down", describe: describeStewardHandover},
	{method: http.MethodPost, segs: []string{"steward", "roster", "remove"}, verb: "steward.roster-remove", describe: describeStewardHandover},
	// The create and renew responses hold a credential, so neither side of
	// these is ever buffered.
	{method: http.MethodPost, segs: []string{"external-stewards"}, verb: "external-steward.create", pathOnly: true},
	{method: http.MethodPost, segs: []string{"external-stewards", "{name}", "renew"}, verb: "external-steward.renew", pathOnly: true},
	{method: http.MethodPost, segs: []string{"external-stewards", "{name}", "spawn"}, verb: "external-steward.spawn-pin"},
	{method: http.MethodPost, segs: []string{"external-stewards", "{name}", "revoke"}, verb: "external-steward.revoke", pathOnly: true},
	{method: http.MethodPut, segs: []string{"steward", "default-permissions"}, verb: "steward.default-permissions", describe: describeStewardDefaults},
	{method: http.MethodPost, segs: []string{"permissions", "deny"}, verb: "permissions.deny", describe: describePerm},
	{method: http.MethodPost, segs: []string{"permissions", "revoke"}, verb: "permissions.revoke", describe: describePerm},
	{method: http.MethodPost, segs: []string{"permissions"}, verb: "permissions.set", describe: describePermSet},
	{method: http.MethodPost, segs: []string{"permissions", "peer-reach"}, verb: "permissions.peer-reach", describe: describePeerReach},

	// The lock that holds a resource against agents' changes.
	{method: http.MethodPost, segs: []string{"resource-locks"}, verb: "resource.lock", describe: describeResourceLock},

	// Rights of agents and the operator's answers. What was approved is in the
	// detail, which the handler sets.
	{method: http.MethodPost, segs: []string{"access-requests", "{id}", "decision"}, verb: "access-request.decide", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "access-requests", "{id}", "decision"}, verb: "access-request.decide", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "peer-reach"}, verb: "permissions.peer-reach", describe: describePeerReach},
	{method: http.MethodDelete, segs: []string{"sudo"}, verb: "sudo.revoke", pathOnly: true},
	{method: http.MethodPost, segs: []string{"groups", "{name}", "members", "{conv}", "move"}, verb: "group.member.move", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"groups", "{name}", "kept-permissions", "{conv}"}, verb: "permissions.kept.drop", pathOnly: true},

	// What agents start with: a sandbox profile says what one reaches, a role
	// gives it rights, a spawn profile chooses both. A row has the name only.
	{method: http.MethodPost, segs: []string{"sandbox-profiles"}, verb: "sandbox-profile.create", describe: describeNamed("sandbox-profile")},
	{method: http.MethodPatch, segs: []string{"sandbox-profiles", "{profile}"}, verb: "sandbox-profile.update", pathOnly: true, target: "profile"},
	{method: http.MethodDelete, segs: []string{"sandbox-profiles", "{profile}"}, verb: "sandbox-profile.delete", pathOnly: true, target: "profile"},
	{method: http.MethodPost, segs: []string{"sandbox-profiles", "import"}, verb: "sandbox-profile.import", pathOnly: true},
	{method: http.MethodPost, segs: []string{"roles"}, verb: "role.create", describe: describeNamed("role")},
	{method: http.MethodPatch, segs: []string{"roles", "{role}"}, verb: "role.update", pathOnly: true, target: "role"},
	{method: http.MethodDelete, segs: []string{"roles", "{role}"}, verb: "role.delete", pathOnly: true, target: "role"},
	{method: http.MethodPost, segs: []string{"spawn-profiles"}, verb: "spawn-profile.create", describe: describeNamed("spawn-profile")},
	{method: http.MethodPatch, segs: []string{"spawn-profiles", "{profile}"}, verb: "spawn-profile.update", pathOnly: true, target: "profile"},
	{method: http.MethodDelete, segs: []string{"spawn-profiles", "{profile}"}, verb: "spawn-profile.delete", pathOnly: true, target: "profile"},
	{method: http.MethodPost, segs: []string{"spawn-profiles", "import"}, verb: "spawn-profile.import", pathOnly: true},
	{method: http.MethodPost, segs: []string{"spawn-profiles", "from-agent"}, verb: "spawn-profile.create", pathOnly: true},
	{method: http.MethodPost, segs: []string{"sandbox-profile-drafts", "{token}"}, verb: "sandbox-profile.draft", pathOnly: true},
	{method: http.MethodPost, segs: []string{"sandbox-profile-directories", "{action}"}, verb: "sandbox-profile.directories", pathOnly: true},
	{method: http.MethodPut, segs: []string{"sandbox-profile-default"}, verb: "sandbox-profile.default", describe: describeNamed("sandbox-profile")},
	{method: http.MethodDelete, segs: []string{"sandbox-profile-default"}, verb: "sandbox-profile.default.clear", pathOnly: true},
	{method: http.MethodPut, segs: []string{"spawn-profile-default"}, verb: "spawn-profile.default", describe: describeNamed("spawn-profile")},
	{method: http.MethodDelete, segs: []string{"spawn-profile-default"}, verb: "spawn-profile.default.clear", pathOnly: true},
	{method: http.MethodPut, segs: []string{"groups", "{name}", "sandbox-profile"}, verb: "sandbox-profile.group", describe: describeNamed("sandbox-profile")},
	{method: http.MethodDelete, segs: []string{"groups", "{name}", "sandbox-profile"}, verb: "sandbox-profile.group.clear", pathOnly: true},
	{method: http.MethodPut, segs: []string{"sandbox-impl-default"}, verb: "sandbox-implementation.default", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"sandbox-impl-default"}, verb: "sandbox-implementation.default.clear", pathOnly: true},
	{method: http.MethodPost, segs: []string{"harness-config-repairs"}, verb: "harness-config.repair", pathOnly: true},

	// Trust in linked machines and what they may do here.
	{method: http.MethodPost, segs: []string{"federation", "grants"}, verb: "federation.grant", pathOnly: true},
	{method: http.MethodPatch, segs: []string{"federation", "grants"}, verb: "federation.grant.expiry", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"federation", "grants"}, verb: "federation.grant.revoke", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "profiles"}, verb: "federation.profile.create", pathOnly: true},
	{method: http.MethodPut, segs: []string{"federation", "profiles", "{profile}"}, verb: "federation.profile.update", pathOnly: true, target: "profile"},
	{method: http.MethodDelete, segs: []string{"federation", "profiles", "{profile}"}, verb: "federation.profile.delete", pathOnly: true, target: "profile"},
	{method: http.MethodPost, segs: []string{"federation", "profiles", "{profile}", "apply"}, verb: "federation.profile.apply", pathOnly: true, target: "profile"},
	{method: http.MethodPost, segs: []string{"federation", "profiles", "{profile}", "offer"}, verb: "federation.profile.offer", pathOnly: true, target: "profile"},
	{method: http.MethodPut, segs: []string{"federation", "default-peer-profile"}, verb: "federation.profile.default", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "proposals"}, verb: "federation.proposal", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "proposals", "{id}", "decision"}, verb: "federation.proposal.decide", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "peers", "trust-request"}, verb: "federation.trust-request", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "peers", "trust-request", "dismiss"}, verb: "federation.trust-request.dismiss", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "peers", "agent-views"}, verb: "federation.peer.agent-views", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "peers", "human-chat"}, verb: "federation.peer.human-chat", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "viewers", "{id}", "kick"}, verb: "sessions.attach.kick", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "away"}, verb: "federation.away", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "return"}, verb: "federation.return", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "answer"}, verb: "federation.away.answer", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "nodes", "groups"}, verb: "node-group.create", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"federation", "nodes", "groups", "{node-group}"}, verb: "node-group.delete", pathOnly: true, target: "node-group"},
	{method: http.MethodPost, segs: []string{"federation", "nodes", "groups", "{node-group}", "members"}, verb: "node-group.member.add", pathOnly: true, target: "node-group"},
	{method: http.MethodDelete, segs: []string{"federation", "nodes", "groups", "{node-group}", "members"}, verb: "node-group.member.remove", pathOnly: true, target: "node-group"},
	{method: http.MethodPost, segs: []string{"federation", "boards"}, verb: "board.create", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"federation", "boards", "{board}"}, verb: "board.delete", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "boards", "join"}, verb: "board.join", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"federation", "boards", "{board}", "membership"}, verb: "board.leave", pathOnly: true},
	{method: http.MethodPut, segs: []string{"federation", "boards", "{board}", "members", "{instance}"}, verb: "board.member.set", pathOnly: true, target: "instance"},
	{method: http.MethodDelete, segs: []string{"federation", "boards", "{board}", "members", "{instance}"}, verb: "board.member.remove", pathOnly: true, target: "instance"},
	{method: http.MethodPost, segs: []string{"federation", "boards", "{board}", "invites"}, verb: "board.invite.create", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"federation", "boards", "{board}", "invites", "{token_id}"}, verb: "board.invite.revoke", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "boards", "{board}", "rotate-key"}, verb: "board.key.rotate", pathOnly: true},
	{method: http.MethodPut, segs: []string{"federation", "teleport"}, verb: "teleport.switch", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "move-agent"}, verb: "federation.move-agent", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "share-agent"}, verb: "federation.share-agent", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "agents", "{id}", "recall"}, verb: "teleport.recall", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "moves", "{id}", "abandon"}, verb: "federation.move.abandon", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "spawn-requests", "{id}", "abandon"}, verb: "federation.spawn.abandon", pathOnly: true},
	{method: http.MethodPost, segs: []string{"teleport", "recover"}, verb: "teleport.recover", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "join"}, verb: "federation.join", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "become-node"}, verb: "federation.become-node", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "identity", "rotate"}, verb: "federation.identity.rotate", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "identity", "recover"}, verb: "federation.identity.recover", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "identity", "recover-local"}, verb: "federation.identity.recover-local", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "identity", "revoke"}, verb: "federation.identity.revoke", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "hub", "claim"}, verb: "hub.claim", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "hub", "admins"}, verb: "hub.admin.add", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"federation", "hub", "admins", "{instance}"}, verb: "hub.admin.remove", pathOnly: true, target: "instance"},
	{method: http.MethodPost, segs: []string{"federation", "hub", "admissions"}, verb: "hub.admission.admit", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "hub", "admissions", "cleanup"}, verb: "hub.admission.cleanup", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"federation", "hub", "admissions", "{instance}"}, verb: "hub.admission.revoke", pathOnly: true, target: "instance"},
	{method: http.MethodPost, segs: []string{"federation", "hub", "invites"}, verb: "hub.invite.create", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"federation", "hub", "invites", "{token_hash}"}, verb: "hub.invite.revoke", pathOnly: true},
	{method: http.MethodPatch, segs: []string{"federation", "hub", "boards", "{board}"}, verb: "hub.board.update", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"federation", "hub", "boards", "{board}"}, verb: "hub.board.delete", pathOnly: true},
	{method: http.MethodPatch, segs: []string{"federation", "hub", "settings"}, verb: "hub.settings", pathOnly: true},
	{method: http.MethodPut, segs: []string{"federation", "hub", "spaces"}, verb: "hub.space.set", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "hub", "identity", "recover"}, verb: "hub.identity.recover", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "hub", "identity", "revoke-old"}, verb: "hub.identity.revoke-old", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "hub", "run"}, verb: "hub.run", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "hub", "update"}, verb: "hub.update", pathOnly: true},

	// The operator's logins and what is paid with them. No row names a secret.
	{method: http.MethodPost, segs: []string{"import", "reveal"}, verb: "import.reveal", pathOnly: true},
	{method: http.MethodPost, segs: []string{"harnesses", "credentials", "push"}, verb: "harness.credentials.push", pathOnly: true},
	{method: http.MethodPost, segs: []string{"harnesses", "credentials", "backup"}, verb: "harness.credentials.backup", pathOnly: true},
	{method: http.MethodPost, segs: []string{"harnesses", "credentials", "restore"}, verb: "harness.credentials.restore", pathOnly: true},
	{method: http.MethodPost, segs: []string{"harnesses", "credentials"}, verb: "harness.manage", pathOnly: true},
	{method: http.MethodPost, segs: []string{"harnesses", "operations"}, verb: "harness.manage", pathOnly: true},
	{method: http.MethodPut, segs: []string{"federation", "claude-subscription"}, verb: "claude-subscription.set", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"federation", "claude-subscription"}, verb: "claude-subscription.forget", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "models", "leases"}, verb: "models.lease.revoke", pathOnly: true},
	{method: http.MethodPost, segs: []string{"models", "leases"}, verb: "models.lease.revoke", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "models", "control"}, verb: "models.control", pathOnly: true},
	{method: http.MethodPost, segs: []string{"models", "control"}, verb: "models.control", pathOnly: true},
	{method: http.MethodPut, segs: []string{"federation", "models", "gateways", "{gateway}"}, verb: "models.gateway.set", pathOnly: true, target: "gateway"},
	{method: http.MethodDelete, segs: []string{"federation", "models", "gateways", "{gateway}"}, verb: "models.gateway.delete", pathOnly: true, target: "gateway"},
	{method: http.MethodPost, segs: []string{"federation", "models", "gateway-test"}, verb: "models.gateway.test", pathOnly: true},

	// What runs or stops programs on this machine or a linked one.
	{method: http.MethodPost, segs: []string{"node", "run"}, verb: "node.run", pathOnly: true},
	{method: http.MethodPut, segs: []string{"node", "run", "settings"}, verb: "node.run.settings", pathOnly: true},
	{method: http.MethodPost, segs: []string{"node", "update"}, verb: "node.update", pathOnly: true},
	{method: http.MethodPut, segs: []string{"node", "update", "settings"}, verb: "node.update.settings", pathOnly: true},
	{method: http.MethodPost, segs: []string{"node", "update-scripts"}, verb: "node.update-scripts", pathOnly: true},
	{method: http.MethodPost, segs: []string{"node", "service", "restart"}, verb: "node.service.restart", pathOnly: true},
	{method: http.MethodPost, segs: []string{"node", "service", "autostart"}, verb: "node.service.autostart", pathOnly: true},
	{method: http.MethodPut, segs: []string{"node", "service", "launch"}, verb: "node.service.launch", pathOnly: true},
	{method: http.MethodPost, segs: []string{"node", "launcher", "install"}, verb: "node.launcher.install", pathOnly: true},
	{method: http.MethodPost, segs: []string{"node", "launcher", "uninstall"}, verb: "node.launcher.uninstall", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "jobs"}, verb: "job.send", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "jobs", "{id}", "approve"}, verb: "job.approve", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "jobs", "{id}", "cancel"}, verb: "job.cancel", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "jobs", "{id}", "retry"}, verb: "job.retry", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "jobs", "{id}", "acknowledge-stopped"}, verb: "job.acknowledge-stopped", pathOnly: true},
	{method: http.MethodPost, segs: []string{"plugins"}, verb: "plugin.create", pathOnly: true},
	{method: http.MethodPost, segs: []string{"plugins", "check"}, verb: "plugin.check", pathOnly: true},
	{method: http.MethodPut, segs: []string{"plugins", "{plugin}"}, verb: "plugin.update", pathOnly: true, target: "plugin"},
	{method: http.MethodDelete, segs: []string{"plugins", "{plugin}"}, verb: "plugin.delete", pathOnly: true, target: "plugin"},
	{method: http.MethodPost, segs: []string{"plugins", "{plugin}", "activate"}, verb: "plugin.activate", pathOnly: true, target: "plugin"},
	{method: http.MethodPost, segs: []string{"plugins", "{plugin}", "deactivate"}, verb: "plugin.deactivate", pathOnly: true, target: "plugin"},
	{method: http.MethodPost, segs: []string{"plugins", "{plugin}", "check"}, verb: "plugin.check", pathOnly: true, target: "plugin"},
	{method: http.MethodPost, segs: []string{"plugins", "{plugin}", "steps", "{idx}", "run"}, verb: "plugin.step.run", pathOnly: true, target: "plugin"},
	{method: http.MethodPost, segs: []string{"plugins", "{plugin}", "steps", "{idx}", "stop"}, verb: "plugin.step.stop", pathOnly: true, target: "plugin"},
	{method: http.MethodPost, segs: []string{"templates", "{template}", "deploy"}, verb: "template.deploy", pathOnly: true, target: "template"},
	{method: http.MethodPost, segs: []string{"snapshots", "{snapshot}", "spawn"}, verb: "snapshot.spawn", pathOnly: true, target: "snapshot"},
	{method: http.MethodPost, segs: []string{"scribe"}, verb: "steward.summon", pathOnly: true},
	{method: http.MethodPost, segs: []string{"queued-spawns"}, verb: "spawn.queue.add", pathOnly: true},
	{method: http.MethodPut, segs: []string{"queued-spawns", "{id}"}, verb: "spawn.queue.update", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"queued-spawns", "{id}"}, verb: "spawn.queue.cancel", pathOnly: true},
	{method: http.MethodPost, segs: []string{"git-repositories"}, verb: "repository.update", pathOnly: true},
	{method: http.MethodPost, segs: []string{"git-repositories", "batch"}, verb: "repository.update", pathOnly: true},
	{method: http.MethodPost, segs: []string{"worktrees"}, verb: "worktree.create", pathOnly: true},
	{method: http.MethodPost, segs: []string{"worktrees", "cleanup"}, verb: "worktree.cleanup", pathOnly: true},
	{method: http.MethodPost, segs: []string{"cleanup", "group"}, verb: "agents.cleanup", pathOnly: true},
	{method: http.MethodPost, segs: []string{"cleanup", "agents"}, verb: "agents.cleanup", pathOnly: true},
	{method: http.MethodPost, segs: []string{"background-terminals", "kill"}, verb: "terminal.kill", pathOnly: true},
	{method: http.MethodPost, segs: []string{"shells", "kill"}, verb: "terminal.kill", pathOnly: true},

	// More about agents, and what they leave behind.
	{method: http.MethodPost, segs: []string{"agent", "aliases"}, verb: "alias.set", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"agent-generations", "{conv}"}, verb: "agent.generation.delete", pathOnly: true},
	{method: http.MethodPost, segs: []string{"pending", "delete", "{label}"}, verb: "spawn.pending.delete", pathOnly: true, target: "label"},
	{method: http.MethodDelete, segs: []string{"export-jobs", "{id}"}, verb: "export.delete", pathOnly: true},
	{method: http.MethodPost, segs: []string{"export-jobs", "{id}", "artifact"}, verb: "export.submit", pathOnly: true},
	{method: http.MethodPost, segs: []string{"whoami", "dir", "repair"}, verb: "directory.repair", pathOnly: true},
	{method: http.MethodPost, segs: []string{"whoami", "teleport", "report"}, verb: "teleport.report", pathOnly: true},
	{method: http.MethodPost, segs: []string{"agent-bundle", "import"}, verb: "agent-bundle.import", pathOnly: true},
	{method: http.MethodPost, segs: []string{"orphaned-dependents"}, verb: "dependents.cleanup", pathOnly: true},
	{method: http.MethodPost, segs: []string{"term", "{conv}"}, verb: "terminal.open", pathOnly: true},

	// Groups.
	{method: http.MethodPost, segs: []string{"groups", "{name}", "process", "advance"}, verb: "group.process.advance", pathOnly: true},
	{method: http.MethodPost, segs: []string{"groups", "{name}", "rebrief"}, verb: "group.rebrief", pathOnly: true},
	{method: http.MethodPut, segs: []string{"groups", "{name}", "parent"}, verb: "group.parent", pathOnly: true},
	{method: http.MethodPut, segs: []string{"groups", "{name}", "spawn-harness-policy"}, verb: "spawn-harness-policy.group", pathOnly: true},
	{method: http.MethodPut, segs: []string{"spawn-harness-policy"}, verb: "spawn-harness-policy.default", pathOnly: true},
	{method: http.MethodPut, segs: []string{"relaunch-policy"}, verb: "relaunch-policy", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"groups", "{name}", "resources", "{id}"}, verb: "group.resource.delete", pathOnly: true},

	// Task board. A board keeps its own history of who did what to a task,
	// longer than this trail does, so only a refused try is recorded here.
	{method: http.MethodPost, segs: []string{"groups", "{name}", "taskboard", "columns"}, verb: "taskboard.column.add", pathOnly: true},
	{method: http.MethodPatch, segs: []string{"groups", "{name}", "taskboard", "columns", "{column}"}, verb: "taskboard.column.update", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"groups", "{name}", "taskboard", "columns", "{column}"}, verb: "taskboard.column.remove", pathOnly: true},
	{method: http.MethodPost, segs: []string{"groups", "{name}", "taskboard", "columns", "{column}", "state"}, verb: "taskboard.column.state", pathOnly: true},
	{method: http.MethodPost, segs: []string{"groups", "{name}", "taskboard", "ask"}, verb: "taskboard.ask", pathOnly: true},
	{method: http.MethodPost, segs: []string{"groups", "{name}", "taskboard", "archive-closed"}, verb: "taskboard.archive", pathOnly: true, refusedOnly: true},
	{method: http.MethodPost, segs: []string{"groups", "{name}", "taskboard", "archive-done"}, verb: "taskboard.archive", pathOnly: true, refusedOnly: true},
	{method: http.MethodPost, segs: []string{"taskboard", "tasks", "{id}", "archive"}, verb: "taskboard.archive", pathOnly: true, refusedOnly: true},
	{method: http.MethodPost, segs: []string{"taskboard", "tasks", "{id}", "unarchive"}, verb: "taskboard.unarchive", pathOnly: true, refusedOnly: true},
	{method: http.MethodPost, segs: []string{"taskboard", "tasks", "{id}", "start"}, verb: "taskboard.start", pathOnly: true, refusedOnly: true},
	{method: http.MethodPost, segs: []string{"taskboard", "tasks", "{id}", "reopen"}, verb: "taskboard.reopen", pathOnly: true, refusedOnly: true},
	{method: http.MethodPost, segs: []string{"taskboard", "tasks", "{id}", "comments"}, verb: "taskboard.comment", pathOnly: true, refusedOnly: true},
	{method: http.MethodPatch, segs: []string{"taskboard", "tasks", "{id}", "comments", "{cid}"}, verb: "taskboard.comment.edit", pathOnly: true, refusedOnly: true},
	{method: http.MethodDelete, segs: []string{"taskboard", "tasks", "{id}", "comments", "{cid}"}, verb: "taskboard.comment.delete", pathOnly: true, refusedOnly: true},
	{method: http.MethodPost, segs: []string{"taskboard", "tasks", "{id}", "attachments"}, verb: "taskboard.attach", pathOnly: true, refusedOnly: true},
	{method: http.MethodDelete, segs: []string{"taskboard", "tasks", "{id}", "attachments", "{aid}"}, verb: "taskboard.detach", pathOnly: true, refusedOnly: true},
	{method: http.MethodPost, segs: []string{"taskboard", "tasks", "{id}", "drawings"}, verb: "taskboard.attach", pathOnly: true, refusedOnly: true},
	{method: http.MethodPost, segs: []string{"taskboard", "tasks", "{id}", "questions"}, verb: "taskboard.question", pathOnly: true, refusedOnly: true},
	{method: http.MethodPost, segs: []string{"taskboard", "tasks", "{id}", "questions", "{n}", "answer"}, verb: "taskboard.answer", pathOnly: true, refusedOnly: true},
	{method: http.MethodPost, segs: []string{"taskboard", "tasks", "{id}", "questions", "{n}", "dismiss"}, verb: "taskboard.dismiss", pathOnly: true, refusedOnly: true},
	{method: http.MethodPost, segs: []string{"taskboard", "tasks", "{id}", "answer"}, verb: "taskboard.answer", pathOnly: true, refusedOnly: true},
	{method: http.MethodPost, segs: []string{"taskboard", "tasks", "{id}", "dismiss"}, verb: "taskboard.dismiss", pathOnly: true, refusedOnly: true},

	// What runs on a schedule or on an event.
	{method: http.MethodPost, segs: []string{"cron", "{id}", "enable"}, verb: "cron.enable", pathOnly: true},
	{method: http.MethodPost, segs: []string{"cron", "{id}", "disable"}, verb: "cron.disable", pathOnly: true},
	{method: http.MethodPost, segs: []string{"cron", "{id}", "run-now"}, verb: "cron.run-now", pathOnly: true},
	{method: http.MethodPost, segs: []string{"triggers"}, verb: "trigger.create", describe: describeNamed("trigger")},
	{method: http.MethodPatch, segs: []string{"triggers", "{id}"}, verb: "trigger.update", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"triggers", "{id}"}, verb: "trigger.delete", pathOnly: true},
	{method: http.MethodPost, segs: []string{"triggers", "{id}", "enable"}, verb: "trigger.enable", pathOnly: true},
	{method: http.MethodPost, segs: []string{"triggers", "{id}", "disable"}, verb: "trigger.disable", pathOnly: true},
	{method: http.MethodPost, segs: []string{"standing-orders"}, verb: "standing-order.create", describe: describeNamed("standing-order")},
	{method: http.MethodPatch, segs: []string{"standing-orders", "{id}"}, verb: "standing-order.update", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"standing-orders", "{id}"}, verb: "standing-order.delete", pathOnly: true},
	{method: http.MethodPost, segs: []string{"standing-orders", "{id}", "enable"}, verb: "standing-order.enable", pathOnly: true},
	{method: http.MethodPost, segs: []string{"standing-orders", "{id}", "disable"}, verb: "standing-order.disable", pathOnly: true},
	{method: http.MethodPost, segs: []string{"groups", "{name}", "standing-orders", "{id}"}, verb: "standing-order.group.add", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"groups", "{name}", "standing-orders", "{id}"}, verb: "standing-order.group.remove", pathOnly: true},

	// The library: templates, prompts, processes, snapshots, wheels.
	{method: http.MethodPost, segs: []string{"templates"}, verb: "template.create", describe: describeNamed("template")},
	{method: http.MethodPatch, segs: []string{"templates", "{template}"}, verb: "template.update", pathOnly: true, target: "template"},
	{method: http.MethodDelete, segs: []string{"templates", "{template}"}, verb: "template.delete", pathOnly: true, target: "template"},
	{method: http.MethodPost, segs: []string{"templates", "from-group"}, verb: "template.from-group", pathOnly: true},
	{method: http.MethodPost, segs: []string{"templates", "import"}, verb: "template.import", pathOnly: true},
	{method: http.MethodPost, segs: []string{"saved-prompts"}, verb: "saved-prompt.create", describe: describeNamed("saved-prompt")},
	{method: http.MethodPatch, segs: []string{"saved-prompts", "{prompt}"}, verb: "saved-prompt.update", pathOnly: true, target: "prompt"},
	{method: http.MethodDelete, segs: []string{"saved-prompts", "{prompt}"}, verb: "saved-prompt.delete", pathOnly: true, target: "prompt"},
	{method: http.MethodPost, segs: []string{"snapshots"}, verb: "snapshot.create", describe: describeNamed("snapshot")},
	{method: http.MethodPost, segs: []string{"snapshots", "prune"}, verb: "snapshot.prune", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"snapshots", "{snapshot}"}, verb: "snapshot.delete", pathOnly: true, target: "snapshot"},
	{method: http.MethodPost, segs: []string{"starters", "{starter}", "install"}, verb: "starter.install", pathOnly: true, target: "starter"},
	{method: http.MethodPost, segs: []string{"instructions", "{kind}"}, verb: "instruction.save", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"instructions", "{kind}"}, verb: "instruction.delete", pathOnly: true},
	{method: http.MethodPost, segs: []string{"library", "rename"}, verb: "library.rename", pathOnly: true},
	{method: http.MethodPost, segs: []string{"config-bundle", "import"}, verb: "config-bundle.import", pathOnly: true},
	{method: http.MethodPost, segs: []string{"knowledge", "source"}, verb: "knowledge.source", pathOnly: true},
	{method: http.MethodPost, segs: []string{"process", "templates"}, verb: "process.template.save", pathOnly: true},
	{method: http.MethodPost, segs: []string{"process", "templates", "{template}"}, verb: "process.template.save", pathOnly: true, target: "template"},
	{method: http.MethodPost, segs: []string{"process", "templates", "{template}", "listing"}, verb: "process.template.listing", pathOnly: true, target: "template"},
	{method: http.MethodPost, segs: []string{"process", "import"}, verb: "process.template.import", pathOnly: true},
	{method: http.MethodPost, segs: []string{"process", "builtins", "{builtin}", "use"}, verb: "process.builtin.use", pathOnly: true, target: "builtin"},
	{method: http.MethodPost, segs: []string{"process", "groups", "{name}", "processes"}, verb: "process.group.pin", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"process", "groups", "{name}", "processes", "{template}"}, verb: "process.group.unpin", pathOnly: true, target: "template"},
	{method: http.MethodPost, segs: []string{"process", "snippets"}, verb: "process.snippet.create", describe: describeNamed("snippet")},
	{method: http.MethodPatch, segs: []string{"process", "snippets", "{id}"}, verb: "process.snippet.rename", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"process", "snippets", "{id}"}, verb: "process.snippet.delete", pathOnly: true},
	{method: http.MethodPost, segs: []string{"drawing-boards"}, verb: "drawing-board.create", pathOnly: true},
	{method: http.MethodPost, segs: []string{"drawing-boards", "{id}", "copy"}, verb: "drawing-board.copy", pathOnly: true},
	{method: http.MethodPost, segs: []string{"drawing-boards", "{id}", "participants"}, verb: "drawing-board.participants", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"drawing-boards", "{id}", "sessions"}, verb: "drawing-board.sessions.end", pathOnly: true},
	{method: http.MethodPost, segs: []string{"wheels"}, verb: "wheel.create", describe: describeNamed("wheel")},
	{method: http.MethodPatch, segs: []string{"wheels", "{id}"}, verb: "wheel.update", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"wheels", "{id}"}, verb: "wheel.delete", pathOnly: true},
	{method: http.MethodPost, segs: []string{"wheels", "{id}", "entries"}, verb: "wheel.entry.add", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"wheels", "{id}", "entries", "{entry}"}, verb: "wheel.entry.remove", pathOnly: true},
	{method: http.MethodPost, segs: []string{"wheels", "{id}", "draw"}, verb: "wheel.draw", pathOnly: true, refusedOnly: true},

	// Settings and limits of this machine.
	{method: http.MethodPost, segs: []string{"config"}, verb: "config.save", pathOnly: true},
	{method: http.MethodPatch, segs: []string{"config"}, verb: "config.save", pathOnly: true},
	{method: http.MethodPut, segs: []string{"claude-settings", "default-model"}, verb: "claude-settings.default-model", pathOnly: true},
	{method: http.MethodPost, segs: []string{"notifications"}, verb: "config.notifications", pathOnly: true},
	{method: http.MethodPost, segs: []string{"open-prs", "tracked-authors"}, verb: "config.tracked-authors", pathOnly: true},
	{method: http.MethodPost, segs: []string{"usage", "limits"}, verb: "usage.limit.create", pathOnly: true},
	{method: http.MethodPut, segs: []string{"usage", "limits", "{id}"}, verb: "usage.limit.update", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"usage", "limits", "{id}"}, verb: "usage.limit.delete", pathOnly: true},
	{method: http.MethodPost, segs: []string{"usage", "fleet-limits"}, verb: "usage.fleet-limit.create", pathOnly: true},
	{method: http.MethodPut, segs: []string{"usage", "fleet-limits", "{id}"}, verb: "usage.fleet-limit.update", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"usage", "fleet-limits", "{id}"}, verb: "usage.fleet-limit.delete", pathOnly: true},
	{method: http.MethodPost, segs: []string{"usage", "profiles"}, verb: "usage.profile.create", describe: describeNamed("usage-profile")},
	{method: http.MethodPut, segs: []string{"usage", "profiles", "{ref}"}, verb: "usage.profile.update", pathOnly: true, target: "ref"},
	{method: http.MethodDelete, segs: []string{"usage", "profiles", "{ref}"}, verb: "usage.profile.delete", pathOnly: true, target: "ref"},
	{method: http.MethodPut, segs: []string{"usage", "assignments"}, verb: "usage.assignments", pathOnly: true},
	{method: http.MethodPost, segs: []string{"usage", "agents", "{conv}", "adjust"}, verb: "usage.adjust", pathOnly: true},
	{method: http.MethodPost, segs: []string{"push", "config"}, verb: "push.config", pathOnly: true},
	{method: http.MethodPost, segs: []string{"push", "devices"}, verb: "push.device.add", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"push", "devices", "{id}"}, verb: "push.device.remove", pathOnly: true},
	{method: http.MethodPost, segs: []string{"push", "key"}, verb: "push.key", pathOnly: true},
	{method: http.MethodPost, segs: []string{"push", "reset-keys"}, verb: "push.key.reset", pathOnly: true},
	{method: http.MethodPost, segs: []string{"profiles"}, verb: "profiling.start", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"profiles", "{id}"}, verb: "profiling.delete", pathOnly: true},
	{method: http.MethodPost, segs: []string{"profiles", "{id}", "share"}, verb: "profiling.share", pathOnly: true},
	{method: http.MethodPost, segs: []string{"create-directory"}, verb: "directory.create", pathOnly: true},
	{method: http.MethodPost, segs: []string{"rename-directory"}, verb: "directory.rename", pathOnly: true},
	{method: http.MethodPost, segs: []string{"delete-directory"}, verb: "directory.delete", pathOnly: true},
	{method: http.MethodPost, segs: []string{"worktrees", "prepare"}, verb: "worktree.create", pathOnly: true},
	{method: http.MethodPost, segs: []string{"worktrees", "discard"}, verb: "worktree.discard", pathOnly: true},

	// The operator's inbox.
	{method: http.MethodPost, segs: []string{"human-messages", "clear"}, verb: "human-messages.clear", pathOnly: true},
	{method: http.MethodPost, segs: []string{"human-messages", "delete"}, verb: "human-messages.delete", pathOnly: true},
	{method: http.MethodPost, segs: []string{"human-messages", "reply"}, verb: "human-messages.reply", pathOnly: true},
	{method: http.MethodPost, segs: []string{"human-messages", "dismiss"}, verb: "decision.dismiss", pathOnly: true},
	{method: http.MethodPost, segs: []string{"notify-human", "dismiss"}, verb: "decision.dismiss", pathOnly: true},
	{method: http.MethodPost, segs: []string{"broker-refusals", "dismiss"}, verb: "broker-refusals.dismiss", pathOnly: true},

	// Ports of agents that others reach.
	{method: http.MethodPost, segs: []string{"routes"}, verb: "route.publish", pathOnly: true},
	{method: http.MethodPost, segs: []string{"routes", "publish"}, verb: "route.publish", pathOnly: true},
	{method: http.MethodPost, segs: []string{"routes", "open"}, verb: "route.open", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"routes", "{route}"}, verb: "route.withdraw", pathOnly: true},
	{method: http.MethodPost, segs: []string{"routes", "{route}"}, pathOnly: true, describe: describeRouteOpen},
	{method: http.MethodPost, segs: []string{"routes", "{route}", "host"}, verb: "route.host.open", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"routes", "host", "{lease}"}, verb: "route.host.close", pathOnly: true},
	{method: http.MethodPost, segs: []string{"routes", "{route}", "{action}"}, pathOnly: true, describe: describeRouteAction},
	{method: http.MethodPost, segs: []string{"federation", "routes", "open"}, verb: "route.open", pathOnly: true},

	// Linked machines, and copies kept on them.
	{method: http.MethodPost, segs: []string{"federation", "repos"}, verb: "federation.repo.set", pathOnly: true},
	{method: http.MethodPut, segs: []string{"federation", "repos", "{repo}"}, verb: "federation.repo.set", pathOnly: true, target: "repo"},
	{method: http.MethodDelete, segs: []string{"federation", "repos", "{repo}"}, verb: "federation.repo.disable", pathOnly: true, target: "repo"},
	{method: http.MethodPost, segs: []string{"federation", "node-labels"}, verb: "federation.node-labels", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "nodes", "health"}, verb: "federation.health.config", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "nodes", "health", "presence"}, verb: "federation.health.presence", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "nodes", "health", "silence"}, verb: "federation.health.silence", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "offer-config"}, verb: "federation.offer-config", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "bundle-offers", "{id}", "fetch"}, verb: "federation.bundle.fetch", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "bundle-offers", "{id}", "import"}, verb: "federation.bundle.import", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "bundle-offers", "{id}", "decline"}, verb: "federation.bundle.decline", pathOnly: true},
	{method: http.MethodPut, segs: []string{"federation", "boards", "updates"}, verb: "board.updates", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "boards", "{board}", "items"}, verb: "board.item.publish", pathOnly: true},
	{method: http.MethodPut, segs: []string{"federation", "boards", "{board}", "items", "{item}", "pin"}, verb: "board.item.pin", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "boards", "{board}", "items", "{item}", "versions", "{version}", "fetch"}, verb: "board.item.fetch", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "boards", "{board}", "items", "{item}", "versions", "{version}", "import"}, verb: "board.item.import", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "boards", "{board}", "snapshots"}, verb: "board.snapshot.publish", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"federation", "boards", "{board}", "snapshots", "{item}", "{version}"}, verb: "board.snapshot.delete", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "boards", "{board}", "snapshots", "{item}", "{version}", "fetch"}, verb: "board.snapshot.fetch", pathOnly: true},
	{method: http.MethodPost, segs: []string{"federation", "boards", "{board}", "snapshots", "{item}", "{version}", "import"}, verb: "board.snapshot.import", pathOnly: true},
	{method: http.MethodPost, segs: []string{"resilience", "policies"}, verb: "resilience.policy.set", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"resilience", "policies", "{id}"}, verb: "resilience.policy.remove", pathOnly: true},
	{method: http.MethodPost, segs: []string{"resilience", "policies", "{id}", "run"}, verb: "resilience.policy.run", pathOnly: true},
	{method: http.MethodDelete, segs: []string{"resilience", "held", "{peer}"}, verb: "resilience.held.remove", pathOnly: true},
	{method: http.MethodPost, segs: []string{"resilience", "held", "{peer}", "{offer}", "import"}, verb: "resilience.recover", pathOnly: true},
	{method: http.MethodPost, segs: []string{"resilience", "recalls"}, verb: "resilience.recall", pathOnly: true},
	{method: http.MethodPost, segs: []string{"resilience", "recalls", "{id}", "import"}, verb: "resilience.recover", pathOnly: true},
	{method: http.MethodPost, segs: []string{"paf", "consent"}, verb: "paf.consent", pathOnly: true},
	{method: http.MethodPost, segs: []string{"paf", "publish"}, verb: "paf.publish", pathOnly: true},

	// Sudo (time-bounded elevation).
	{method: http.MethodPost, segs: []string{"sudo"}, verb: "sudo.grant", describe: describeSudo},
	{method: http.MethodPost, segs: []string{"sudo", "{id}", "extend"}, verb: "sudo.extend"},
	{method: http.MethodDelete, segs: []string{"sudo", "{id}"}, verb: "sudo.revoke"},

	// Human notification channel.
	{method: http.MethodPost, segs: []string{"notify-human"}, verb: "notify-human", describe: describeNotifyHuman},
	// Binary attachment bodies must not be buffered by the audit layer. Their
	// message metadata is persisted on the resulting human_messages row.
	{method: http.MethodPost, segs: []string{"notify-human", "attachment"}, verb: "notify-human.attach"},

	// The operator clicking a notification's action link.
	{method: http.MethodPost, segs: []string{"human-messages", "action"}, verb: "human-message.action"},

	// Human clipboard write. The detail records only the byte count, never
	// the copied text — clipboard content is often sensitive (a secret, a
	// password) and must not land in the audit log.
	{method: http.MethodPost, segs: []string{"clipboard"}, verb: "clipboard", describe: describeClipboard},

	// Group templates: instantiating one spawns a whole group of agents —
	// a real coordination action — so it's audited (the CLI and dashboard
	// both POST /…/templates/{name}/instantiate). Template authoring
	// (create/update/delete/from-group) is config-shaped and left out.
	{method: http.MethodPost, segs: []string{"templates", "{name}", "instantiate"}, verb: "template.instantiate", describe: describeTemplateInstantiate},
	// Reinforce (JOH-376) spawns a template's roster INTO an existing group — a
	// real coordination action against an existing team, so it is audited too.
	{method: http.MethodPost, segs: []string{"templates", "{name}", "reinforce"}, verb: "template.reinforce", describe: describeTemplateInstantiate},

	// Template deletion is the most destructive operation on this surface: it
	// discards every version, the editor source, and the authorship trail for an
	// id, irreversibly. No describer is needed — the path already carries the id,
	// and the request has no body.
	{method: http.MethodDelete, segs: []string{"process", "templates", "{id}"}, verb: "process.template.delete"},
	{method: http.MethodPost, segs: []string{"process", "runs"}, verb: "process.run.create"},
	{method: http.MethodPost, segs: []string{"process", "runs", "{id}", "resume"}, verb: "process.run.resume"},
	{method: http.MethodPost, segs: []string{"process", "runs", "{id}", "reissue"}, verb: "process.run.reissue"},
	{method: http.MethodPost, segs: []string{"process", "runs", "{id}", "record-outcome"}, verb: "process.run.record-outcome"},
	{method: http.MethodPost, segs: []string{"process", "runs", "{id}", "nodes", "{node}", "assign"}, verb: "process.run.assign"},
	// Steering a run. The handlers add the run and the node; a decision's note
	// and a concern's text are never in the row.
	{method: http.MethodPost, segs: []string{"process", "runs", "{id}", "pause"}, verb: "process.run.pause", pathOnly: true},
	{method: http.MethodPost, segs: []string{"process", "runs", "{id}", "decide"}, verb: "process.run.decide", pathOnly: true},
	{method: http.MethodPost, segs: []string{"process", "runs", "{id}", "cancel"}, verb: "process.run.cancel", pathOnly: true},
	{method: http.MethodPost, segs: []string{"process", "runs", "{id}", "block"}, verb: "process.run.block", pathOnly: true},
	{method: http.MethodPost, segs: []string{"process", "runs", "{id}", "resolve-blocked"}, verb: "process.run.resolve-blocked", pathOnly: true},
	{method: http.MethodPost, segs: []string{"process", "runs", "{id}", "skip-wait"}, verb: "process.run.skip-wait", pathOnly: true},
	{method: http.MethodPost, segs: []string{"process", "runs", "{id}", "check-now"}, verb: "process.run.check-now", pathOnly: true},
	{method: http.MethodPost, segs: []string{"process", "runs", "{id}", "send-back"}, verb: "process.run.send-back", pathOnly: true},
	{method: http.MethodPost, segs: []string{"process", "runs", "{id}", "amendments"}, verb: "process.run.amend", pathOnly: true},
	{method: http.MethodPost, segs: []string{"process", "runs", "{id}", "amendments", "{amendment}", "save-back"}, verb: "process.run.amend.save-back", pathOnly: true},
	{method: http.MethodPost, segs: []string{"process", "runs", "{id}", "concerns"}, verb: "process.run.concern", pathOnly: true},
	{method: http.MethodPost, segs: []string{"process", "runs", "{id}", "concerns", "{concern}", "answer"}, verb: "process.run.concern.answer", pathOnly: true},
	{method: http.MethodPost, segs: []string{"process", "runs", "{id}", "overseer"}, verb: "process.run.overseer", pathOnly: true},
	{method: http.MethodPost, segs: []string{"process", "runs", "{id}", "rescope"}, verb: "process.run.rescope", pathOnly: true},
	{method: http.MethodPost, segs: []string{"process", "report"}, verb: "process.report"},

	// Remote-access administration (dashboard, cert-admin gated). Issuing a
	// client cert / adding SAN hosts / (re)running setup are security-
	// relevant admin actions worth a trail. Describers capture only safe
	// fields — passphrases and p12 passwords are NEVER recorded.
	{method: http.MethodPost, segs: []string{"remote-access", "add-client"}, verb: "remote-access.add-client", describe: describeRemoteAccessClient},
	{method: http.MethodPost, segs: []string{"remote-access", "add-hosts"}, verb: "remote-access.add-hosts", describe: describeRemoteAccessHosts},
	{method: http.MethodPost, segs: []string{"remote-access", "setup"}, verb: "remote-access.setup", describe: describeRemoteAccessSetup},

	// Releasing an AWB pickup process from its issue (`tclaude pickup
	// reset`). The handler records the process and the released dispatch.
	{method: http.MethodPost, segs: []string{"pickup", "{process}", "reset"}, verb: "pickup.reset"},

	// Agent power control (dashboard): shutting down / powering on a group
	// or all agents is a fleet-wide state change.
	{method: http.MethodPost, segs: []string{"shutdown"}, verb: "power.shutdown", describe: describePower},
	{method: http.MethodPost, segs: []string{"power-on"}, verb: "power.on", describe: describePower},
	{method: http.MethodPost, segs: []string{"groups", "{name}", "shutdown"}, verb: "power.shutdown"},
	{method: http.MethodPost, segs: []string{"groups", "{name}", "power-on"}, verb: "power.on"},

	// Git-remote / GitHub proxy. Every one of these spends the OPERATOR'S
	// credential against a remote host, so all of them are audited —
	// including the reads, which is why they are POSTs (the middleware
	// records mutating methods only). The handlers add the safe detail after
	// the fact via setAuditDetail: remote, ref, and exit code. No describer
	// reads the body, so a PR title or comment never enters the trail.
	{method: http.MethodPost, segs: []string{"http", "request"}, verb: "http.request", pathOnly: true},
	{method: http.MethodPost, segs: []string{"git", "{verb}"}, describe: describeGitProxy},
	{method: http.MethodPost, segs: []string{"github", "{resource}", "{action}"}, describe: describeGitHubProxy},
	{method: http.MethodPost, segs: []string{"gitlab", "{resource}", "{action}"}, describe: describeGitLabProxy, pathOnly: true},
	// Two shapes, because `whoami` has no resource to name. The one-segment
	// route is matched first; a two-segment path falls through to the second.
	{method: http.MethodPost, segs: []string{"linear", "{verb}"}, describe: describeLinearProxy},
	{method: http.MethodPost, segs: []string{"linear", "{resource}", "{action}"}, describe: describeLinearProxyResource},
	{method: http.MethodPost, segs: []string{"awb", "{verb}"},
		describe: describeAWBProxy, pathOnly: true},
	{method: http.MethodPost, segs: []string{"awb", "{resource}", "{action}"},
		describe: describeAWBProxyResource, pathOnly: true},
}

// auditedGitProxyVerbs / auditedGitHubProxyVerbs gate the path captures to the
// operations that actually have a handler (serve.go). The route patterns are
// wildcards, so without this any POST under /v1/git/<seg> — including the 404s
// — would write its own arbitrary string into the verb column, which is enough
// to make later filtering by verb unreliable. Same approach as
// describeWhoamiVerb; an unclassified row is dropped by recordAuditRow.
var (
	auditedGitProxyVerbs = map[string]bool{
		"ls-remote": true,
		"fetch":     true,
		"push":      true,
	}
	// auditedGitHubProxyVerbs must name EVERY /v1/github/{resource}/{action}
	// route the mux registers. A route missing here is not merely unlabelled:
	// describeGitHubProxy clears the verb, and recordAuditRow drops any row
	// whose verb is empty — so the call runs, spends the operator's GitHub
	// credential, and leaves nothing in the audit log.
	//
	// That is exactly what the reads are POSTs to prevent (see the header
	// comment in githubproxy_handlers.go), and it is a silent failure: the
	// handler still computes an audit detail via setAuditDetail, which is then
	// thrown away with the row. TestAuditCoversEveryGitHubProxyRoute pins the
	// map against the routes serve.go actually registers, because three
	// consecutive additions slipped through without it.
	auditedGitHubProxyVerbs = map[string]bool{
		"pr.create":      true,
		"pr.list":        true,
		"pr.view":        true,
		"pr.checks":      true,
		"pr.comment":     true,
		"pr.comments":    true,
		"pr.edit":        true,
		"pr.ready":       true,
		"pr.merge":       true,
		"issue.list":     true,
		"issue.view":     true,
		"issue.comment":  true,
		"run.list":       true,
		"run.log-failed": true,
		"run.artifacts":  true,
		"run.download":   true,
	}
	// auditedGitLabProxyVerbs must name every /v1/gitlab/{resource}/{action}
	// route the mux registers, as auditedGitHubProxyVerbs does for GitHub.
	auditedGitLabProxyVerbs = map[string]bool{
		"mr.create":      true,
		"mr.list":        true,
		"mr.view":        true,
		"mr.checks":      true,
		"mr.comments":    true,
		"mr.comment":     true,
		"mr.edit":        true,
		"mr.ready":       true,
		"mr.merge":       true,
		"issue.list":     true,
		"issue.view":     true,
		"issue.comment":  true,
		"pipeline.list":  true,
		"job.log-failed": true,
		"job.artifacts":  true,
		"job.download":   true,
	}
	// auditedLinearProxyVerbs must name EVERY /v1/linear/… route the mux
	// registers, for exactly the reason auditedGitHubProxyVerbs must: a route
	// missing here is not merely unlabelled, it writes NO audit row at all —
	// the call runs, spends the operator's Linear credential, and leaves
	// nothing behind. TestAuditCoversEveryLinearProxyRoute pins the map
	// against the routes serve.go actually registers.
	auditedLinearProxyVerbs = map[string]bool{
		"whoami":         true,
		"issue.view":     true,
		"issue.list":     true,
		"issue.search":   true,
		"issue.comments": true,
		"issue.comment":  true,
		"issue.create":   true,
		"issue.update":   true,
		"issue.link":     true,
	}
	// auditedAWBProxyVerbs must name EVERY /v1/awb/… route the mux registers,
	// for exactly the reason auditedLinearProxyVerbs must: a route missing here
	// is not merely unlabelled, it writes NO audit row at all — the call runs,
	// spends the operator's AWB account, and leaves nothing behind.
	// TestAuditCoversEveryAWBProxyRoute pins the map against the routes serve.go
	// actually registers.
	auditedAWBProxyVerbs = map[string]bool{
		"whoami":           true,
		"issue.show":       true,
		"issue.list":       true,
		"issue.ready":      true,
		"issue.blocked":    true,
		"issue.search":     true,
		"issue.create":     true,
		"issue.update":     true,
		"issue.claim":      true,
		"issue.release":    true,
		"issue.close":      true,
		"issue.make-ready": true,
		"issue.reopen":     true,
		"issue.delete":     true,
		"label.add":        true,
		"label.rm":         true,
		"dep.add":          true,
		"dep.rm":           true,
		"dep.tree":         true,
		"comment.add":      true,
		"comment.list":     true,
		"activity.list":    true,
		"attach.add":       true,
		"attach.list":      true,
		"attach.show":      true,
		"attach.get":       true,
		"attach.delete":    true,
	}
)

// describeGitProxy names a git-proxy row "git.fetch", "git.push", … from the
// path. It deliberately does NOT parse the body: the remote and ref reach the
// row through setAuditDetail, after the handler has validated them, so a
// refused or malformed request never gets its raw parameters recorded.
func describeGitProxy(c *auditCtx) {
	// recordAuditRow has already defaulted fields.Verb to the raw {verb}
	// capture, so an unknown one must be cleared rather than merely not
	// rewritten.
	if verb := c.vars["verb"]; auditedGitProxyVerbs[verb] {
		c.fields.Verb = "git." + verb
	} else {
		c.fields.Verb = ""
	}
}

// describeGitHubProxy names a github-proxy row "github.pr.create",
// "github.issue.comment", … from the path. Same rule as above: path only,
// never the body — a PR title or comment body must not land in the audit log.
func describeGitHubProxy(c *auditCtx) {
	if verb := c.vars["resource"] + "." + c.vars["action"]; auditedGitHubProxyVerbs[verb] {
		c.fields.Verb = "github." + verb
	} else {
		c.fields.Verb = ""
	}
}

// describeGitLabProxy names a gitlab-proxy row "gitlab.mr.create", … from the
// path, never the body.
func describeGitLabProxy(c *auditCtx) {
	c.fields.Verb = ""
	if verb := c.vars["resource"] + "." + c.vars["action"]; auditedGitLabProxyVerbs[verb] {
		c.fields.Verb = "gitlab." + verb
	}
}

// describeLinearProxy names a one-segment linear-proxy row ("linear.whoami").
// Same rule as the two above: the path only, never the body — an issue title
// or a comment body must not land in the audit log.
func describeLinearProxy(c *auditCtx) {
	nameLinearProxyVerb(c, c.vars["verb"])
}

// describeLinearProxyResource names a two-segment row ("linear.issue.comment").
func describeLinearProxyResource(c *auditCtx) {
	nameLinearProxyVerb(c, c.vars["resource"]+"."+c.vars["action"])
}

// nameLinearProxyVerb is the shared tail. An unrecognised verb is CLEARED
// rather than merely left alone, because recordAuditRow has already defaulted
// it to the raw path capture.
func nameLinearProxyVerb(c *auditCtx, verb string) {
	if auditedLinearProxyVerbs[verb] {
		c.fields.Verb = "linear." + verb
	} else {
		c.fields.Verb = ""
	}
}

// describeAWBProxy names a one-segment awb-proxy row ("awb.whoami"). Same rule
// as the three above: the path only, never the body — an issue title, a
// description or an attachment's bytes must not land in the audit log.
func describeAWBProxy(c *auditCtx) {
	nameAWBProxyVerb(c, c.vars["verb"])
}

// describeAWBProxyResource names a two-segment row ("awb.issue.close").
func describeAWBProxyResource(c *auditCtx) {
	nameAWBProxyVerb(c, c.vars["resource"]+"."+c.vars["action"])
}

// nameAWBProxyVerb is the shared tail. An unrecognised verb is CLEARED rather
// than merely left alone, because recordAuditRow has already defaulted it to
// the raw path capture.
func nameAWBProxyVerb(c *auditCtx, verb string) {
	if auditedAWBProxyVerbs[verb] {
		c.fields.Verb = "awb." + verb
	} else {
		c.fields.Verb = ""
	}
}

// auditRequests wraps a mux so every matched command writes an audit
// row. It buffers the request body (restoring it for the handler) only
// for matched routes, runs the handler, then records the row with the
// resulting status — after the response is flushed, so it adds no
// user-visible latency and cannot affect the response.
func auditRequests(h http.Handler) http.Handler {
	h = refuseWhileHeld(h)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route, vars, source, ok := matchAuditRoute(r.Method, r.URL.Path)
		var result *auditResult
		if ok {
			source = auditRequestSource(r, source)
			result = &auditResult{}
			if eventID, err := db.NewAuditEventID(); err == nil {
				result.eventID = eventID
			} else {
				slog.Warn("audit: correlation id generation failed", "err", err)
			}
			r = r.WithContext(context.WithValue(r.Context(), auditResultContextKey{}, result))
		}
		var body []byte
		if ok && route.describe != nil && !route.pathOnly {
			body = bufferAuditBody(r)
		}
		captureResponse := ok && route.verb == "spawn"
		var responseBody bytes.Buffer
		rec := &statusRec{ResponseWriter: w, code: 200}
		if captureResponse {
			rec.capture = &responseBody
			rec.captureLimit = auditSpawnSnapshotMax
		}
		if ok {
			result.record = func(status int) { recordAuditRow(r, route, vars, body, result, status, source) }
		}
		h.ServeHTTP(rec, r)
		if ok {
			if captureResponse {
				result.responseBody = append([]byte(nil), responseBody.Bytes()...)
				result.responseTruncated = rec.captureTrunc
			}
			if result.requestBody != nil {
				body = result.requestBody
			}
			if !result.settled && (!route.refusedOnly || rec.code >= http.StatusBadRequest) {
				recordAuditRow(r, route, vars, body, result, rec.code, source)
			}
		}
	})
}

// auditRequestSource distinguishes authenticated browser requests that use
// the Processes tab's shared /v1 surface from Unix-socket CLI requests. The
// dashboard deliberately consumes the public process API instead of exposing
// a duplicate /api contract, so the path prefix alone identifies only the
// route shape. Remote requests carry the authentication boundary's unforgeable
// pre-auth marker; loopback requests re-run the cookie + origin predicate.
// Agent and human CLI peers remain classified through their socket context.
func auditRequestSource(r *http.Request, source string) string {
	if dashboardPreAuthed(r) {
		return db.AuditSourceDashboard
	}
	if source != db.AuditSourceCLI || !strings.HasPrefix(r.URL.Path, "/v1/process/") {
		return source
	}
	if ok, _, _, _ := dashboardAuthResult(r); ok {
		return db.AuditSourceDashboard
	}
	return source
}

// isMutatingMethod reports whether a method is a state-changing verb we
// audit. Reads (GET/HEAD/OPTIONS) are never audited.
func isMutatingMethod(m string) bool {
	switch m {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

// matchAuditRoute resolves (method, path) to an audit route. It strips
// the surface prefix (/v1 → cli, /api → dashboard), normalises the two
// divergent dashboard spellings, then matches the canonical segments
// against auditRoutes. ok=false means "not audited".
var httpGatewayAuditRoute = auditRoute{verb: "http.gateway", pathOnly: true}

// auditSocketRoutes are the GETs that open a terminal which takes input. Their
// row is written when the terminal opens (auditOpened), not when it closes; a
// refused one is recorded like any other request.
var auditSocketRoutes = []auditRoute{
	{method: http.MethodGet, segs: []string{"term-ws", "{conv}"}, verb: "terminal.open", pathOnly: true},
	{method: http.MethodGet, segs: []string{"group-term-ws", "{name}"}, verb: "terminal.open", pathOnly: true},
	{method: http.MethodGet, segs: []string{"open-window-ws", "{conv}"}, verb: "terminal.attach", pathOnly: true},
	{method: http.MethodGet, segs: []string{"spawn-focus-ws", "{label}"}, verb: "terminal.attach", pathOnly: true, target: "label"},
	{method: http.MethodGet, segs: []string{"tui", "attach-ws", "{conv}"}, verb: "terminal.attach", pathOnly: true},
	// On a linked machine: once it is open, fedTerminalAudit writes the row.
	{method: http.MethodGet, segs: []string{"federation", "terminal"}, verb: "sessions.attach.open", pathOnly: true},
	{method: http.MethodGet, segs: []string{"federation", "attach"}, verb: "sessions.attach.open", pathOnly: true},
}

func matchAuditRoute(method, path string) (route *auditRoute, vars map[string]string, source string, ok bool) {
	if strings.HasPrefix(path, "/v1/http/proxy/") {
		return &httpGatewayAuditRoute, nil, db.AuditSourceCLI, true
	}
	routes := auditRoutes
	if method == http.MethodGet {
		routes = auditSocketRoutes
	} else if !isMutatingMethod(method) {
		return nil, nil, "", false
	}
	segs := splitPathSegments(path)
	if len(segs) < 2 {
		return nil, nil, "", false
	}
	switch segs[0] {
	case "v1":
		source = db.AuditSourceCLI
	case "api":
		source = db.AuditSourceDashboard
	default:
		return nil, nil, "", false
	}
	rest := canonicalizeAuditSegs(segs[1:])
	if node, tail, ok := forwardedRequest(rest); ok && method != http.MethodGet {
		if route = forwardedAuditRoute(method, node, tail); route == nil {
			return nil, nil, "", false
		}
		return route, nil, source, true
	}
	for i := range routes {
		rt := &routes[i]
		if rt.method != "" && rt.method != method {
			continue
		}
		if v, matched := matchSegs(rt.segs, rest); matched {
			return rt, v, source, true
		}
	}
	return nil, nil, "", false
}

// forwardedRequest splits what is sent on to a linked machine into the machine
// and the request to it: [federation] peer {node} {tail...}.
func forwardedRequest(segs []string) (node, tail string, ok bool) {
	if segs[0] == "federation" {
		segs = segs[1:]
	}
	if len(segs) < 3 || segs[0] != "peer" {
		return "", "", false
	}
	return segs[1], strings.Join(segs[2:], "/"), true
}

// forwardedAuditRoute is the entry for a request to a linked machine: recorded
// here if this machine would record the same request made to itself. The other
// machine's own trail says what came of it there.
func forwardedAuditRoute(method, node, tail string) *auditRoute {
	path := peerProxyPath(tail)
	// No machine passes a request on to a third one.
	if segs := splitPathSegments(path); len(segs) < 2 {
		return nil
	} else if _, _, nested := forwardedRequest(canonicalizeAuditSegs(segs[1:])); nested {
		return nil
	}
	inner, vars, _, ok := matchAuditRoute(method, path)
	if !ok {
		return nil
	}
	fields := auditFields{Verb: cmp.Or(inner.verb, vars["verb"])}
	if inner.verb == "" && inner.describe != nil {
		inner.describe(&auditCtx{vars: vars, fields: &fields})
	}
	if fields.Verb == "" {
		return nil
	}
	if u, err := url.PathUnescape(node); err == nil {
		node = u
	}
	return &auditRoute{
		verb: "federation.peer.request", pathOnly: true, refusedOnly: inner.refusedOnly,
		path: "/peer/" + url.PathEscape(node) + auditRowPath(inner, path),
		describe: func(c *auditCtx) {
			c.fields.TargetLabel = auditClip("machine "+node, 120)
			c.fields.Detail = fields.Verb
			if p, err := resolveFederationPeerOpt(node, false); err == nil && p != nil {
				c.fields.TargetLabel = auditClip("machine "+peerDisplay(p), 120)
			}
		},
	}
}

// canonicalizeAuditSegs folds the two dashboard route spellings onto
// their CLI equivalents so a single auditRoutes table serves both
// surfaces: /api/agents/… → agent/…, and /api/message → messages.
func canonicalizeAuditSegs(rest []string) []string {
	if len(rest) == 0 {
		return rest
	}
	out := append([]string(nil), rest...)
	switch out[0] {
	case "agents":
		out[0] = "agent"
	case "message":
		out[0] = "messages"
	case "operator-message":
		out[0] = "messages"
	}
	return out
}

// matchSegs matches a route's segment patterns against the request
// segments, capturing {x} tokens into a vars map. Lengths must be equal.
func matchSegs(pattern, segs []string) (map[string]string, bool) {
	if len(pattern) != len(segs) {
		return nil, false
	}
	var vars map[string]string
	for i, tok := range pattern {
		if len(tok) >= 2 && tok[0] == '{' && tok[len(tok)-1] == '}' {
			if vars == nil {
				vars = map[string]string{}
			}
			key := tok[1 : len(tok)-1]
			val := segs[i]
			if u, err := url.PathUnescape(val); err == nil {
				val = u
			}
			vars[key] = val
			continue
		}
		if tok != segs[i] {
			return nil, false
		}
	}
	return vars, true
}

// splitPathSegments splits a URL path into its non-empty segments.
func splitPathSegments(path string) []string {
	parts := strings.Split(path, "/")
	out := parts[:0]
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// maxAuditBodyBytes bounds what the audit middleware will hold in memory for
// ONE request.
//
// It exists because this buffering happens in middleware, ahead of the
// handler: before the handler's own http.MaxBytesReader, and before its
// permission gate. Without a bound here, a caller holding no permission at all
// could make the daemon allocate a body of any size simply by POSTing to an
// audited route — the handler's cap arrives too late to prevent it, which is
// what the note on maxClipboardRequestBytes describes and says belongs here
// rather than in an endpoint.
//
// The value is far past any command payload and far below anything dangerous.
// Every describer that needs a body parses a small JSON command and extracts
// short strings from it; a route whose describer needs none is marked pathOnly
// and never reaches here at all, which is what keeps an attachment upload from
// being buffered for a caller that may be refused.
const maxAuditBodyBytes = 1 << 20

// bufferAuditBody reads the request body so a describer can parse it, then
// restores it for the handler.
//
// Restoring is exact in both directions, which is the property that matters:
// the handler must see the same bytes it would have seen unbuffered, or a
// command could be decoded from a truncated body. Under the cap that is a
// re-read of what was buffered; over it, the buffered prefix is handed back in
// front of the unread remainder and NO body is recorded for audit — a truncated
// one would decode to a partial command and put a half-read of it in the log.
func bufferAuditBody(r *http.Request) []byte {
	if r.Body == nil {
		return nil
	}
	orig := r.Body
	// One byte past the cap, so "exactly at the cap" and "over it" are
	// distinguishable rather than both looking full.
	buf, err := io.ReadAll(io.LimitReader(orig, maxAuditBodyBytes+1))
	if err != nil {
		// On a failed/partial read, do NOT hand the handler a silently
		// truncated body (it could decode to a partial command). Close the
		// original and leave it: the handler hits the same read error and
		// rejects the request. We record no body for audit.
		_ = orig.Close()
		return nil
	}
	if len(buf) > maxAuditBodyBytes {
		// The handler still gets the whole body — its own MaxBytesReader is
		// what decides whether that is acceptable, and it runs after the
		// permission gate, which is the ordering the cap above exists to
		// restore.
		r.Body = readCloser{Reader: io.MultiReader(bytes.NewReader(buf), orig), Closer: orig}
		return nil
	}
	_ = orig.Close()
	r.Body = io.NopCloser(bytes.NewReader(buf))
	return buf
}

// readCloser rejoins a rewound body to the connection it must still close.
type readCloser struct {
	io.Reader
	io.Closer
}

// recordAuditRow assembles and writes one audit_log row. Best-effort: a
// logging failure is warned and swallowed — it must never fail the
// command, which has already completed by the time this runs.
func recordAuditRow(r *http.Request, route *auditRoute, vars map[string]string, body []byte, result *auditResult, status int, source string) {
	fields := auditFields{
		Verb:      route.verb,
		GroupName: vars["name"],
	}
	if fields.Verb == "" {
		fields.Verb = vars["verb"]
	}
	// Default target = the {conv} selector, resolved to a readable label
	// best-effort. A describer may override this.
	if sel := vars["conv"]; sel != "" {
		fields.TargetConv, fields.TargetLabel = resolveAuditTarget(sel)
	}
	if route.target != "" {
		fields.TargetLabel = auditClip(route.target+" "+vars[route.target], 120)
	}
	if route.describe != nil {
		route.describe(&auditCtx{vars: vars, body: body, fields: &fields})
	}
	if result != nil && result.detail != "" {
		fields.Detail = result.detail
	}
	if result != nil && result.permScope != "" {
		// Ahead of the spawn envelope below, so a spawn row carries the
		// scope in its human-readable summary like every other verb.
		fields.Detail = joinAuditDetail(fields.Detail, "scope: "+result.permScope)
	}
	if result != nil && result.targetConv != "" {
		fields.TargetConv = result.targetConv
	}
	if result != nil && result.groupName != "" && fields.GroupName == "" {
		fields.GroupName = result.groupName
	}
	if status < http.StatusBadRequest && result != nil && result.targetLabel != "" {
		fields.TargetLabel = result.targetLabel
	}
	if route.verb == "spawn" && result != nil {
		fields.Detail = encodeSpawnAuditDetail(fields.Detail, body, result.responseBody,
			result.spawnResolved, result.responseTruncated)
	}
	if fields.Verb == "" {
		return // unclassifiable — nothing useful to record
	}
	auditPath := auditRowPath(route, r.URL.Path)

	kind, conv, label := auditActor(r, source)
	if _, err := db.InsertAuditLog(db.AuditLogEntry{
		ActorKind:   kind,
		ActorConv:   conv,
		ActorLabel:  label,
		Verb:        fields.Verb,
		TargetConv:  fields.TargetConv,
		TargetLabel: fields.TargetLabel,
		GroupName:   fields.GroupName,
		Detail:      fields.Detail,
		Method:      r.Method,
		Path:        auditPath,
		Status:      status,
		Source:      source,
		EventID:     result.eventID,
	}); err != nil {
		slog.Warn("audit: failed to record command", "verb", fields.Verb, "err", err)
	}
}

// auditPathKept are the captures whose value a row keeps in its path: ids and
// names of things in tclaude. Any other capture is stored as its name in
// braces, so a route whose path carries something else (a token's hash, a file
// name) says nothing about it unless it is added here.
var auditPathKept = map[string]bool{
	"conv": true, "id": true, "name": true, "verb": true,
	"node": true, "resource": true, "action": true, "process": true,
	"amendment": true, "concern": true, "idx": true, "instance": true, "board": true,
	"plugin": true, "template": true, "snapshot": true, "profile": true, "role": true, "node-group": true, "gateway": true,
	"aid": true, "alias": true, "builtin": true, "cid": true, "column": true, "entry": true, "item": true, "kind": true, "label": true, "lease": true, "n": true, "offer": true, "peer": true, "prompt": true, "ref": true, "repo": true, "route": true, "starter": true, "version": true,
}

// auditRowPath is the request's path as a row stores it. The query is never
// part of it.
func auditRowPath(route *auditRoute, path string) string {
	if route.path != "" {
		return route.path
	}
	projected, changed := projectSafeHTTPLogPath(path)
	segs := splitPathSegments(path)
	if changed || len(segs) != len(route.segs)+1 {
		return projected
	}
	dropped := false
	for i, tok := range route.segs {
		if name, ok := strings.CutPrefix(tok, "{"); ok && !auditPathKept[strings.TrimSuffix(name, "}")] {
			segs[i+1], dropped = tok, true
		}
	}
	if !dropped {
		return projected
	}
	return "/" + strings.Join(segs, "/")
}

// auditActor resolves the request's actor. A dashboard request is the
// human operator IFF it carries a valid dashboard session — either the remote
// boundary's pre-auth marker or a loopback session that passes the auth
// predicate. We never key on the response status, so a post-auth policy refusal
// (e.g. a blocklisted sudo grant the operator did clear the cookie gate for,
// returning 403) stays attributed to the operator, while an unauthenticated /
// cross-origin probe is recorded as "unauthenticated" instead of masquerading
// as the human. CLI requests
// route through the same classify() the permission gates use: human
// (operator token), agent (resolved conv-id + title), or unknown
// (fail-closed callers — still logged so a denied probe leaves a trail).
func auditActor(r *http.Request, source string) (kind, conv, label string) {
	if source == db.AuditSourceDashboard {
		if dashboardPreAuthed(r) {
			return db.AuditActorHuman, "", "operator"
		}
		if ok, _, _, _ := dashboardAuthResult(r); !ok {
			return db.AuditActorUnknown, "", "unauthenticated"
		}
		return db.AuditActorHuman, "", "operator"
	}
	p := peerFromContext(r.Context())
	switch classify(p) {
	case classHuman:
		return db.AuditActorHuman, "", "operator"
	case classAgent:
		if p.ExternalSteward {
			return db.AuditActorAgent, p.ConvID, "external:" + agentwire.TitleFor(p.ConvID)
		}
		return db.AuditActorAgent, p.ConvID, auditConvLabel(p.ConvID)
	default:
		return db.AuditActorUnknown, p.ConvID, "(unknown)"
	}
}

// resolveAuditTarget turns a target selector (title / conv-id / prefix)
// into a (conv-id, label) pair, falling back to the raw selector when it
// can't be resolved — e.g. a just-deleted conv whose index row is gone.
func resolveAuditTarget(selector string) (conv, label string) {
	if res, _, err := agentwire.ResolveSelector(selector); err == nil && res.ConvID != "" {
		// CachedTitle also consults the actor's spawn-time pending name. That
		// fallback is the only human-readable identity available for harnesses
		// whose native conversation title has not populated conv_index yet.
		if t := agentwire.CachedTitle(res.ConvID); t != "" && t != agentwire.UnknownTitle {
			return res.ConvID, t
		}
		return res.ConvID, short8(res.ConvID)
	}
	// A freshly launched actor may have no conv_index or group membership yet,
	// so ResolveSelector cannot necessarily find its raw conv-id. The actor row
	// is already durable at that point and carries the requested spawn name.
	if t := agentwire.CachedTitle(selector); t != "" && t != agentwire.UnknownTitle {
		return selector, t
	}
	return selector, selector
}

// auditConvLabel is the readable display title for a conv-id, falling
// back to its short form when no conv_index row resolves.
func auditConvLabel(convID string) string {
	if row := agentwire.FreshConvRowResolved(convID); row != nil {
		if t := agentwire.DisplayTitle(row); t != "" {
			return t
		}
	}
	return short8(convID)
}

// auditDetailMax caps a freeform Detail value at write time — message /
// reply / notify bodies, and the cron / template / sudo text. Generous
// enough that the dashboard's Detail column (which wraps) shows the whole
// thing for almost all rows, while still bounding a pathological body in the
// stored audit row. The short, structured labels (role: / client: / scope:
// / hosts: / → name) keep their own tighter caps — they're bounded by
// nature, so 512 would never apply.
const auditDetailMax = 512

// auditSpawnSnapshotMax bounds the structured request/response snapshot kept
// in a spawn row. Spawn JSON is normally a few KB (even with an initial brief),
// but the cap keeps a malformed or unexpectedly large response from turning an
// audit event into an unbounded database/UI payload.
const auditSpawnSnapshotMax = 256 << 10

const auditSpawnDetailKind = "tclaude.spawn.audit.v1"

type auditSpawnEnvelope struct {
	Kind              string `json:"kind"`
	Summary           string `json:"summary,omitempty"`
	Input             any    `json:"input,omitempty"`
	InputRaw          string `json:"input_raw,omitempty"`
	Resolved          any    `json:"resolved,omitempty"`
	Response          any    `json:"response,omitempty"`
	ResponseRaw       string `json:"response_raw,omitempty"`
	ResponseTruncated bool   `json:"response_truncated,omitempty"`
	SnapshotTruncated bool   `json:"snapshot_truncated,omitempty"`
}

// auditSpawnInputSnapshot preserves the request's parameter values without
// putting the spawn briefing, the one-shot directory proof token or environment
// values into the audit database; environment names stay, so an operator can see
// what was set. Audit detail is intentionally not a prompt/content store.
func auditSpawnInputSnapshot(request []byte) (any, string) {
	if len(request) == 0 {
		return map[string]any{}, ""
	}

	var input any
	if err := json.Unmarshal(request, &input); err != nil {
		return nil, "request body was not valid JSON"
	}
	db.RedactAuditEnvironment(input)
	object, ok := input.(map[string]any)
	if !ok {
		return input, ""
	}
	if brief, ok := object["initial_message"].(string); ok {
		object["initial_message"] = redactedAuditText(brief)
	}
	if _, ok := object["write_proof_token"]; ok {
		object["write_proof_token"] = "[redacted]"
	}
	return object, ""
}

func redactedAuditText(value string) map[string]any {
	return map[string]any{
		"redacted":   true,
		"byte_count": len(value),
	}
}

// encodeSpawnAuditDetail keeps the existing one-line summary while attaching
// the request's non-content parameter values, the daemon's resolved launch
// shape, and the handler response. The envelope is stored in the existing
// detail column so old DBs need no destructive migration; the dashboard
// unwraps it into a disclosure panel and legacy rows continue to render as
// plain detail text.
func encodeSpawnAuditDetail(summary string, request, response []byte, resolved any, responseTruncated bool) string {
	envelope := auditSpawnEnvelope{Kind: auditSpawnDetailKind, Summary: summary, Resolved: resolved,
		ResponseTruncated: responseTruncated}
	envelope.Input, envelope.InputRaw = auditSpawnInputSnapshot(request)
	if len(response) > 0 {
		var output any
		if err := json.Unmarshal(response, &output); err == nil {
			db.RedactAuditEnvironment(output)
			envelope.Response = output
		} else {
			envelope.ResponseRaw = string(response)
		}
	}
	b, err := json.Marshal(envelope)
	if err != nil {
		// A resolved value is assembled from ordinary JSON-safe fields, so this
		// is defensive only. Preserve the table summary if a future field ever
		// accidentally becomes non-marshalable.
		return summary
	}
	if len(b) <= auditSpawnSnapshotMax {
		return string(b)
	}
	// Prefer retaining the response and resolved values over an arbitrarily
	// large request. The body is still represented honestly as a bounded marker
	// rather than silently dropping the fact that it was truncated.
	compact := auditSpawnEnvelope{
		Kind:              envelope.Kind,
		Summary:           envelope.Summary,
		InputRaw:          "request snapshot exceeded audit size limit",
		Resolved:          envelope.Resolved,
		Response:          envelope.Response,
		ResponseRaw:       envelope.ResponseRaw,
		ResponseTruncated: envelope.ResponseTruncated,
		SnapshotTruncated: true,
	}
	b, err = json.Marshal(compact)
	if err != nil || len(b) > auditSpawnSnapshotMax {
		return summary
	}
	return string(b)
}

// auditClip trims and length-caps a free-text value for the Detail
// column / a label, collapsing whitespace so a multi-line message body
// reads as one symbolic line.
func auditClip(s string, max int) string {
	s = strings.TrimSpace(strings.Join(strings.Fields(s), " "))
	if len(s) > max {
		return s[:max] + "…"
	}
	return s
}

// joinAuditDetail appends a second clause to a detail string, keeping the
// whole thing inside the same 240-char bound setAuditDetail enforces.
//
// The clip protects the APPENDED clause: it is the authorization fact, and a
// describer that already filled the budget with a message preview must not be
// able to push it off the end. The descriptive half gives up the room.
func joinAuditDetail(detail, extra string) string {
	extra = auditClip(extra, 240)
	if detail == "" {
		return extra
	}
	// Leave room for the separator and for auditClip's own ellipsis.
	room := 240 - len(extra) - len("; ") - len("…")
	if room <= 0 {
		return extra
	}
	return auditClip(detail, room) + "; " + extra
}

// --- describers --------------------------------------------------------

func describeMessage(c *auditCtx) {
	var b struct {
		To      string `json:"to"`
		Subject string `json:"subject"`
		Body    string `json:"body"`
	}
	_ = json.Unmarshal(c.body, &b)
	to := strings.TrimSpace(b.To)
	if group, ok := strings.CutPrefix(to, "group:"); ok {
		c.fields.GroupName = group
		c.fields.TargetLabel = "group:" + group
	} else if to != "" {
		c.fields.TargetConv, c.fields.TargetLabel = resolveAuditTarget(to)
	}
	detail := b.Subject
	if body := strings.TrimSpace(b.Body); body != "" {
		if detail != "" {
			detail += " — " + body
		} else {
			detail = body
		}
	}
	c.fields.Detail = auditClip(detail, auditDetailMax)
}

// describeReply records a reply to a received message. Unlike a fresh
// message, the request body carries only subject/body — the recipient is
// the original message's sender, which the daemon derives from the {id}
// path var. We resolve it here so the trail still shows WHO the reply
// went to, mirroring the handler's own routing: the target is the
// original sender walked forward to its live successor (so a reply that
// lands on a reincarnated agent is attributed to the successor), and the
// routing group stays the original's group (0 = a direct/off-group send).
// A best-effort lookup: if the original row is gone (a 404 reply) the
// target simply stays blank, which still records the attempt.
func describeReply(c *auditCtx) {
	var b struct {
		Subject string `json:"subject"`
		Body    string `json:"body"`
	}
	_ = json.Unmarshal(c.body, &b)

	if id, err := strconv.ParseInt(c.vars["id"], 10, 64); err == nil {
		if orig, err := db.GetAgentMessage(id); err == nil && orig != nil {
			if orig.GroupID != 0 {
				if g, _ := db.GetAgentGroupByID(orig.GroupID); g != nil {
					c.fields.GroupName = g.Name
				}
			}
			target, _ := walkSuccession(orig.FromConv)
			if target == "" {
				target = orig.FromConv
			}
			if db.ImportedSender(target) {
				c.fields.TargetLabel = target
			} else if target != "" {
				c.fields.TargetConv, c.fields.TargetLabel = resolveAuditTarget(target)
			}
		}
	}

	detail := b.Subject
	if body := strings.TrimSpace(b.Body); body != "" {
		if detail != "" {
			detail += " — " + body
		} else {
			detail = body
		}
	}
	c.fields.Detail = auditClip(detail, auditDetailMax)
}

func describeSpawn(c *auditCtx) {
	var b struct {
		Name string `json:"name"`
		Role string `json:"role"`
	}
	_ = json.Unmarshal(c.body, &b)
	name := strings.TrimSpace(b.Name)
	if name == "" {
		name = "(unnamed)"
	}
	c.fields.TargetLabel = name
	if role := strings.TrimSpace(b.Role); role != "" {
		c.fields.Detail = "role: " + auditClip(role, 60)
	}
}

// auditedAgentVerbs is the set of real per-agent lifecycle verbs the
// agent/{conv}/{verb} route audits. The guard matters: that route's
// {verb} capture is just a path segment, so without it a non-verb route
// that happens to share the shape — e.g. /v1/agent/aliases/{handle}
// (head aliases) — would be recorded with a bogus verb. An unknown verb
// blanks the row out (recordAuditRow drops a verbless row).
var auditedAgentVerbs = map[string]bool{
	"morph":          true,
	"reincarnate":    true,
	"compact":        true,
	"interrupt":      true,
	"rename":         true,
	"remote-control": true,
	"clone":          true,
	"stop":           true,
	"resume":         true,
	"delete":         true,
	// The dashboard's restart, and the one that changes the sandbox with it.
	"restart":         true,
	"sandbox-restart": true,
	"promote":         true,
	"retire":          true,
	"reinstate":       true,
	"notify":          true,
	// A durable rewrite of which layer confines an agent — including onto one
	// with no access confinement at all. That is precisely the kind of change an
	// operator reconstructing "when did this agent stop being sandboxed" needs to
	// find, and the /v1 route reserves it to a non-owner-conferred slug for the
	// same reason.
	"sandbox-impl": true,
	"sandbox":      true,
}

func describeAgentVerb(c *auditCtx) {
	// Verb comes from the path ({verb}); target is already resolved from
	// {conv}. Drop anything that isn't a known lifecycle verb so sibling
	// /v1/agent/... routes (head aliases) aren't mis-recorded.
	if !auditedAgentVerbs[c.fields.Verb] {
		c.fields.Verb = ""
		return
	}
	// A rename additionally carries the new title in the body.
	if c.fields.Verb == "rename" {
		describeNewName(c)
	}
}

// auditedWhoamiVerbs is the set of real self-lifecycle verbs the
// whoami/{verb} route audits. Mirrors auditedAgentVerbs but scoped to the
// verbs an agent can run on ITSELF — the others (context, dir) are GET
// reads the mutating-method gate already drops, but the allowlist keeps
// the audited set explicit so a future POST sibling isn't mis-recorded.
var auditedWhoamiVerbs = map[string]bool{
	"morph":          true,
	"reincarnate":    true,
	"clone":          true,
	"rename":         true,
	"compact":        true,
	"interrupt":      true,
	"remote-control": true,
}

// describeWhoamiVerb classifies a self-lifecycle command. The verb is the
// {verb} path capture; there is no target — the actor (resolved later from
// the caller's peer identity) IS the subject. Drops anything that isn't a
// known self-verb so a POST to a read sibling (/v1/whoami/context) can't
// be mis-recorded.
func describeWhoamiVerb(c *auditCtx) {
	if !auditedWhoamiVerbs[c.fields.Verb] {
		c.fields.Verb = ""
		return
	}
	// A self-rename carries the new title in the body, same as the
	// manager-path rename.
	if c.fields.Verb == "rename" {
		describeNewName(c)
	}
}

// describeMessageDelete records a single-message deletion. We can only key
// off the {id} path capture: the describer runs AFTER the handler, by which
// point the row is gone, so a preview lookup would always miss. The actor
// (a party to the message) is named in the actor column; the detail records
// which message was removed.
func describeMessageDelete(c *auditCtx) {
	if id := strings.TrimSpace(c.vars["id"]); id != "" {
		c.fields.Detail = "message #" + id
	}
}

// describeInboxPrune records a bulk inbox prune. The body carries the
// cutoff window and a read-only flag; we summarise both so the trail shows
// how aggressive the prune was.
func describeInboxPrune(c *auditCtx) {
	var b struct {
		OlderThanSeconds int64 `json:"older_than_seconds"`
		ReadOnly         bool  `json:"read_only"`
	}
	_ = json.Unmarshal(c.body, &b)
	detail := "older than " + auditDuration(b.OlderThanSeconds)
	if b.ReadOnly {
		detail += ", read-only"
	}
	c.fields.Detail = detail
}

// describeMailboxDelete records a dashboard operator-side delete of one or
// more messages by id (Detail = the count).
func describeMailboxDelete(c *auditCtx) {
	var b struct {
		IDs []int64 `json:"ids"`
	}
	_ = json.Unmarshal(c.body, &b)
	c.fields.Detail = auditCount(len(b.IDs), "message", "messages")
}

// describeMailboxWipe records a dashboard wipe of whole mailboxes by
// conv-id. A single-mailbox wipe also names that mailbox as the target.
func describeMailboxWipe(c *auditCtx) {
	var b struct {
		Convs []string `json:"convs"`
	}
	_ = json.Unmarshal(c.body, &b)
	c.fields.Detail = auditCount(len(b.Convs), "mailbox", "mailboxes")
	if len(b.Convs) == 1 {
		c.fields.TargetConv, c.fields.TargetLabel = resolveAuditTarget(b.Convs[0])
	}
}

// describeTemplateInstantiate records a template instantiation — the
// {name} path capture is the source template; the body names the new group
// being spawned (which becomes the row's group + a task preview detail).
func describeTemplateInstantiate(c *auditCtx) {
	var b struct {
		GroupName string `json:"group_name"`
		Task      string `json:"task"`
	}
	_ = json.Unmarshal(c.body, &b)
	if g := strings.TrimSpace(b.GroupName); g != "" {
		c.fields.GroupName = g
		c.fields.TargetLabel = g
	}
	detail := "from template " + c.vars["name"]
	if task := strings.TrimSpace(b.Task); task != "" {
		detail += ": " + task
	}
	c.fields.Detail = auditClip(detail, auditDetailMax)
}

// describeRemoteAccessClient records issuing a client cert. Only the client
// NAME is captured — the p12 password in the body is never recorded.
func describeRemoteAccessClient(c *auditCtx) {
	var b struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(c.body, &b)
	if name := strings.TrimSpace(b.Name); name != "" {
		c.fields.Detail = "client: " + auditClip(name, 80)
	}
}

// describeRemoteAccessHosts records adding SAN hosts to the server cert.
func describeRemoteAccessHosts(c *auditCtx) {
	var b struct {
		Hosts string `json:"hosts"`
	}
	_ = json.Unmarshal(c.body, &b)
	if hosts := strings.TrimSpace(b.Hosts); hosts != "" {
		c.fields.Detail = "hosts: " + auditClip(hosts, 100)
	}
}

// describeRemoteAccessSetup records first-time / regenerate cert setup.
// Captures only the non-secret fields — the passphrase and p12 password in
// the body are deliberately NOT read.
func describeRemoteAccessSetup(c *auditCtx) {
	var b struct {
		Bind       string `json:"bind"`
		ClientName string `json:"client_name"`
		Regenerate bool   `json:"regenerate"`
		Enable     bool   `json:"enable"`
	}
	_ = json.Unmarshal(c.body, &b)
	parts := make([]string, 0, 4)
	if bind := strings.TrimSpace(b.Bind); bind != "" {
		parts = append(parts, "bind "+bind)
	}
	if cn := strings.TrimSpace(b.ClientName); cn != "" {
		parts = append(parts, "client "+cn)
	}
	if b.Regenerate {
		parts = append(parts, "regenerate")
	}
	if b.Enable {
		parts = append(parts, "enable")
	}
	c.fields.Detail = auditClip(strings.Join(parts, ", "), 120)
}

// describePower records an agent power shutdown / power-on. The body's
// scope ("all" / "group") + group name summarise what was targeted.
func describePower(c *auditCtx) {
	var b struct {
		Scope string `json:"scope"`
		Group string `json:"group"`
	}
	_ = json.Unmarshal(c.body, &b)
	if g := strings.TrimSpace(b.Group); g != "" {
		c.fields.GroupName = g
	}
	if scope := strings.TrimSpace(b.Scope); scope != "" {
		c.fields.Detail = "scope: " + auditClip(scope, 60)
	}
}

// auditDuration renders a second count as a Go duration string for the
// prune detail (e.g. 3600 → "1h0m0s"; Go's Duration has no day unit, so a
// multi-day window reads as "Nh0m0s").
func auditDuration(seconds int64) string {
	if seconds <= 0 {
		return "0s"
	}
	d := time.Duration(seconds) * time.Second
	return d.String()
}

// auditCount renders "N singular" / "N plural" for a count detail.
func auditCount(n int, singular, plural string) string {
	if n == 1 {
		return "1 " + singular
	}
	return strconv.Itoa(n) + " " + plural
}

// describeAgentTarget is a no-op refinement: the base record path already
// resolved the {conv} selector into the target. It exists so member /
// owner / agent-edit routes have an explicit, documented describer slot.
func describeAgentTarget(c *auditCtx) {}

// describeAboutTarget keeps an agent that has the operator's name out of it: they mean the operator.
func describeAboutTarget(c *auditCtx) {
	if isOperatorsName(strings.TrimPrefix(strings.TrimSpace(c.vars["conv"]), "@")) {
		c.fields.TargetConv, c.fields.TargetLabel = "", db.ChatOperator
	}
}

// describeMemberTarget resolves the added member/owner from the request
// body (the {name} path var is the group, not the member).
func describeMemberTarget(c *auditCtx) {
	var b struct {
		Conv string `json:"conv"`
		To   string `json:"to"`
	}
	_ = json.Unmarshal(c.body, &b)
	sel := strings.TrimSpace(b.Conv)
	if sel == "" {
		sel = strings.TrimSpace(b.To)
	}
	if sel != "" {
		c.fields.TargetConv, c.fields.TargetLabel = resolveAuditTarget(sel)
	}
}

func describeNewName(c *auditCtx) {
	// The new name lives under different keys per route: a group rename
	// sends new_name (groups_rename.go / dashboard), an agent rename sends
	// title (handleAgentRename). Accept all three.
	var b struct {
		NewName string `json:"new_name"`
		Title   string `json:"title"`
		Name    string `json:"name"`
	}
	_ = json.Unmarshal(c.body, &b)
	name := strings.TrimSpace(b.NewName)
	if name == "" {
		name = strings.TrimSpace(b.Title)
	}
	if name == "" {
		name = strings.TrimSpace(b.Name)
	}
	if name != "" {
		c.fields.Detail = "→ " + auditClip(name, 80)
	}
}

func describeGroupCreate(c *auditCtx) {
	var b struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(c.body, &b)
	if name := strings.TrimSpace(b.Name); name != "" {
		c.fields.GroupName = name
	}
}

func describeCron(c *auditCtx) {
	var b struct {
		Name    string `json:"name"`
		Subject string `json:"subject"`
		Body    string `json:"body"`
	}
	_ = json.Unmarshal(c.body, &b)
	detail := strings.TrimSpace(b.Name)
	if s := strings.TrimSpace(b.Subject); s != "" {
		detail = strings.TrimSpace(detail + " [" + s + "]")
	}
	if body := strings.TrimSpace(b.Body); body != "" {
		if detail != "" {
			detail += ": " + body
		} else {
			detail = body
		}
	}
	c.fields.Detail = auditClip(detail, auditDetailMax)
}

func describePerm(c *auditCtx) {
	var b struct {
		Slug   string `json:"slug"`
		Target string `json:"target"`
	}
	_ = json.Unmarshal(c.body, &b)
	if slug := strings.TrimSpace(b.Slug); slug != "" {
		c.fields.Detail = slug
	}
	switch sel := strings.TrimSpace(b.Target); sel {
	case "":
	case targetSentinelDefault:
		// The default-permissions list is no agent, whatever one may be called.
		c.fields.TargetLabel = sel
	default:
		c.fields.TargetConv, c.fields.TargetLabel = resolveAuditTarget(sel)
	}
}

// describePeerReach names the holder, the slugs and the peer, and whether the
// reach was added or removed.
func describePeerReach(c *auditCtx) {
	var b peerReachReq
	_ = json.Unmarshal(c.body, &b)
	if sel := strings.TrimSpace(b.Target); sel != "" {
		c.fields.TargetConv, c.fields.TargetLabel = resolveAuditTarget(sel)
	}
	c.fields.GroupName = auditClip(strings.TrimSpace(b.Group), 120)
	peer := strings.TrimSpace(b.Peer)
	if peer == "" {
		return
	}
	what := "add "
	if b.Remove {
		what = "remove "
	}
	slugs := slices.Clone(b.Slugs)
	slices.Sort(slugs)
	c.fields.Detail = auditClip(what+"peer="+peer+": "+strings.Join(slices.Compact(slugs), ", "), 240)
}

// describeRouteAction leaves out what the sandbox's proxy asks for each
// connection that it passes on.
func describeRouteAction(c *auditCtx) {
	if a := c.vars["action"]; a != "open" && a != "consume" {
		c.fields.Verb = "route.action"
	}
}

// describeRouteOpen leaves out routes/channel, over which the daemon's own
// helper passes connections.
func describeRouteOpen(c *auditCtx) {
	if c.vars["route"] != "channel" {
		c.fields.Verb = "route.open"
	}
}

// describeNamed names the thing of this kind that the body creates or chooses.
func describeNamed(kind string) func(*auditCtx) {
	return func(c *auditCtx) {
		var b struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(c.body, &b)
		if name := strings.TrimSpace(b.Name); name != "" {
			c.fields.TargetLabel = auditClip(kind+" "+name, 120)
		}
	}
}

// describeResourceLock tells a lock from an unlock and names the resource. A
// page's name comes from the handler, which knows it.
func describeResourceLock(c *auditCtx) {
	var b resourceLockRequest
	_ = json.Unmarshal(c.body, &b)
	if b.Locked != nil && !*b.Locked {
		c.fields.Verb = "resource.unlock"
	}
	c.fields.TargetLabel = auditClip(strings.TrimSpace(b.Kind+" "+b.ID), 120)
}

func describePermSet(c *auditCtx) {
	var b struct {
		Conv      string            `json:"conv"`
		Overrides map[string]string `json:"overrides"`
	}
	_ = json.Unmarshal(c.body, &b)
	if sel := strings.TrimSpace(b.Conv); sel != "" {
		c.fields.TargetConv, c.fields.TargetLabel = resolveAuditTarget(sel)
	}
	// Sort the slug=effect pairs so two identical requests produce the
	// same detail string (map iteration order is otherwise random).
	parts := make([]string, 0, len(b.Overrides))
	for slug, effect := range b.Overrides {
		parts = append(parts, slug+"="+effect)
	}
	sort.Strings(parts)
	c.fields.Detail = auditClip(strings.Join(parts, ", "), 120)
}

func describeStewardDefaults(c *auditCtx) {
	var b struct {
		Overrides map[string]db.PermissionOverride `json:"overrides"`
	}
	_ = json.Unmarshal(c.body, &b)
	parts := make([]string, 0, len(b.Overrides))
	for slug, override := range b.Overrides {
		parts = append(parts, slug+"="+override.Effect)
	}
	sort.Strings(parts)
	c.fields.Detail = auditClip(strings.Join(parts, ", "), auditDetailMax)
}

func describeStewardHandover(c *auditCtx) {
	var b struct {
		Agent string `json:"agent"`
		Then  string `json:"then"`
	}
	_ = json.Unmarshal(c.body, &b)
	c.fields.Detail = auditClip(strings.TrimSpace(b.Agent+" "+b.Then), auditDetailMax)
}

func describeSudo(c *auditCtx) {
	var b struct {
		Slug   string `json:"slug"`
		Conv   string `json:"conv"`
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(c.body, &b)
	detail := strings.TrimSpace(b.Slug)
	if reason := strings.TrimSpace(b.Reason); reason != "" {
		detail = strings.TrimSpace(detail + " (" + reason + ")")
	}
	c.fields.Detail = auditClip(detail, auditDetailMax)
	if sel := strings.TrimSpace(b.Conv); sel != "" {
		c.fields.TargetConv, c.fields.TargetLabel = resolveAuditTarget(sel)
	}
}

func describeNotifyHuman(c *auditCtx) {
	var b struct {
		Subject string `json:"subject"`
		Body    string `json:"body"`
	}
	_ = json.Unmarshal(c.body, &b)
	detail := b.Subject
	if body := strings.TrimSpace(b.Body); body != "" {
		if detail != "" {
			detail += " — " + body
		} else {
			detail = body
		}
	}
	c.fields.Detail = auditClip(detail, auditDetailMax)
}

// describeClipboard records a clipboard write as its byte count only. The
// copied text itself is deliberately never logged — it is frequently
// sensitive (a token, a password, a private snippet), so the audit trail
// captures that a copy happened and how big it was, nothing more.
func describeClipboard(c *auditCtx) {
	var b struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(c.body, &b)
	c.fields.Detail = fmt.Sprintf("%d bytes", len(b.Text))
}
