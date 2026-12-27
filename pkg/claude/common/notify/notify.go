// Package notify provides OS notifications for session state transitions.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/common/executil"
)

// IsEnabled returns whether notifications are enabled.
func IsEnabled() bool {
	cfg, err := config.Load()
	if err != nil {
		return false
	}
	return cfg.Notifications != nil && cfg.Notifications.Enabled
}

// OnStateTransition is called when a session changes state.
// It checks the global toggle, the per-agent/per-group filters
// (AllowedForConv) and the cooldown via the database, and sends a
// notification if appropriate. convID identifies the agent for the
// filter lookup; convTitle is optional - pass empty string if not
// available. harness is the session's coding tool ("claude", "codex",
// …) and drives the banner title attribution; pass "" for the historical
// Claude-Code default.
func OnStateTransition(sessionID, convID, from, to, cwd, convTitle, harness string) {
	onStateTransition(sessionID, convID, from, to, to, cwd, convTitle, harness)
}

// OnAgentRecoveryTransition uses the existing error-notification preference
// while rendering recovery-specific wording. That keeps upgrades compatible
// with notification configs written before recovery statuses existed.
func OnAgentRecoveryTransition(sessionID, convID, from, recoveryStatus, cwd, convTitle, harness string) {
	onStateTransition(sessionID, convID, from, "error", recoveryStatus, cwd, convTitle, harness)
}

func onStateTransition(sessionID, convID, from, matchTo, displayStatus, cwd, convTitle, harness string) {
	// A no-op "transition" never notifies — and an explicit config rule
	// cannot opt back in. Without this guard, CC's ~60s idle timer fires
	// a Notification(idle_prompt) hook that re-stamps an already-idle
	// session (idle → idle); the wildcard {from:"*", to:"idle"} rule
	// matched that, and with the cooldown (default 5s) long expired the
	// human got a duplicate "Idle" banner about a minute after the real
	// one. Same shape for a SessionEnd hook landing after the reaper
	// already stamped the session exited (exited → exited).
	//
	// Deliberate trade-off: a genuinely NEW prompt that re-lands on the
	// same status (deny tool A, the model immediately requests tool B —
	// awaiting_permission → awaiting_permission with no hook in between)
	// is suppressed too. The banner would have been byte-identical to
	// the one already sent (Send renders the status + project, not the
	// detail), and the human was at the keyboard to deny A moments
	// earlier — accepted as noise reduction, not signal loss.
	if from == matchTo {
		return
	}

	cfg, err := config.Load()
	if err != nil || cfg.Notifications == nil || !cfg.Notifications.Enabled {
		return
	}

	// The desktop (the transition rules) and push (its own per-category
	// toggles) each decide for themselves; the master switch above, the
	// mute filters and the cooldown below are shared.
	desktop := cfg.Notifications.MatchesTransition(from, matchTo)
	push := cfg.Notifications.PushWanted(matchTo) && pushDevicesSubscribed()
	if !desktop && !push {
		return
	}

	if !AllowedForConv(convID) {
		return
	}

	// The cooldown, checked via the database, is per channel: a push does
	// not swallow a desktop banner that follows it, nor the reverse.
	cooldown := time.Duration(cfg.Notifications.CooldownSeconds) * time.Second
	cooling := func(key string) bool {
		last, found, err := db.GetNotifyTime(key)
		return err == nil && found && time.Since(last) < cooldown
	}
	var browserID int64
	if desktop && !cooling(sessionID) {
		browserID = sendWithHarness(sessionID, formatStatus(displayStatus), cwd, convTitle, harness)
		_ = db.SetNotifyTime(sessionID)
	}
	if push && !cooling(pushCooldownKey(sessionID)) {
		note := statePushNote(matchTo, harness, displayStatus, convTitle, cwd)
		note.browserID = browserID
		queuePush(cfg.Notifications, note)
		_ = db.SetNotifyTime(pushCooldownKey(sessionID))
	}
}

