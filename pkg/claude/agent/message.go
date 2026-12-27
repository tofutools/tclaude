package agent

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"unicode"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/common"
	"golang.org/x/text/unicode/norm"
)

// queuedState renders durable inbox acceptance. pending is the recipient's
// unprocessed regular-message backlog INCLUDING this message, so pending-1 is
// how many earlier messages remain. Nudge delivery happens asynchronously and
// may be deliberately skipped while the target is offline.
func queuedState(pending int) string {
	if pending > 1 {
		return fmt.Sprintf("saved; %d earlier message(s) pending", pending-1)
	}
	return "saved to target inbox"
}

type messageParams struct {
	Target    string   `pos:"true" optional:"true" help:"Target conv (UUID/prefix/title), 'group:<name|id>' to broadcast, bare 'group:' for your own group, or member@peer / group:<group>@peer for a federated recipient (or use --to / --recipient)"`
	Text      string   `pos:"true" optional:"true" help:"Message body (or use --body / --stdin / --file)"`
	Body      string   `long:"body" optional:"true" help:"Message body as a flag instead of positional text"`
	Subject   string   `long:"subject" short:"s" optional:"true" help:"Optional subject line"`
	Stdin     bool     `long:"stdin" help:"Read body from stdin"`
	File      string   `long:"file" short:"f" optional:"true" help:"Read body from a file ('-' reads stdin). Sidesteps shell quoting — best for long, multi-line, or backtick-containing bodies (the shell eats backticks from an inline body)."`
	Cc        []string `long:"cc" optional:"true" help:"CC recipient (title / conv-id / 8+-char prefix). Repeatable. Each gets its own row + nudge; the To and CC audience appears on every recipient's view."`
	Role      string   `long:"role" optional:"true" help:"With a 'group:' target, broadcast only to members holding this role (case-insensitive). Error on a 1:1 target."`
	Gen       string   `long:"gen" optional:"true" help:"Deliver to a SPECIFIC previous generation of the target agent: a conv-id that must belong to the agent the target resolves to. Normally a message follows the agent to its current generation; --gen pins it to that exact past conv. Direct (non-group, non-cc) sends only."`
	To        string   `long:"to" optional:"true" help:"Target recipient as a flag instead of the first positional argument"`
	Recipient string   `long:"recipient" optional:"true" help:"Target recipient as a flag instead of the first positional argument (alias of --to)"`
	Key       string   `long:"key" optional:"true" help:"With a chat channel: your own key for this post. A second send with it posts nothing and gives the first post back."`
	Attach    []string `long:"attach" collection:"array" short:"a" optional:"true" help:"Attach a file you can read (repeatable, 20 files of any type and 256 MiB at most together). Not on group messages. To a remote member@peer, who must be in a group that accepts attachments, 4 files and 512 KiB at most; images, text, data and PDF."`
	// Last, so that they take no short flag from those above.
	Thread string `long:"thread" optional:"true" help:"With a chat channel: answer in the thread that this post (po_…) is in or starts"`
	Ask    string `long:"ask" optional:"true" help:"With a chat channel: ask an agent of the group, or 'operator'. The thread waits for them until they answer in it."`
	Done   bool   `long:"done" optional:"true" help:"With --thread: mark the thread done with this answer"`

	Option    []string `long:"option" collection:"array" optional:"true" help:"With --ask: a choice to pick from, \"Label\" or \"Label: description\" (split at the first colon and space; repeat, 2 to 6)"`
	Multi     bool     `long:"multi" optional:"true" help:"With --option: several can be picked"`
	Recommend int      `long:"recommend" optional:"true" help:"With --option: the number of the one you recommend, from 1"`
	Pick      string   `long:"pick" optional:"true" help:"With --thread, when its question asks you and gives options: the number of the one you pick, from 1 (several with commas if it allows that). A text besides is optional"`
	DryRun    bool     `long:"dry-run" help:"With a chat channel: post nothing, and say whom it would tell"`
	JSON      bool     `long:"json" help:"With a chat channel: print the answer as JSON, with the post's id and its link in the dashboard"`
	Absent    string   `long:"absent" optional:"true" help:"With a chat channel: what to do for each agent that the post names and that is not in the channel: 'add' it, 'invite' it, or 'dm' to send it the text as a direct message"`

	// Cobra's Changed state distinguishes an omitted recipient flag from an
	// explicitly empty one. Boa binds values into the public fields above;
	// messageCmd records presence here before runMessage validates them.
	toSet        bool
	recipientSet bool
	// chatOnly: never an ordinary message, also with the chat off.
	chatOnly bool
}

