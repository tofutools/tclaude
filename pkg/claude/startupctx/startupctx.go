// Package startupctx renders an agent's startup context: the identity line
// and briefing body agentd hands a freshly spawned agent, and the re-injection
// message tclaude queues when a compaction or /clear boundary has summarized
// or dropped that first turn.
//
// Both renderings live here so they cannot drift apart. The package depends
// only on the database layer and the config, which lets the hook-callback process (package
// session, which cannot import agentd) compose a re-injection itself.
package startupctx

import (
	"fmt"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// IdentityPrefix builds the identity/orientation sentence shared by the spawn
// welcome and the post-compaction re-injection: attribution, name, role,
// group, description, sub-repo worktree note, the `tclaude agent` pointer and,
// while it is on, the chat. It has no [system: ...] wrapper and no trailing newline; callers
// append their own closing instruction.
//
// attribution opens the sentence ("spawned by the human", "spawned by po").
func IdentityPrefix(attribution, name, role, descr, groupName, worktreePath, worktreeBranch string) string {
	parts := []string{attribution}
	if name != "" {
		parts = append(parts, fmt.Sprintf("as %q", name))
	}
	if role != "" {
		parts = append(parts, fmt.Sprintf("(role: %s)", role))
	}
	if groupName != "" {
		parts = append(parts, fmt.Sprintf("in group %q", groupName))
	}
	body := strings.Join(parts, " ") + "."
	if descr = db.ShownMemberDescr(descr); descr != "" {
		body += " Descr: " + descr + "."
	}
	// When the spawn targeted a sub-repo of a monorepo launch dir, the
	// agent's cwd is the parent dir but its code work belongs in the
	// worktree. Spell that out so it doesn't edit the parent's repos.
	if worktreePath != "" {
		body += " Your git worktree for code changes is at " + worktreePath
		if worktreeBranch != "" {
			body += " (branch " + worktreeBranch + ")"
		}
		body += " — make code edits there, not elsewhere under your start directory."
	}
	body += " Use `tclaude agent` commands (whoami / --help / inbox ls) to introspect and coordinate."
	if groupName != "" {
		body += chatNote()
	}
	return body
}

// chatNote tells an agent of a group about the chat, "" while it is off. It is
// part of the identity line, so that it comes back after a compaction or /clear
// also in a group without a startup context.
func chatNote() string {
	if cfg, err := config.Load(); err != nil || !cfg.ChatEnabled() {
		return ""
	}
	return " Your group has a chat that the operator reads too: `tclaude agent chat channels` lists its channels," +
		" `tclaude agent message ch:<group>/main \"text\"` posts in one." +
		" A new post there wakes only those it names (@name, or --ask <name> for a question)." +
		" `tclaude agent chat status` shows all that waits for you: look there first, after a pause and when a piece of work is done." +
		" You choose the order; read a thread to its end before you answer in it." +
		" Answer a post that reaches you with the command in it: what you write in your terminal is not in the chat." +
		" More in the agent-chat skill, or `tclaude agent chat --help`."
}

// ContextBody is the startup briefing body for a freshly-spawned agent's
// inbox. It stitches together up to four sections — the group's shared
// context, profile-specific guidance, the per-spawn task brief and the
// attached files — under plain-text headers, with dividers between them.
//
// Every input may be empty (or whitespace-only); when all are empty, the
// result is "" and the caller skips the inbox insert entirely, so an
// agent with nothing to brief never gets an empty message.
func ContextBody(groupName, groupContext, profileContext, initialMessage string, attachments []string) string {
	groupContext = strings.TrimSpace(groupContext)
	profileContext = strings.TrimSpace(profileContext)
	initialMessage = strings.TrimSpace(initialMessage)

	var sections []string
	if groupContext != "" {
		sections = append(sections, fmt.Sprintf(
			"Group %q startup context — shared guidance for every agent spawned into this group:\n\n%s",
			groupName, groupContext))
	}
	if profileContext != "" {
		sections = append(sections,
			"Agent preset startup context — guidance attached to this agent's selected profile and role:\n\n"+profileContext)
	}
	if initialMessage != "" {
		sections = append(sections, "Your task brief:\n\n"+initialMessage)
	}
	if s := AttachmentsSection(attachments); s != "" {
		sections = append(sections, s)
	}
	return strings.Join(sections, sectionDivider)
}

const sectionDivider = "\n\n---\n\n"

// AttachmentsSection renders the briefing's "Attached files" block from a
// list of file paths, or "" when there are none. The paths were written to a
// temp dir by the dashboard's upload endpoint and are listed so the new agent
// can open them with its own Read tool on the first turn — the daemon never
// reads them itself. Rendered as a markdown bullet list so it stays readable
// both inline in the launch prompt and in `tclaude agent inbox read`.
func AttachmentsSection(attachments []string) string {
	var lines []string
	for _, a := range attachments {
		if a = strings.TrimSpace(a); a != "" {
			lines = append(lines, "- "+a)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return "Attached files:\n\n" + strings.Join(lines, "\n")
}