// AllowedForConv evaluates the per-agent / per-group notification
// filters for an agent. conv-id is only the resolution input: the
// function resolves it to the stable actor once at the top (JOH-324) and
// keys the whole decision on that agent_id, so a mute set on the agent
// survives reincarnate / /clear conv rotation. The decision ladder:
//
//  1. A per-agent pref (agent_notify_prefs) wins outright: 'off'
//     silences the agent, 'on' forces notifications even when a
//     containing group is muted.
//  2. Otherwise the agent inherits from its groups: if ANY active
//     (non-archived) group containing it has notify_enabled = false,
//     the agent is silenced — muting a group reliably silences its
//     members.
//  3. No pref, no muted group (including "not an agent at all") →
//     allowed.
//
// The global config.notifications.enabled master switch sits ABOVE
// this and is checked by the caller (OnStateTransition) — a per-agent
// 'on' does not override a globally-off config. Fails open: a DB error,
// an empty convID, or a conv that isn't (yet) an agent never suppresses
// a notification, so filtering degrades to the historical
// notify-everything behaviour.
func AllowedForConv(convID string) bool {
	if convID == "" {
		return true
	}
	// Resolve conv→agent once at the boundary so the pref and group
	// lookups below both key on the same stable actor. Fail open on a
	// resolution error or a not-yet-enrolled conv.
	agentID, err := db.AgentIDForConv(convID)
	if err != nil || agentID == "" {
		return true
	}
	mode, err := db.GetAgentNotifyPref(agentID)
	if err != nil {
		// Fail open right here: falling through to the group check
		// could return false on a muted group even though the human
		// may have set a (now unreadable) 'on' override.
		return true
	}
	switch mode {
	case db.NotifyPrefOff:
		return false
	case db.NotifyPrefOn:
		return true
	}
	groups, err := db.ListGroupsForAgent(agentID)
	if err != nil {
		return true
	}
	for _, g := range groups {
		if !g.IsArchived() && !g.NotifyEnabled {
			return false
		}
	}
	return true
}

// harnessLabel maps a session's harness id to the label used in the
// notification banner title. The empty harness defaults to
// "Claude" so Claude Code notifications — and harness-neutral callers
// like the task runner and rate-limit warnings, which go through Send —
// read exactly as before.
func harnessLabel(harness string) string {
	switch harness {
	case "codex": // session.SessionState.Harness for OpenAI Codex CLI
		return "Codex"
	case "gemini":
		return "Gemini"
	case "copilot":
		return "Copilot"
	case "opencode":
		return "OpenCode"
	case "pi":
		return "pi"
	case "vibe":
		return "Vibe"
	case "shell": // session.ShellHarnessName for a plain interactive shell
		return "Shell"
	case "claude", "":
		return "Claude"
	default:
		return "tclaude"
	}
}

// notificationTitle composes the banner title from the harness label and
// the human-readable status, truncated to the platform title budget.
func notificationTitle(harness, status string) string {
	return truncate(fmt.Sprintf("%s: %s", harnessLabel(harness), status), notifyTitleMaxLen)
}

// formatStatus returns a human-readable status string.
func formatStatus(status string) string {
	switch status {
	case "working":
		return "Working"
	case "idle":
		return "Idle"
	case "main_agent_idle":
		return "Main agent idle, subagents running"
	case "awaiting_permission":
		return "Awaiting permission"
	case "awaiting_input":
		return "Awaiting input"
	case "error":
		return "Error"
	case "exited":
		return "Exited"
	case "crashed":
		return "Crashed"
	case "crash loop / backoff":
		return "Crash loop / backoff"
	default:
		return status
	}
}

// Send actually sends the notification, attributing the banner to Claude
// Code (the historical default). Callers that know the session's harness
// reach the harness-aware path through OnStateTransition instead.
func Send(sessionID, status, cwd, convTitle string) {
	_ = sendWithHarness(sessionID, status, cwd, convTitle, "")
}

// sendWithHarness builds and dispatches a notification, attributing the
// banner title to the session's harness ("Codex: …" vs "Claude: …").
func sendWithHarness(sessionID, status, cwd, convTitle, harness string) int64 {
	slog.Debug("sending notification",
		"sessionID", sessionID,
		"status", status,
		"cwd", cwd,
		"convTitle", convTitle,
		"harness", harness,
	)

	// Build notification content
	projectName := projectName(cwd)

	title := notificationTitle(harness, status)

	// Build body: ID | Project - conversation title
	var body string
	if convTitle != "" {
		body = fmt.Sprintf("%s | %s - %s", shortID(sessionID), projectName, convTitle)
	} else {
		body = fmt.Sprintf("%s | %s", shortID(sessionID), projectName)
	}
	body = truncate(body, notifyBodyMaxLen)

	return dispatch(sessionID, title, body)
}