func messageCmd() *cobra.Command {
	return messageLikeCmd(boa.CmdT[messageParams]{
		Use:     "message",
		Aliases: []string{"msg", "send"},
		Short:   "Send a message to another agent (or 'group:<name|id>' to broadcast)",
		Long: "Persists the message in SQLite and asks the daemon to nudge a ready pane. Offline notification attempts are skipped while the durable unread inbox row remains available. " +
			"A target with 10 unprocessed regular messages applies backpressure: direct sends are rejected without writing a row, while group sends warn per full recipient and continue for available members. " +
			"A target prefixed with 'group:' fans out: one row per non-sender member, queueing each for delivery. The group can be named ('group:reviewers'), given by numeric id ('group:7'), or left empty ('group:') to mean your own group — the latter is an error unless you are a member of exactly one group. " +
			"The sender must be a member or owner of the group to broadcast. Add --role to broadcast only to members holding a given role. " +
			"With the chat on (features.chat), 'ch:<channel>' posts in a channel instead, for everybody in it to read, and 'dm:operator' writes to the operator; see `tclaude agent chat --help`. A message to one agent ('ann' or 'dm:ann') and the replies to it are then also in the chat, as direct messages of the two.",
	}, runMessage)
}

// messageLikeCmd is `agent message`, or another name for it.
func messageLikeCmd(cmd boa.CmdT[messageParams], run func(*messageParams, io.Writer, io.Writer, io.Reader) int) *cobra.Command {
	return boa.CmdT[messageParams]{
		Use: cmd.Use, Aliases: cmd.Aliases, Short: cmd.Short, Long: cmd.Long,
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *messageParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Target).SetAlternativesFunc(completePositionalMessageTarget)
			boa.GetParamT(ctx, &p.To).SetAlternativesFunc(completeMessageTargets)
			boa.GetParamT(ctx, &p.Recipient).SetAlternativesFunc(completeMessageTargets)
			boa.GetParamT(ctx, &p.Cc).SetAlternativesFunc(completeConvSelectors)
			boa.GetParamT(ctx, &p.Role).SetAlternativesFunc(completeRoles)
			return nil
		},
		RunFunc: func(p *messageParams, cmd *cobra.Command, _ []string) {
			recordMessageTargetFlags(p, cmd)
			chatExit(run(p, cliStdout, cliStderr, os.Stdin))
		},
	}.ToCobra()
}

func recordMessageTargetFlags(p *messageParams, cmd *cobra.Command) {
	p.toSet = cmd.Flags().Changed("to")
	p.recipientSet = cmd.Flags().Changed("recipient")
}

// completePositionalMessageTarget offers recipient selectors only while the
// first positional argument is actually the recipient. Once a recipient flag
// is present, that position is the free-form body and should not suggest peers.
func completePositionalMessageTarget(cmd *cobra.Command, args []string, toComplete string) []string {
	if cmd.Flags().Changed("to") || cmd.Flags().Changed("recipient") {
		return nil
	}
	return completeMessageTargets(cmd, args, toComplete)
}

