package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"io"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/table"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/common"
)

// Exit codes of the agent commands (MapDaemonErrorToRC maps a daemon error
// onto them):
//
//	0  success
//	1  not found
//	2  ambiguous selector
//	3  invalid argument
//	4  I/O failure: the daemon is unreachable, or failed the request
//	5  refused: a permission denial, or any 403 whose code is not one of
//	   the above (a 403 "route_group" mismatch stays 3). Before tcl-cezwhu
//	   a permission denial exited 4
const (
	rcOK         = 0
	rcNotFound   = 1
	rcAmbiguous  = 2
	rcInvalidArg = 3
	rcIOFailure  = 4
	rcAuth       = 5
)

// findClaudePID is the parent-process walker used to detect whether the
// invoker has a Claude Code ancestor. Indirected through a variable so
// tests can stub it (the test runner itself is usually a CC descendant).
var findClaudePID = session.FindClaudePID

// resolveAgentForResume implements session.AgentResumeResolver. Only a name or
// agent id counts. A conversation id or prefix stays subject to the project
// scope of --resume and names that exact conversation, so it's never a match
// here, and neither is the title of an old generation: forwarding either to the
// agent's latest generation would resume something the operator didn't name.
func resolveAgentForResume(selector string) (string, error) {
	if !strings.HasPrefix(selector, db.AgentIDPrefix) {
		if row, err := db.GetConvIndex(selector); err == nil && row != nil {
			return "", nil
		}
		if row, err := db.FindConvIndexByPrefix(selector); err == nil && row != nil {
			return "", nil
		}
	}
	res, matches, err := agentwire.TryResolve(selector)
	switch {
	case errors.Is(err, agentwire.ErrNoAgentMatch):
		return "", err
	case errors.Is(err, agentwire.ErrAmbiguous):
		for _, m := range matches {
			if isAgentHead(m.ConvID) {
				return "", fmt.Errorf("%q matches more than one agent or conversation; use the agent ID from `tclaude agent ls`", selector)
			}
		}
		return "", nil
	case err != nil || res == nil || !isAgentHead(res.ConvID):
		return "", nil
	}
	return res.ConvID, nil
}

// isAgentHead reports whether convID is the current generation of an agent.
func isAgentHead(convID string) bool {
	agentID, err := db.AgentIDForConv(convID)
	return err == nil && agentID != "" && db.ResolveLatestConv(convID) == convID
}

// CurrentConvID returns the conv-id of the conversation invoking the
// caller, expanded to a full UUID via the DB if necessary. Exported for
// callers outside this package.
func CurrentConvID() (string, error) {
	return agentwire.CurrentConvID()
}

// FreshBranch resolves convID to the git branch the agent is working
// on *now*. It returns agentwire.ResolveLocation's CurrentBranch — the branch of
// the dir the agent last edited a file in, which tracks the agent as
// it moves between sub-repos. When the agent hasn't edited anything
// yet (or the hook predates worktree tracking) this falls back to the
// launch dir's branch, so the value degrades sensibly rather than
// going blank. Returns "" when no branch can be determined.
//
// Prefer agentwire.ResolveLocation directly in any handler that also needs the
// startup branch or the directories; FreshBranch is the convenience
// shorthand for callers that only want the one value.
func FreshBranch(convID string) string {
	return agentwire.ResolveLocation(convID).CurrentBranch
}

// displayTitle returns the title we treat as the agent's name: custom title
// if set, else summary, else first prompt.
func displayTitle(r *db.ConvIndexRow) string {
	return db.AgentDisplayTitle(r, "")
}

// printAmbiguous writes the matching candidates so the user can disambiguate.
func printAmbiguous(out io.Writer, selector string, matches []*agentwire.Resolved) {
	fmt.Fprintf(out, "Error: selector %q matches %d conversations:\n", selector, len(matches))
	for _, m := range matches {
		title := agentwire.TitleFor(m.ConvID)
		fmt.Fprintf(out, "  %s  %s\n", m.ConvID[:8], title)
	}
	fmt.Fprintf(out, "Disambiguate by ID prefix.\n")
}

// --- whoami ---

type whoamiParams struct {
	Full bool `long:"full" help:"Show your whole setup: role, task link, profiles, directories, groups and links, effective permissions and their sources, the startup briefing and the reinject policy (needs self.introspect)"`
	JSON bool `long:"json" help:"With --full, output JSON"`
}