// projectName is the banner's name for a session's directory.
func projectName(cwd string) string {
	name := filepath.Base(cwd)
	if name == "" || name == "." {
		return "unknown"
	}
	return name
}

// dispatch delivers an already-formatted notification through the
// configured channel(s) — see config.NotificationConfig.Delivery. The OS
// channel is a custom notification_command if one is set, otherwise the
// platform default (D-Bus / toast / terminal-notifier); the browser
// channel queues the banner for the agentd dashboard to raise. sessionID
// drives the click-to-focus action on both. Shared by Send and
// SendHumanMessage so every caller honors delivery identically.
//
// Delivery failure falls back to stderr, but only when NO channel got the
// notification out — a queued browser banner is a real delivery, so a
// missing D-Bus under "both" must not print a scary fallback line.
//
// It returns the browser queue's id for the notification, or 0 when it was
// not queued for the browser: a push of the same notification takes it, so a
// device that gets both shows one banner (pwa/sw.js, browser-notify.js).
func dispatch(sessionID, title, body string) int64 {
	cfg, cfgErr := config.Load()
	var n *config.NotificationConfig
	if cfgErr == nil {
		n = cfg.Notifications
	}

	delivered := false
	var browserID int64
	if n.DeliverToBrowser() {
		if id, err := db.EnqueueBrowserNotificationID(sessionID, title, body); err != nil {
			slog.Warn("queueing browser notification failed", "err", err, "title", title)
		} else {
			delivered = true
			browserID = id
		}
	}
	if n.DeliverToOS() {
		var err error
		if n != nil && len(n.NotificationCommand) > 0 {
			err = runNotificationCommand(n.NotificationCommand, sessionID, title, body)
		} else {
			err = sendToDesktop(sessionID, title, body)
		}
		if err == nil {
			delivered = true
		}
	}
	if !delivered {
		// Final fallback to stderr
		fmt.Fprintf(os.Stderr, "[notify] %s: %s\n", title, body)
	}
	return browserID
}

// SendHumanMessage raises an OS notification for a `tclaude agent
// notify-human` message — the desktop companion to the dashboard
// Messages tab, so the human sees an agent's ping off the busy terminal.
//
// It no-ops unless notifications are enabled AND the human_messages knob
// is on (see config.NotificationConfig.NotifyHumanMessages) — mirroring
// how OnStateTransition self-gates on config, so callers stay dumb.
//
// senderSessionID, when non-empty, makes the notification click-to-focus
// the sending agent's terminal — the OS-notification twin of the
// dashboard's per-message Focus button. Pass "" when the sender has no
// live session; the notification still fires, just non-clickable.
func SendHumanMessage(senderSessionID, fromTitle, group, subject, body string) {
	sendHumanMessage(config.PushHumanMessages, senderSessionID, fromTitle, group, subject, body)
}

// SendHumanQuestion is SendHumanMessage for a message that waits on the
// operator's answer: a decision card, or a process step waiting on a
// person. The desktop treats it as any message; a push files it under
// operator_questions, which is on by default, and opens link (the
// dashboard path that answers it, "" for the Messages tab).
func SendHumanQuestion(link, senderSessionID, fromTitle, group, subject, body string) {
	sendHumanMessageAt(config.PushOperatorQuestions, link, senderSessionID, fromTitle, group, subject, body)
}

// DecisionLink is the dashboard path that opens decision id's form: the
// link a question's push opens.
func DecisionLink(id int64) string { return fmt.Sprintf("/?decide=%d", id) }

// SendOperatorQuestion pushes a taskboard ask-operator question: who asks,
// in which group, and the question's title. askerID names the asker for the
// per-asker collapse (its conversation, or a federation peer's author); with
// none, the question is not collapsed. It has no desktop banner (the Task
// board and its Needs-you count are the desktop's surface); it no-ops
// unless operator_questions is on for push.
func SendOperatorQuestion(askerID, fromTitle, group, question string) {
	cfg, err := config.Load()
	if err != nil {
		return
	}
	note := humanMessagePushNote(config.PushOperatorQuestions, fromTitle, group, question)
	note.asker = askerKey(askerID, group)
	note.urgency = "high"
	queuePush(cfg.Notifications, note)
}