func runMessage(p *messageParams, stdout, stderr io.Writer, stdin io.Reader) int {
	if err := normalizeMessageTarget(p); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	// --role only narrows a group: multicast. On a 1:1 target there is
	// no member set to filter — fail fast with a clear message before
	// the daemon round-trip (the daemon enforces the same rule).
	if p.Role != "" && !strings.HasPrefix(p.Target, "group:") {
		fmt.Fprintf(stderr, "Error: --role is only valid with a 'group:' multicast target\n")
		return rcInvalidArg
	}
	// --gen pins delivery to one agent's specific past generation; it is
	// meaningless for a group: fan-out or a --cc multi-send. Fail fast before
	// the daemon round-trip (the daemon enforces the same rule).
	if p.Gen != "" && (strings.HasPrefix(p.Target, "group:") || len(p.Cc) > 0) {
		fmt.Fprintf(stderr, "Error: --gen is only valid on a direct (non-group, non-cc) send\n")
		return rcInvalidArg
	}
	if !isChatTarget(p.Target) {
		for flag, set := range map[string]bool{"--key": p.Key != "", "--thread": p.Thread != "", "--ask": p.Ask != "", "--done": p.Done, "--dry-run": p.DryRun, "--json": p.JSON,
			"--option": len(p.Option) > 0, "--multi": p.Multi, "--recommend": p.Recommend != 0, "--pick": p.Pick != "", "--absent": p.Absent != ""} {
			if set {
				fmt.Fprintf(stderr, "Error: %s is only valid with a chat channel (ch:name)\n", flag)
				return rcInvalidArg
			}
		}
	}
	body, status := "", rcOK
	// A post in the chat can be files or a pick alone.
	filesOnly := isChatTarget(p.Target) && (len(p.Attach) > 0 || p.Pick != "") && p.Text == "" && p.Body == "" && !p.Stdin && p.File == ""
	if !filesOnly {
		body, status = readBody(p, stdin, stderr)
	}
	if status != rcOK {
		return status
	}
	if strings.TrimSpace(body) == "" && !filesOnly {
		fmt.Fprintf(stderr, "Error: message body is empty\n")
		return rcInvalidArg
	}

	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	if isChatTarget(p.Target) {
		if rc, handled := runMessageChat(p, body, stdout, stderr); handled {
			return rc
		}
		if p.chatOnly || p.DryRun || p.JSON || p.Absent != "" {
			return chatOffError(stderr)
		}
		if filesOnly {
			fmt.Fprintf(stderr, "Error: message body is empty\n")
			return rcInvalidArg
		}
	}
	return runMessageDaemon(p, body, stdout, stderr)
}

// normalizeMessageTarget resolves the recipient from either the traditional
// first positional argument or one of the explicit flag forms. Boa binds
// positional arguments before command execution, so with --to / --recipient
// the first positional value lands in Target even though it is semantically the
// message body. Shift it into Text before the normal body-source validation.
func normalizeMessageTarget(p *messageParams) error {
	flagTarget := ""
	flagName := ""
	toSet := p.toSet || p.To != ""
	recipientSet := p.recipientSet || p.Recipient != ""
	if toSet && recipientSet {
		return fmt.Errorf("pass only one of --to or --recipient")
	}
	if toSet {
		if strings.TrimSpace(p.To) == "" {
			return fmt.Errorf("--to requires a non-empty recipient")
		}
		flagTarget = p.To
		flagName = "--to"
	}
	if recipientSet {
		if strings.TrimSpace(p.Recipient) == "" {
			return fmt.Errorf("--recipient requires a non-empty recipient")
		}
		flagTarget = p.Recipient
		flagName = "--recipient"
	}

	if flagTarget == "" {
		if strings.TrimSpace(p.Target) == "" {
			return fmt.Errorf("provide a recipient as the first positional argument, --to, or --recipient (for a chat channel write ch:name: a shell drops an unquoted #name and all that follows)")
		}
		return nil
	}
	if p.Text != "" {
		return fmt.Errorf("%s accepts at most one positional argument (the message body)", flagName)
	}
	if p.Target != "" {
		p.Text = p.Target
	}
	p.Target = flagTarget
	return nil
}