func whoamiCmd() *cobra.Command {
	return boa.CmdT[whoamiParams]{
		Use:         "whoami",
		Short:       "Print the current conversation's ID and display name",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *whoamiParams, _ *cobra.Command, _ []string) {
			if p.Full {
				os.Exit(RunWhoamiFull(p.JSON, cliStdout, cliStderr))
			}
			if p.JSON {
				fmt.Fprintln(cliStderr, "Error: --json goes with --full")
				os.Exit(rcInvalidArg)
			}
			os.Exit(runWhoami(cliStdout, cliStderr))
		},
	}.ToCobra()
}

// HumanIdentity is what whoami prints when the invocation is not from
// inside a Claude Code session — i.e. the coordinating human running
// tclaude directly from a shell.
const HumanIdentity = "<human>"

func runWhoami(stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	return runWhoamiDaemon(stdout, stderr)
}

func runWhoamiDaemon(stdout, stderr io.Writer) int {
	var resp struct {
		Predecessor  *db.FederationMoveLink `json:"predecessor,omitempty"`
		IsHuman      bool                   `json:"is_human"`
		AgentID      string                 `json:"agent_id"`
		ConvID       string                 `json:"conv_id"`
		Title        string                 `json:"title"`
		Phases       []string               `json:"phases"`
		PendingMorph *db.AgentPendingMorph  `json:"pending_morph,omitempty"`
		KeptGroups   []string               `json:"kept_permission_groups,omitempty"`
	}
	if err := DaemonGet("/v1/whoami", &resp); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if resp.IsHuman {
		fmt.Fprintln(stdout, HumanIdentity)
		return rcOK
	}
	title := resp.Title
	if title == "" {
		title = "(unnamed)"
	}
	// Lead with the stable agent_id; fall back to conv-id only if the
	// caller isn't enrolled as an agent yet.
	id := resp.AgentID
	if id == "" {
		id = resp.ConvID
	}
	fmt.Fprintf(stdout, "%s\t%s\n", id, title)
	if resp.Predecessor != nil {
		fmt.Fprintf(stdout, "  Predecessor: %s@%s\n", resp.Predecessor.Agent, resp.Predecessor.Instance)
	}
	// Advisory process (JOH-242): one line per group with a process, showing
	// its current phase.
	for _, ph := range resp.Phases {
		fmt.Fprintf(stdout, "  %s\n", ph)
	}
	if resp.PendingMorph != nil {
		fmt.Fprintf(stdout, "  %s\n", pendingMorphLine(resp.PendingMorph))
	}
	if len(resp.KeptGroups) > 0 {
		fmt.Fprintf(stdout, "  Kept group permissions (no longer a member): %s\n", strings.Join(resp.KeptGroups, ", "))
	}
	return rcOK
}

func runWhoamiDirect(stdout, stderr io.Writer) int {
	id, err := agentwire.CurrentConvID()
	if err != nil {
		// No conv-id resolvable. If there's no `claude` ancestor in the
		// process tree, the invoker is the human — say so.
		if findClaudePID() == 0 {
			fmt.Fprintln(stdout, HumanIdentity)
			return rcOK
		}
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcNotFound
	}
	row := agentwire.FreshConvRow(id)
	title := "(unnamed)"
	if row != nil {
		if t := displayTitle(row); t != "" {
			title = t
		}
	}
	// Lead with the stable agent_id when this conv is enrolled; otherwise
	// fall back to the conv-id (the direct path can run before enrollment).
	display := id
	if aid, _ := db.AgentIDForConv(id); aid != "" {
		display = aid
	}
	fmt.Fprintf(stdout, "%s\t%s\n", display, title)
	return rcOK
}

// --- lookup ---

type lookupParams struct {
	Selector string `pos:"true" help:"Conversation: UUID, prefix, or current title"`
}