// SendChatPost pushes a post of the chat that is meant for the operator: what
// happened ("ann asks you"), the place, and the dashboard path that opens it. As
// with every push, the text of the post is not in it. The posts of a channel
// collapse as an asker's questions do. It has no desktop banner; it no-ops unless
// chat_posts is on for push.
func SendChatPost(channelID, what, place, link string) {
	cfg, err := config.Load()
	if err != nil {
		return
	}
	queuePush(cfg.Notifications, pushNote{category: config.PushChatPosts, title: "tclaude: " + what, body: place, url: link, urgency: "high",
		asker: askerKey("chat:"+channelID, ""), question: what, many: "posts for you, " + place})
}

func sendHumanMessage(category, senderSessionID, fromTitle, group, subject, body string) {
	sendHumanMessageAt(category, "", senderSessionID, fromTitle, group, subject, body)
}

func sendHumanMessageAt(category, link, senderSessionID, fromTitle, group, subject, body string) {
	cfg, err := config.Load()
	if err != nil {
		return
	}
	// A push carries who and the subject, never the message itself.
	note := humanMessagePushNote(category, fromTitle, group, subject)
	if link != "" {
		note.url = link
	}
	note.asker = askerKey(senderSessionID, group)
	if category == config.PushOperatorQuestions {
		note.urgency = "high"
	}
	if cfg.Notifications.NotifyHumanMessages() {
		title, notifBody := formatHumanMessage(fromTitle, group, subject, body)
		slog.Debug("sending human-message notification",
			"senderSessionID", senderSessionID, "from", fromTitle, "group", group)
		note.browserID = dispatch(senderSessionID, title, notifBody)
	}
	queuePush(cfg.Notifications, note)
}

// humanMessagePushNote is a notify-human message as a push: the subject (or
// "<who> messaged you") and who sent it.
func humanMessagePushNote(category, fromTitle, group, subject string) pushNote {
	who := strings.TrimSpace(fromTitle)
	if who == "" {
		who = "An agent"
	}
	if g := strings.TrimSpace(group); g != "" {
		who += " · " + g
	}
	title := "tclaude: " + who + " messaged you"
	if s := strings.TrimSpace(subject); s != "" {
		title = "tclaude: " + s
	}
	return pushNote{category: category, title: title, body: who, url: "/messages", urgency: "normal",
		who: who, question: strings.TrimSpace(subject)}
}

// askerKey is the per-asker collapse's key: a stable id of the asker (a
// session, a conversation, a peer's author) with the group, or "" when
// there is no id, so askers without one are never lumped together.
func askerKey(id, group string) string {
	if strings.TrimSpace(id) == "" {
		return ""
	}
	return strings.TrimSpace(id) + "\x00" + strings.TrimSpace(group)
}

// SendAccessRequest raises an optional OS notification for an agent
// --ask-human approval request. It no-ops unless notifications.enabled and
// agent.access_request_system_notification are both true; the dashboard's
// Messages tab remains the primary surface either way.
func SendAccessRequest(senderSessionID, fromTitle, group, perm, path string) {
	cfg, err := config.Load()
	if err != nil || cfg.Notifications == nil || !cfg.Notifications.Enabled {
		return
	}
	who := strings.TrimSpace(fromTitle)
	if who == "" {
		who = "An agent"
	}
	// A push names who asks and for what, never the request's path or body.
	pushBody := who + " is requesting access"
	if p := strings.TrimSpace(perm); p != "" {
		pushBody = who + " asks for " + p
	}
	if g := strings.TrimSpace(group); g != "" {
		pushBody += " · " + g
	}
	note := pushNote{category: config.PushAccessRequests, title: "tclaude: access request", body: pushBody, url: "/messages", urgency: "high"}
	defer func() { queuePush(cfg.Notifications, note) }()
	if !cfg.AccessRequestSystemNotification() {
		return
	}
	title := truncate("tclaude: access request", notifyTitleMaxLen)
	var b strings.Builder
	b.WriteString(who)
	if p := strings.TrimSpace(perm); p != "" {
		b.WriteString(" requests ")
		b.WriteString(p)
	} else {
		b.WriteString(" is requesting access")
	}
	if endpoint := strings.TrimSpace(path); endpoint != "" {
		b.WriteString("\n")
		b.WriteString(endpoint)
	}
	if g := strings.TrimSpace(group); g != "" {
		b.WriteString("\n")
		b.WriteString(g)
	}
	note.browserID = dispatch(senderSessionID, title, truncate(b.String(), notifyBodyMaxLen))
}