func runMessageDaemon(p *messageParams, body string, stdout, stderr io.Writer) int {
	var resp struct {
		ID             int64  `json:"id,omitempty"`
		Queued         bool   `json:"queued,omitempty"`
		Pending        int    `json:"pending,omitempty"`
		ViaGroup       string `json:"via_group"`
		RedirectedFrom string `json:"redirected_from,omitempty"`
		// Remote (federated) sends answer with the queued envelope.
		EnvelopeID string `json:"envelope_id,omitempty"`
		To         string `json:"to,omitempty"`
		State      string `json:"state,omitempty"`
		Connected  bool   `json:"hub_connected,omitempty"`
		Cc         []struct {
			To         string `json:"to"`
			EnvelopeID string `json:"envelope_id"`
			State      string `json:"state"`
		} `json:"cc,omitempty"`
		Recipients []struct {
			EnvelopeID     string `json:"envelope_id,omitempty"`
			ConvID         string `json:"conv_id"`
			AgentID        string `json:"agent_id,omitempty"`
			Title          string `json:"title,omitempty"`
			MessageID      int64  `json:"message_id"`
			Queued         bool   `json:"queued"`
			Pending        int    `json:"pending,omitempty"`
			QueueFull      bool   `json:"queue_full,omitempty"`
			Limit          int    `json:"limit,omitempty"`
			Error          string `json:"error,omitempty"`
			RedirectedFrom string `json:"redirected_from,omitempty"`
		} `json:"recipients,omitempty"`
		FileLinks *notifyHumanFileOffer `json:"file_links,omitempty"`
	}
	payload := map[string]any{
		"to":      p.Target,
		"subject": p.Subject,
		"body":    body,
	}
	if len(p.Cc) > 0 {
		payload["cc"] = p.Cc
	}
	if p.Role != "" {
		payload["role"] = p.Role
	}
	if p.Gen != "" {
		payload["gen"] = p.Gen
	}
	rc, err := sendMessageWithFiles("/v1/messages", payload, p.Attach, append([]string{p.Target}, p.Cc...), &resp, stderr)
	if rc != rcOK {
		return rc
	}
	if de, ok := err.(*DaemonError); ok && de.Code == "ambiguous" {
		fmt.Fprintf(stderr, "%s\n", de.Msg)
		return rcAmbiguous
	}
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	// Discriminate on the request, not the response. The daemon's
	// Recipients slice gets `omitempty`'d when empty (single-member
	// group), so checking response shape would misroute that case
	// into the direct-send branch. The CLI knows what it sent.
	//
	// `--cc` also fans out per-recipient (one row per To + each CC),
	// so we reuse the multicast rendering path in that case too.
	if resp.EnvelopeID != "" {
		hub := "hub connected"
		if !resp.Connected {
			hub = "hub not connected; it will be sent when the connection returns"
		}
		fmt.Fprintf(stdout, "Queued remote message to %s via group %q (envelope %s, %s; %s).\n", resp.To, resp.ViaGroup, resp.EnvelopeID, resp.State, hub)
		failed := 0
		for _, c := range resp.Cc {
			if c.EnvelopeID == "" {
				failed++
				fmt.Fprintf(stdout, "  cc %s: %s\n", c.To, c.State)
				continue
			}
			fmt.Fprintf(stdout, "  cc %s: envelope %s, %s\n", c.To, c.EnvelopeID, c.State)
		}
		if failed > 0 {
			fmt.Fprintf(stderr, "Warning: %d cc copy(ies) were not queued; see above.\n", failed)
			return rcIOFailure
		}
		fmt.Fprintln(stdout, "Track delivery with: tclaude federation outbox")
		return rcOK
	}
	isMulticast := strings.HasPrefix(p.Target, "group:")
	hasCC := len(p.Cc) > 0
	if isMulticast || hasCC {
		if len(resp.Recipients) == 0 {
			// Always state the resolved count so a typo'd --role reads
			// as a visible no-op rather than a silent one.
			if p.Role != "" {
				fmt.Fprintf(stdout, "0 recipients: no other members with role %q in group %q; nothing sent.\n", p.Role, resp.ViaGroup)
			} else {
				fmt.Fprintf(stdout, "0 recipients in group %q (you're the only member); nothing sent.\n", resp.ViaGroup)
			}
			return rcOK
		}
		// Each queued recipient has a durable inbox row. Nudge delivery is
		// asynchronous and independent from this per-recipient acceptance result.
		queued := 0
		for _, rcp := range resp.Recipients {
			if rcp.Queued {
				queued++
			}
		}
		header := "Broadcast"
		if hasCC && !isMulticast {
			header = "Sent (multi-recipient)"
		}
		// A --cc send whose primary routed off-group has an empty
		// via_group; multicast always has a real group.
		scope := ""
		if resp.ViaGroup != "" {
			scope = fmt.Sprintf(" via group %q", resp.ViaGroup)
		}
		notQueued := len(resp.Recipients) - queued
		failNote := ""
		if notQueued > 0 {
			failNote = fmt.Sprintf(", %d failed", notQueued)
		}
		fmt.Fprintf(stdout, "%s%s: %d recipients (%d saved to inbox%s).\n",
			header, scope, len(resp.Recipients), queued, failNote)
		for _, rcp := range resp.Recipients {
			name := rcp.Title
			if name == "" {
				name = "(unnamed)"
			}
			state := "not queued"
			if rcp.Queued {
				state = queuedState(rcp.Pending)
			} else if rcp.Error != "" {
				state = "not queued: " + rcp.Error
			}
			redirect := ""
			if rcp.RedirectedFrom != "" {
				// You addressed an old conv-id; the daemon walked the
				// chain and routed to the live successor. Surface the
				// hop so the sender can update their selector if they
				// were typing a stale UUID.
				redirect = fmt.Sprintf("  [redirected from %s, superseded]", short(rcp.RedirectedFrom))
			}
			if rcp.EnvelopeID != "" || (rcp.ConvID == "" && strings.Contains(rcp.AgentID, "@")) {
				// A remote recipient: queued in the federation outbox.
				if rcp.Queued {
					state = "queued remotely, envelope " + rcp.EnvelopeID
				}
				fmt.Fprintf(stdout, "  remote   %s  (%s)\n", name, state)
				continue
			}
			fmt.Fprintf(stdout, "  #%-6d %s  %s  (%s)%s\n", rcp.MessageID, shortAgentID(rcp.AgentID, rcp.ConvID), name, state, redirect)
		}
		offerChatFiles(resp.FileLinks, stdout, stderr)
		if notQueued > 0 {
			fmt.Fprintf(stderr, "Warning: %d recipient(s) were not queued; see per-recipient details above.\n", notQueued)
			if queued == 0 {
				return rcIOFailure
			}
		}
		return rcOK
	}
	// The row is durable before this returns. Pending describes the recipient's
	// regular-message backlog, independently of the best-effort tmux nudge.
	state := queuedState(resp.Pending)
	// An off-group send (the message.direct path) has no routing group;
	// render it as a direct message rather than `via group ""`.
	via := "directly"
	if resp.ViaGroup != "" {
		via = fmt.Sprintf("via group %q", resp.ViaGroup)
	}
	if resp.RedirectedFrom != "" {
		// Direct-send redirect: addressed conv was superseded; daemon
		// re-routed to the live successor. Surface the hop so the
		// sender can correct stale selectors.
		fmt.Fprintf(stdout, "Sent message #%d %s (%s) → redirected from %s, superseded by current target\n",
			resp.ID, via, state, short(resp.RedirectedFrom))
	} else {
		fmt.Fprintf(stdout, "Sent message #%d %s (%s)\n", resp.ID, via, state)
	}
	offerChatFiles(resp.FileLinks, stdout, stderr)
	return rcOK
}