func lookupCmd() *cobra.Command {
	return boa.CmdT[lookupParams]{
		Use:         "lookup",
		Short:       "Resolve an agent name (or ID prefix) to its stable agent_id",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *lookupParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Selector).SetAlternativesFunc(completeConvSelectors)
			return nil
		},
		RunFunc: func(p *lookupParams, _ *cobra.Command, _ []string) {
			os.Exit(runLookup(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runLookup(p *lookupParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	return runLookupDaemon(p, stdout, stderr)
}

func runLookupDaemon(p *lookupParams, stdout, stderr io.Writer) int {
	var resp struct {
		ConvID  string `json:"conv_id"`
		AgentID string `json:"agent_id"`
	}
	err := DaemonGet("/v1/lookup?selector="+url.QueryEscape(p.Selector), &resp)
	if de, ok := err.(*agentwire.DaemonError); ok && de.Code == "ambiguous" {
		// The daemon returns 409 with a candidates list. Surface the
		// candidates the same way the direct path does.
		fmt.Fprintf(stderr, "%s\n", de.Msg)
		return rcAmbiguous
	}
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintln(stdout, lookupID(resp.AgentID, resp.ConvID))
	return rcOK
}

func runLookupDirect(p *lookupParams, stdout, stderr io.Writer) int {
	r, matches, err := agentwire.ResolveSelector(p.Selector)
	if errors.Is(err, agentwire.ErrAmbiguous) {
		printAmbiguous(stderr, p.Selector, matches)
		return rcAmbiguous
	}
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcNotFound
	}
	fmt.Fprintln(stdout, lookupID(r.AgentID, r.ConvID))
	return rcOK
}

// lookupID is what `tclaude agent lookup` prints: the stable agent_id when
// the target is an agent (the canonical reference), else the conv-id for a
// plain conversation. Either is a valid selector for the rest of the CLI.
func lookupID(agentID, convID string) string {
	if agentID != "" {
		return agentID
	}
	return convID
}

// --- ls (peers in my groups) ---

type lsParams struct {
	Node    string `long:"node" optional:"true" help:"Read a live peer view by pinned instance ID or local label (operator only)"`
	NoCache bool   `long:"no-cache" help:"Force a fresh local status gather (debugging escape hatch; rate limited)"`
	Group   string `long:"group" optional:"true" help:"Only show agents in this group (name or numeric ID). Groups you cannot reach are never matchable, even when named explicitly."`
	State   string `long:"state" optional:"true" help:"Filter: online | offline"`
	JSON    bool   `long:"json" help:"Output JSON"`
	// Remote adds members of remote (federated) groups covered by the
	// listed groups. With --json the output becomes {"local":[…],"remote":[…]}.
	Remote bool `long:"remote" help:"Also list cached remote members (unaffected by --no-cache) covered by your peer-scoped grants (federation). With --json, output becomes {local, remote}"`
}

func lsCmd() *cobra.Command {
	return boa.CmdT[lsParams]{
		Use:         "ls",
		Short:       "List agents reachable to me (members of my groups)",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *lsParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Group).SetAlternativesFunc(completeReachableGroupNames)
			boa.GetParamT(ctx, &p.State).SetAlternativesFunc(completeStateFilterValues)
			return nil
		},
		RunFunc: func(p *lsParams, _ *cobra.Command, _ []string) {
			os.Exit(runLs(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

type peerEntry struct {
	FederationPresence *db.AgentFederationPresence `json:"federation_presence,omitempty"`
	TeleportPaused     string                      `json:"teleport_paused,omitempty"`
	Predecessor        *db.FederationMoveLink      `json:"predecessor,omitempty"`
	// AgentID is the stable, rotation-immune actor key — what `agent ls`
	// shows as the canonical ID. ConvID is the live generation behind it.
	AgentID string `json:"agent_id,omitempty"`
	ConvID  string `json:"conv_id"`
	Title   string `json:"title"`
	Role    string `json:"role,omitempty"`
	Descr   string `json:"descr,omitempty"`
	// Branch is the git branch / worktree the agent is working on, as
	// recorded in its conv_index row (Claude Code stamps gitBranch into
	// every .jsonl turn). Empty when the conv isn't indexed yet or the
	// session isn't inside a git repo.
	Branch string    `json:"branch,omitempty"`
	Online bool      `json:"online"`
	Groups []string  `json:"groups"`
	State  peerState `json:"state"`
	// PendingMorph is a requested morph waiting for the agent to go idle.
	PendingMorph *db.AgentPendingMorph `json:"pending_morph,omitempty"`
}

// peerState mirrors the deliberately narrow runtime summary returned by
// agentd's /v1/peers endpoint. Context and cost data are not part of this
// cross-agent listing; those have their own permission-gated commands.
type peerState struct {
	Harness             string `json:"harness,omitempty"`
	Model               string `json:"model,omitempty"`
	EffortLevel         string `json:"effort_level,omitempty"`
	Status              string `json:"status,omitempty"`
	SubagentCount       int    `json:"subagent_count"`
	ExitReason          string `json:"exit_reason,omitempty"`
	RecoveryStatus      string `json:"recovery_status,omitempty"`
	RecoveryDetail      string `json:"recovery_detail,omitempty"`
	RecoveryReason      string `json:"recovery_reason,omitempty"`
	RecoveryCount       int    `json:"recovery_count,omitempty"`
	RecoveryNextAttempt string `json:"recovery_next_attempt_at,omitempty"`
}

func runLs(p *lsParams, stdout, stderr io.Writer) int {
	if _, _, err := parseStateFilter(p.State); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	return runLsDaemon(p, stdout, stderr)
}

func runLsDaemon(p *lsParams, stdout, stderr io.Writer) int {
	if p.Node != "" {
		if p.NoCache || p.Remote || p.State != "" {
			fmt.Fprintln(stderr, "Error: --node cannot be combined with --no-cache, --remote or --state")
			return rcInvalidArg
		}
		return runPeerListing(p.Node, "agents", p.Group, p.JSON, stdout, stderr)
	}
	path := "/v1/peers"
	if g := strings.TrimSpace(p.Group); g != "" {
		path += "?group=" + url.QueryEscape(g)
	}
	var peers []*peerEntry
	if err := DaemonGet(FreshReadPath(path, p.NoCache), &peers); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	wantOnline, applyState, _ := parseStateFilter(p.State)
	if applyState {
		filtered := make([]*peerEntry, 0, len(peers))
		for _, pe := range peers {
			if pe.Online == wantOnline {
				filtered = append(filtered, pe)
			}
		}
		peers = filtered
	}
	if !p.Remote {
		rc := renderPeers(p, peers, stdout)
		if rc == rcOK && !p.JSON {
			renderQueuedSpawnsSection(stdout)
		}
		return rc
	}
	rpath := "/v1/federation/reachable"
	if g := strings.TrimSpace(p.Group); g != "" {
		rpath += "?group=" + url.QueryEscape(g)
	}
	var remote []*remotePeerEntry
	if err := DaemonGet(rpath, &remote); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if applyState {
		filtered := make([]*remotePeerEntry, 0, len(remote))
		for _, re := range remote {
			if remotePeerOnline(re) == wantOnline {
				filtered = append(filtered, re)
			}
		}
		remote = filtered
	}
	if p.JSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(map[string]any{"local": peers, "remote": remote}); err != nil {
			return rcIOFailure
		}
		return rcOK
	}
	if rc := renderPeers(p, peers, stdout); rc != rcOK {
		return rc
	}
	renderRemotePeers(remote, stdout, table.GetTerminalWidth())
	renderQueuedSpawnsSection(stdout)
	return rcOK
}

// remotePeerEntry mirrors agentd's /v1/federation/reachable rows.
type remotePeerEntry struct {
	State            *proto.AgentStatus `json:"state,omitempty"`
	StatusObservedAt time.Time          `json:"status_observed_at,omitempty"`
	StatusReceivedAt time.Time          `json:"status_received_at,omitempty"`
	StatusStale      bool               `json:"status_stale,omitempty"`
	IdleSeconds      *int64             `json:"idle_seconds,omitempty"`
	Address          string             `json:"address"`
	Agent            string             `json:"agent"`
	Name             string             `json:"name"`
	Role             string             `json:"role,omitempty"`
	Harness          string             `json:"harness,omitempty"`
	Presence         string             `json:"presence,omitempty"`
	Peer             string             `json:"peer"`
	Instance         string             `json:"instance"`
	RemoteGroup      string             `json:"remote_group"`
	Mail             bool               `json:"mail"`
	PeerOnline       bool               `json:"peer_online"`
	CatalogAt        time.Time          `json:"catalog_received_at"`
	Stale            bool               `json:"stale"`
}

// renderRemotePeers prints the federation section of `agent ls --remote`.
func renderRemotePeers(remote []*remotePeerEntry, stdout io.Writer, terminalWidth int) {
	fmt.Fprintln(stdout)
	if len(remote) == 0 {
		fmt.Fprintln(stdout, "Remote: (none — no peer-scoped grants cover a received catalog)")
		return
	}
	fmt.Fprintln(stdout, "Remote (federation):")
	columns := []table.Column{
		table.Column{Header: "", Width: 1},
		table.Column{Header: "ADDRESS", MinWidth: 12, Weight: 2, Truncate: true},
		table.Column{Header: "NAME", MinWidth: 6, Weight: 1, Truncate: true},
		table.Column{Header: "HARNESS", MinWidth: 7, MaxWidth: 8, Truncate: true},
		table.Column{Header: "PRESENCE", MinWidth: 8, Truncate: true},
		table.Column{Header: "ROLE", MinWidth: 6, Truncate: true},
		table.Column{Header: "REMOTE GROUP", MinWidth: 8, Truncate: true},
		table.Column{Header: "MAIL", Width: 4},
		table.Column{Header: "STATE", MinWidth: 8, Truncate: true},
		table.Column{Header: "MODEL", MinWidth: 8, Truncate: true},
		table.Column{Header: "SUB", Width: 3},
		table.Column{Header: "TASK", MinWidth: 8, Truncate: true},
		table.Column{Header: "CONTEXT", MinWidth: 7, Truncate: true},
	}
	// Keep identity and activity usable at normal terminal widths; JSON retains
	// every authorized field regardless of the display width. Name and role
	// are always shown: across nodes names collide, and they are how an agent
	// picks the one to message (by its address).
	const (
		cMark = iota
		cAddress
		cName
		cHarness
		cPresence
		cRole
		cGroup
		cMail
		cState
		cModel
		cSub
		cTask
		cContext
	)
	chosen := []int{cMark, cAddress, cName, cRole, cGroup, cState}
	if terminalWidth >= 72 {
		chosen = append(chosen, cModel)
	}
	if terminalWidth >= 90 {
		chosen = append(chosen, cHarness, cSub)
	}
	if terminalWidth >= 105 {
		chosen = append(chosen, cContext, cTask)
	}
	if terminalWidth >= 125 {
		chosen = append(chosen, cPresence, cMail)
	}
	slices.Sort(chosen)
	visible := make([]table.Column, 0, len(chosen))
	for _, i := range chosen {
		visible = append(visible, columns[i])
	}
	tbl := table.New(visible...)
	tbl.SetTerminalWidth(terminalWidth)
	for _, re := range remote {
		presence := re.Presence
		if presence == "" {
			presence = "-"
		}
		if re.Stale {
			if !re.PeerOnline {
				presence = "peer offline"
			} else if re.Presence != "" {
				presence += " (stale)"
			}
		}
		mail := "no"
		if re.Mail {
			mail = "yes"
		}
		state, model, sub, task, context := "-", "-", "-", "-", "-"
		if st := re.State; st != nil {
			state = st.Status
			if re.StatusStale {
				state += " (stale)"
			}
			model = st.Model
			if st.Effort != "" {
				model += " " + st.Effort
			}
			sub = fmt.Sprint(st.Subagents)
			task = st.TaskLabel
			if task == "" {
				task = st.TaskURL
			}
			if task == "" {
				task = "-"
			}
			if st.Context != nil {
				context = fmt.Sprintf("%.0f%%", st.Context.Percent)
			}
		}
		cells := []string{
			onlineMark(remotePeerOnline(re)),
			re.Address, dashIfEmpty(re.Name), re.Harness, presence, dashIfEmpty(re.Role), re.RemoteGroup, mail, state, model, sub, task, context,
		}
		visibleCells := make([]string, 0, len(chosen))
		for _, i := range chosen {
			visibleCells = append(visibleCells, cells[i])
		}
		tbl.AddRow(table.Row{Cells: visibleCells})
	}
	fmt.Fprintln(stdout, tbl.Render())
}

// Status is independently authorized from presence; either can describe liveness.
func remotePeerOnline(re *remotePeerEntry) bool {
	if re.State != nil {
		return re.State.Online && !re.StatusStale
	}
	return re.Presence == "online" && !re.Stale
}

func renderPeers(p *lsParams, peers []*peerEntry, stdout io.Writer) int {
	return renderPeersAtWidth(p, peers, stdout, table.GetTerminalWidth())
}

func renderPeersAtWidth(p *lsParams, peers []*peerEntry, stdout io.Writer, terminalWidth int) int {
	if p.JSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(peers); err != nil {
			return rcIOFailure
		}
		return rcOK
	}
	if len(peers) == 0 {
		fmt.Fprintln(stdout, "(no peers — you are not in any groups, or your groups have no other members)")
		return rcOK
	}
	showRole := terminalWidth >= 77
	showBranch := terminalWidth >= 88
	showDescr := terminalWidth >= 100
	nameMin, groupsMin := 8, 8
	nameWeight, harnessWeight, modelWeight, stateWeight, groupsWeight := 1.0, 1.0, 1.0, 1.0, 1.0
	if !showRole {
		// The previous table fit at 65 cells. Preserve that floor by giving
		// each flexible core column a weight proportional to its minimum;
		// the allocator then lands exactly on those minima at width 65.
		nameMin, groupsMin = 6, 6
		nameWeight, harnessWeight, modelWeight, stateWeight, groupsWeight = 6, 7, 8, 8, 6
	}
	columns := []table.Column{
		{Header: "", Width: 1},
		{Header: "ID", Width: 12},
		{Header: "NAME", MinWidth: nameMin, Weight: nameWeight, Truncate: true},
		{Header: "HARNESS", MinWidth: 7, MaxWidth: 8, Weight: harnessWeight, Truncate: true},
		{Header: "MODEL", MinWidth: 8, Weight: modelWeight, Truncate: true},
		{Header: "STATE", MinWidth: 8, Weight: stateWeight, Truncate: true},
		{Header: "SUB", Width: 3, Align: table.AlignRight},
	}
	if showRole {
		columns = append(columns, table.Column{Header: "ROLE", MinWidth: 6, Truncate: true})
	}
	columns = append(columns, table.Column{Header: "GROUPS", MinWidth: groupsMin, Weight: groupsWeight, Truncate: true})
	if showBranch {
		columns = append(columns, table.Column{Header: "BRANCH", MinWidth: 8, Truncate: true})
	}
	if showDescr {
		columns = append(columns, table.Column{Header: "DESCR", MinWidth: 10, Weight: 1.2, Truncate: true})
	}
	tbl := table.New(columns...)
	tbl.SetTerminalWidth(terminalWidth)
	for _, pe := range peers {
		// ID is the stable agent_id (short form for the table); NAME is the
		// conv's display title. conv-id is available via --json.
		cells := []string{
			onlineMark(pe.Online),
			agentwire.ShortAgentID(pe.AgentID, pe.ConvID),
			pe.Title,
			pe.State.Harness,
			peerModel(pe.State),
			peerStatus(pe),
			strconv.Itoa(pe.State.SubagentCount),
		}
		if showRole {
			cells = append(cells, pe.Role)
		}
		cells = append(cells, strings.Join(pe.Groups, ","))
		if showBranch {
			cells = append(cells, pe.Branch)
		}
		if showDescr {
			cells = append(cells, pe.Descr)
		}
		tbl.AddRow(table.Row{Cells: cells})
	}
	fmt.Fprintln(stdout, tbl.Render())
	for _, pe := range peers {
		if pe.TeleportPaused != "" {
			fmt.Fprintf(stdout, "  %s %s\n", agentwire.ShortAgentID(pe.AgentID, pe.ConvID), pe.TeleportPaused)
		}
		if pe.FederationPresence != nil {
			fmt.Fprintf(stdout, "  %s %s home=%s current=%s\n", agentwire.ShortAgentID(pe.AgentID, pe.ConvID), pe.FederationPresence.State, pe.FederationPresence.HomeInstance, pe.FederationPresence.CurrentInstance)
		}
		if pe.Predecessor != nil {
			fmt.Fprintf(stdout, "  %s predecessor: %s@%s\n", agentwire.ShortAgentID(pe.AgentID, pe.ConvID), pe.Predecessor.Agent, pe.Predecessor.Instance)
		}
		if pe.PendingMorph != nil {
			fmt.Fprintf(stdout, "  %s %s\n", agentwire.ShortAgentID(pe.AgentID, pe.ConvID), pendingMorphLine(pe.PendingMorph))
		}
	}
	return rcOK
}

func peerModel(state peerState) string {
	if state.Model == "" || state.EffortLevel == "" {
		return state.Model
	}
	return state.Model + " (" + state.EffortLevel + ")"
}

// peerStatus applies the same top-level liveness labels as the dashboard:
// an offline pane is offline even if its last persisted hook said "idle", and
// a live pre-first-hook session is simply online.
func peerStatus(pe *peerEntry) string {
	if pe.TeleportPaused != "" {
		return pe.TeleportPaused
	}
	if recovery := pe.State.RecoveryStatus; recovery != "" {
		switch recovery {
		case "backoff":
			return "crash loop / backoff"
		case "recovered":
			return "recovered automatically"
		case "suppressed":
			return "recovery suppressed"
		default:
			return recovery
		}
	}
	if !pe.Online {
		if pe.State.ExitReason == "unexpected" {
			return "crashed"
		}
		return "offline"
	}
	status := pe.State.Status
	if status == "" {
		status = "online"
	}
	return status
}