// SendPresentedPR raises an optional OS notification for a `tclaude agent
// present-pr` presentation — the desktop companion to the PR badge on the
// agent's dashboard row, so the human sees a review request off the busy
// terminal. It no-ops unless notifications.enabled and
// agent.present_pr_notification are both true; the dashboard badge remains
// the primary surface either way.
//
// agentSessionID, when non-empty, makes the notification click-to-focus the
// presenting agent's terminal. agentTitle/group attribute the PR to the
// agent whose row carries it — which, when a manager presents on another
// agent's behalf, is the target rather than the caller.
func SendPresentedPR(agentSessionID, agentTitle, group, prURL, summary string) {
	cfg, err := config.Load()
	if err != nil || cfg.Notifications == nil || !cfg.Notifications.Enabled {
		return
	}
	who := strings.TrimSpace(agentTitle)
	if who == "" {
		who = "An agent"
	}
	note := pushNote{category: config.PushPresentPR, title: "tclaude: pull request", body: who + " presented a pull request", url: "/", urgency: "normal"}
	defer func() { queuePush(cfg.Notifications, note) }()
	if !cfg.PresentPRNotification() {
		return
	}
	title, notifBody := formatPresentedPR(agentTitle, group, prURL, summary)
	slog.Debug("sending presented-PR notification",
		"agentSessionID", agentSessionID, "agent", agentTitle, "group", group, "url", prURL)
	note.browserID = dispatch(agentSessionID, title, notifBody)
}

// formatPresentedPR builds the title/body of a presented-PR notification.
// The body leads with who presented, then the URL, then the optional
// summary and group. who falls back to a generic phrase when the agent
// title is unknown.
//
// The URL is the point of the banner — it is what the human copies and
// acts on — so a half-truncated one is worthless. A presented URL may be
// up to maxAgentPRURLLen (2048) bytes while a banner body caps at
// notifyBodyMaxLen (1024) runes, so the optional trailers are appended
// only while they still fit whole, rather than pushing the URL past the
// cut. Nothing can save a URL that is itself over the cap; a banner cannot
// display one at all.
func formatPresentedPR(agentTitle, group, prURL, summary string) (title, notifBody string) {
	who := strings.TrimSpace(agentTitle)
	if who == "" {
		who = "An agent"
	}
	title = truncate("tclaude: pull request", notifyTitleMaxLen)

	// The URL is reserved its room FIRST. An agent title is free text (a
	// /rename can make it arbitrarily long), and letting the attribution
	// take unlimited space would push a perfectly short URL past the cut,
	// leaving a banner that names who but cannot be acted on.
	attribution := who + " presented a pull request"
	body := attribution
	if u := strings.TrimSpace(prURL); u != "" {
		urlLine := "\n" + u
		switch budget := notifyBodyMaxLen - utf8.RuneCountInString(urlLine); {
		case budget <= 0:
			// The URL alone fills the banner; no attribution can fit in
			// front of it, so give the URL every rune there is.
			body = u
		default:
			body = truncate(attribution, budget) + urlLine
		}
	}
	// Each trailer is all-or-nothing: a summary too long to fit is skipped
	// rather than truncated mid-word, and skipping it still leaves room for
	// the (short) group line behind it.
	for _, trailer := range []struct{ prefix, value string }{
		{"\n", strings.TrimSpace(summary)},
		{"\n— ", strings.TrimSpace(group)},
	} {
		if trailer.value == "" {
			continue
		}
		line := trailer.prefix + trailer.value
		if utf8.RuneCountInString(body)+utf8.RuneCountInString(line) > notifyBodyMaxLen {
			continue
		}
		body += line
	}
	return title, truncate(body, notifyBodyMaxLen)
}