// readBody resolves the single body source a send may carry: positional
// text, --body, --stdin, or --file. It is shared by `message` and `reply`,
// which expose the same four sources.
func readBody(p *messageParams, stdin io.Reader, stderr io.Writer) (string, int) {
	count := 0
	if p.Text != "" {
		count++
	}
	if p.Body != "" {
		count++
	}
	if p.Stdin {
		count++
	}
	if p.File != "" {
		count++
	}
	if count == 0 {
		fmt.Fprintf(stderr, "Error: provide positional text, --body, --stdin, or --file\n")
		return "", rcInvalidArg
	}
	if count > 1 {
		fmt.Fprintf(stderr, "Error: pass only one of positional text / --body / --stdin / --file\n")
		return "", rcInvalidArg
	}
	switch {
	case p.Stdin:
		data, err := io.ReadAll(stdin)
		if err != nil {
			fmt.Fprintf(stderr, "Error reading stdin: %v\n", err)
			return "", rcIOFailure
		}
		return string(data), rcOK
	case p.File == "-":
		// `--file -` is the universal "read stdin" convention, shared
		// with spawn / reincarnate / clone / cron add via resolveBodyInput.
		data, err := io.ReadAll(stdin)
		if err != nil {
			fmt.Fprintf(stderr, "Error reading stdin: %v\n", err)
			return "", rcIOFailure
		}
		return string(data), rcOK
	case p.File != "":
		data, err := os.ReadFile(p.File)
		if err != nil {
			fmt.Fprintf(stderr, "Error reading file %q: %v\n", p.File, err)
			return "", rcIOFailure
		}
		return string(data), rcOK
	case p.Body != "":
		return p.Body, rcOK
	}
	return p.Text, rcOK
}