// formatHumanMessage builds the title/body of a human-message
// notification. The title carries the subject (or a "messaged you"
// attribution when there is none); the body carries the message, prefixed
// by the sender when a subject occupied the title, and suffixed by the
// group — truncated to the same caps as Send so an over-long message
// can't overflow the banner. who falls back to a generic phrase when the
// sender title is unknown.
func formatHumanMessage(fromTitle, group, subject, body string) (title, notifBody string) {
	who := strings.TrimSpace(fromTitle)
	if who == "" {
		who = "An agent"
	}

	if s := strings.TrimSpace(subject); s != "" {
		title = truncate("tclaude: "+s, notifyTitleMaxLen)
	} else {
		title = truncate(fmt.Sprintf("tclaude: %s messaged you", who), notifyTitleMaxLen)
	}

	var b strings.Builder
	trimmedBody := strings.TrimSpace(body)
	if s := strings.TrimSpace(subject); s != "" {
		// Title already carries the subject; lead the body with the
		// sender so the human knows who, even when the subject is set.
		b.WriteString(who)
		// A notification may carry a subject and an attachment but no body.
		// The banner then says who sent it, with no dangling "…: " where the
		// message would have been.
		if trimmedBody != "" {
			b.WriteString(": ")
		}
	}
	b.WriteString(trimmedBody)
	if g := strings.TrimSpace(group); g != "" {
		b.WriteString("\n— ")
		b.WriteString(g)
	}
	notifBody = truncate(b.String(), notifyBodyMaxLen)
	return title, notifBody
}

const (
	// D-Bus spec has no hard title limit, but some implementations truncate around 120 chars.
	notifyTitleMaxLen = 120
	notifyBodyMaxLen  = 1024
)

// shortID returns a shortened session ID for display.
func shortID(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[:8]
}

// truncate shortens s to at most maxLen runes, appending … if cut.
// Operates on runes to avoid splitting multi-byte characters.
func truncate(s string, maxLen int) string {
	runes := []rune(s)
	if len(runes) <= maxLen || maxLen <= 0 {
		return s
	}
	return string(runes[:maxLen-1]) + "…"
}

// errRefusedInTest is what a test binary gets instead of a notification on the desktop.
var errRefusedInTest = errors.New("no desktop notification from a test binary")

// sendToDesktop is platformSend, but not in a test binary: on Linux that starts this program
// again with "session notify-listen", and a test binary takes no such command but runs all its
// tests once more, on its own and for as long as they take.
func sendToDesktop(sessionID, title, body string) error {
	if testing.Testing() {
		return errRefusedInTest
	}
	return platformSend(sessionID, title, body)
}

// runNotificationCommand is the OS channel's custom-command runner. Delivery
// tests swap it to observe routing without spawning a process, whose
// start-up can outlast the 5s deadline on a saturated CI runner.
var runNotificationCommand = runCustomCommand

// runCustomCommand executes a custom notification command, passing notification
// data as JSON on stdin. The JSON structure is always:
//
//	{"title":"...","body":"...","sessionID":"..."}
//
// The command is specified as a slice (program + arguments); no placeholder
// substitution is performed on the arguments. The command must complete within
// 5 seconds; a warning is logged if it times out.
func runCustomCommand(cmdTemplate []string, sessionID, title, body string) error {
	if len(cmdTemplate) == 0 {
		return fmt.Errorf("empty notification command")
	}

	payload := map[string]string{
		"title":     title,
		"body":      body,
		"sessionID": sessionID,
	}
	jsonData, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal notification payload: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var stdout, stderr bytes.Buffer
	cmd := executil.CommandContextWithGrace(ctx, time.Second, cmdTemplate[0], cmdTemplate[1:]...)
	cmd.Stdin = io.MultiReader(bytes.NewReader(jsonData), bytes.NewReader([]byte{'\n'}))
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		slog.Warn("notification command timed out", "cmd", cmdTemplate[0], "stdout", stdout.String(), "stderr", stderr.String())
		return ctx.Err()
	}
	if err != nil {
		slog.Warn("notification command error", "err", err, "stdout", stdout.String(), "stderr", stderr.String())
	}
	return err
}