// titleFor returns convID's cached display title using the same precedence as
// agent rosters: custom > pending name > summary > first prompt. It stays cheap
// (no conversation-store rescan) and returns "" when no name is known. The
// pending fallback is what lets receipts, nudges, and inbox audience headers
// name a freshly spawned Codex agent before its native title-store write lands.
func titleFor(convID string) string {
	if db.ImportedSender(convID) {
		return convID
	}
	row, _ := db.GetConvIndex(convID)
	return displayTitleFromParts(row, pendingName(convID))
}

func short(convID string) string {
	if len(convID) >= 8 {
		return convID[:8]
	}
	return convID
}

// shortAgentID is the narrow-table form of a stable agent_id: the `agt_`
// tag plus the first 8 hex of the suffix (12 chars). The full id is the
// canonical, copy-pasteable handle (shown in JSON / single-value outputs);
// this is the superficial display form used only where a wide column would
// wreck a multi-column table. Falls back to the conv-id prefix when the row
// carries no agent_id (a resolved candidate that isn't an agent).
func shortAgentID(agentID, convID string) string {
	if agentID == "" {
		if db.ImportedSender(convID) {
			return convID
		}
		return short(convID)
	}
	if len(agentID) >= 12 {
		return agentID[:12]
	}
	return agentID
}

// ShortAgentID is the exported form of shortAgentID, for daemon-side
// callers (e.g. the inbox/outbox list columns) that render a message's
// actor in a wide table by its stable short id.
func ShortAgentID(agentID, convID string) string {
	return shortAgentID(agentID, convID)
}

// nudgeSenderNameMax bounds the (mutable) sender title injected into a tmux
// nudge, so a pathologically long /rename can't blow up the bracketed line.
// The stable short agent_id that follows is already length-bounded.
const nudgeSenderNameMax = 32

// MessageSenderLabel renders a message's sender for an incoming-message
// tmux nudge as "name (agt_xxxxxxxx)" — the (truncated) current title plus
// the stable short agent_id. The agent_id is the durable, rotation-immune
// handle (JOH-27): unlike the old conv-id prefix it is safe to surface,
// since it does not become stale on the sender's next reincarnate/clear.
// The title is a friendly decoration, truncated so it can't dominate the
// line. Falls back to the bare short id when the sender has no indexed
// title, or one that passes for the operator, so the label is never empty.
func MessageSenderLabel(fromConv, fromAgent string) string {
	if db.ImportedSender(fromConv) {
		return fromConv
	}
	id := shortAgentID(fromAgent, fromConv)
	name := NoticeSenderName(TitleFor(fromConv))
	if name == "" {
		return id
	}
	return name + " (" + id + ")"
}

// NoticeSenderName is an agent's title as a notice names it: cleaned, cut, without
// what ends a field of the notice's header, and "" when it would pass for the
// operator.
func NoticeSenderName(title string) string {
	name := strings.Map(func(r rune) rune {
		if strings.ContainsRune("[];", r) {
			return ' '
		}
		return r
	}, title)
	name = truncate(sanitizeNudgeTitle(name), nudgeSenderNameMax)
	if PassesForOperator(title) || PassesForOperator(name) {
		return ""
	}
	return name
}

// PassesForOperator reports whether a reader could take an agent of this name for
// the human operator: by that word, by the name that the operator gave themselves, or with
// an "(operator)" behind or before another name, in brackets of any kind. Of the rest only its
// letters and digits count. So does a name that reads like somebody's on another machine
// (ElsewhereName), as "ann@laptop" when a machine of that name is linked, and one like "operator,
// from laptop".
func PassesForOperator(name string) bool {
	if passesForElsewhere(name) || operatorWordPattern.MatchString(onlyLetters(name, true)) || operatorInBrackets.MatchString(notLetters.ReplaceAllString(strings.Map(bracketSign, norm.NFKC.String(name)), " ")) {
		return true
	}
	spaced := func(s string) string {
		return strings.TrimSpace(notLetters.ReplaceAllString(strings.Map(bracketSign, norm.NFKC.String(s)), " "))
	}
	if operatorFrom.MatchString(spaced(name)) {
		return true
	}
	letters := onlyLetters(name, false)
	own := onlyLetters(db.OperatorName(), false)
	if own == "" {
		return false
	}
	if strings.HasPrefix(spaced(name), spaced(db.OperatorName())+" from ") {
		return true
	}
	before, is := strings.CutSuffix(letters, own)
	after, begins := strings.CutPrefix(letters, own)
	return letters == own || is && operatorWordPattern.MatchString(before) || begins && operatorWordPattern.MatchString(after)
}

var operatorWordPattern = regexp.MustCompile(`(^|\()(the)?(human)?operator(\(|$)`)

// Also with more in the brackets, as "(operator - away)": the word begins or ends what is in them.
var (
	operatorInBrackets = regexp.MustCompile(`\( *(the )?(human )?operator( |\(|$)|\(([^(]* )?operator *(\(|$)`)
	// As the operator is called at an answer from another machine.
	operatorFrom = regexp.MustCompile(`^(the )?(human )?operator from `)
	notLetters   = regexp.MustCompile(`[^\p{L}\p{N}(]+`)
)

// bracketSign is a small letter, "(" for a bracket of any kind, whichever way it opens, also
// for quotes and < > and |, or -1 for what nobody sees.
func bracketSign(r rune) rune {
	switch {
	case strings.ContainsRune("\u115f\u1160\u3164\uffa0", r) || unicode.In(r, unicode.Cf, unicode.Mn):
		return -1
	case unicode.In(r, unicode.Ps, unicode.Pe, unicode.Pi) || strings.ContainsRune("»›”<>|\"", r):
		return '('
	}
	return unicode.ToLower(r)
}

// onlyLetters is the name's letters and digits, small. brackets keeps those too, as bracketSign
// has them.
func onlyLetters(name string, brackets bool) string {
	return strings.Map(func(r rune) rune {
		if r = bracketSign(r); unicode.IsLetter(r) || unicode.IsDigit(r) || brackets && r == '(' {
			return r
		}
		return -1
	}, norm.NFKC.String(name))
}

// ShownTitle is an agent's title where people read it: its id in place of one that would pass
// for the operator.
func ShownTitle(title, id string) string {
	if id != "" && PassesForOperator(title) {
		return id
	}
	return title
}

// SenderTitle is TitleFor for a sender, "" when it would pass for the operator.
func SenderTitle(convID string) string {
	if db.ImportedSender(convID) {
		return convID
	}
	title := TitleFor(convID)
	if PassesForOperator(title) {
		return ""
	}
	return title
}

// sanitizeNudgeTitle strips control characters from a title before it is
// interpolated into a send-keys nudge. send-keys is an injection sink:
// CustomTitle is charset-gated at the /rename boundary, but the Summary /
// FirstPrompt fallbacks displayTitle can return are NOT — a freshly spawned
// agent that messages before its /rename lands carries a (often multi-line)
// spawn brief as its title, and a raw newline would submit a premature Enter
// in the recipient's pane. Control runes collapse to a space; surrounding
// space is trimmed. Length is bounded separately by truncate().
func sanitizeNudgeTitle(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s))
}

// onlineMark returns the single-cell glyph used in agent ls / groups
// members tables to flag online (live tmux session) conversations.
func onlineMark(online bool) string {
	if online {
		return "●"
	}
	return ""
}
