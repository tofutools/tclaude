package agent

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/groupexport"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/common/table"
	"github.com/tofutools/tclaude/pkg/common"
	"golang.org/x/term"
)

// groupsCmd is `tclaude agent groups …`. Mutating subcommands (create,
// rm, add, remove, update-member) are gated by the daemon on a per-action
// permission slug — humans (no CC ancestor) always pass; agents must
// hold the matching slug in `agent.default_permissions` or
// `agent.permission_overrides[<conv>]` in `~/.tclaude/config.json`.
//
// Slugs: groups.create, groups.delete, groups.members.add, groups.members.remove,
// groups.members.update. Read-only subcommands (`ls`, `members`) are open
// to any caller.
func groupsCmd() *cobra.Command {
	return boa.CmdT[struct{}]{
		Use:         "groups",
		Short:       "Manage agent groups (allow-listed who can talk to whom)",
		Long:        "`ls`, `members` and the summary of `show` are open; `show`'s startup context needs groups.context.read (members and owners hold it) and its settings groups.settings.read (owners hold it). Mutating subcommands (create, rm, add, remove, update-member) are gated server-side on a permission slug: humans always pass; agents need the slug granted in agent.default_permissions or agent.permission_overrides in ~/.tclaude/data/config.json. Slugs: groups.create, groups.delete, groups.members.add, groups.members.remove, groups.members.update.",
		ParamEnrich: common.DefaultParamEnricher(),
		SubCmds: []*cobra.Command{
			groupsLsCmd(),
			groupsCreateCmd(),
			groupsRmCmd(),
			groupsArchiveCmd(),
			groupsUnarchiveCmd(),
			groupsNestCmd(),
			groupsShowCmd(),
			groupsMembersCmd(),
			groupsAddCmd(),
			groupsRemoveCmd(),
			groupsMoveCmd(),
			groupsDropKeptCmd(),
			groupsSetTaskboardWritersCmd(),
			groupsUpdateMemberCmd(),
			groupsStopCmd(),
			groupsResumeCmd(),
			groupsRetireCmd(),
			groupsRebriefCmd(),
			groupsOwnersCmd(),
			groupsGrantOwnerCmd(),
			groupsRevokeOwnerCmd(),
			groupsRenameCmd(),
			groupsSetDescrCmd(),
			groupsSetDefaultDirCmd(),
			groupsSetDefaultProfileCmd(),
			groupsSetRemoteControlCmd(),
			groupsSetOwnerScopesCmd(),
			groupsSetContextCmd(),
			groupsSetReinjectCmd(),
			groupsSetTaskChannelCmd(),
			groupsSetEnvironmentCmd(),
			groupsSetMaxMembersCmd(),
			groupsSetNotificationsCmd(),
			groupsCloneCmd(),
			groupAttachmentCmd(),
			groupsLinkCmd(),
			groupsLinksAllCmd(),
			groupsWhyCanMessageCmd(),
			groupsExportCmd(),
			groupsImportCmd(),
			groupsTransfersCmd(),
		},
	}.ToCobra()
}

// --- groups ls ---

type groupsLsParams struct {
	Node     string `long:"node" optional:"true" help:"Read a live peer view by pinned instance ID or local label (operator only)"`
	AllNodes bool   `long:"all-nodes" help:"List this node's groups and every trusted peer's shared groups as group@node (operator only)"`
	State    string `long:"state" optional:"true" help:"Filter: online (any member online) | offline (no member online)"`
	Archived bool   `long:"archived" help:"Include archived (soft-deleted) groups in the listing"`
	JSON     bool   `long:"json" help:"Output JSON"`
}

func groupsLsCmd() *cobra.Command {
	return boa.CmdT[groupsLsParams]{
		Use:         "ls",
		Short:       "List all groups",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsLsParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.State).SetAlternativesFunc(completeStateFilterValues)
			return nil
		},
		RunFunc: func(p *groupsLsParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsLs(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

type groupSummary struct {
	Name                    string                           `json:"name"`
	Descr                   string                           `json:"descr,omitempty"`
	AttachmentURL           string                           `json:"attachment_url,omitempty"`
	AttachmentLabel         string                           `json:"attachment_label,omitempty"`
	AttachmentLabelOverride string                           `json:"attachment_label_override,omitempty"`
	Members                 int                              `json:"members"`
	Online                  int                              `json:"online"`
	MaxMembers              int                              `json:"max_members,omitempty"`         // hard member cap; 0 = unlimited
	DefaultProfile          string                           `json:"default_profile,omitempty"`     // spawn profile whose launch fields fill blank spawn fields; "" = none
	DefaultCwd              string                           `json:"default_cwd,omitempty"`         // directory auto-join matches; served to a human caller only
	DefaultSpawnGroup       bool                             `json:"default_spawn_group,omitempty"` // auto-join tie-breaker when several groups share DefaultCwd
	Environment             []sandboxpolicy.EnvironmentEntry `json:"environment,omitempty"`
	Archived                bool                             `json:"archived,omitempty"`
	NotifyMuted             bool                             `json:"notify_muted,omitempty"`          // OS notifications switched off for this group's agents
	RemoteControl           string                           `json:"remote_control_policy,omitempty"` // group remote-control policy: inherit | optin | deny (JOH-262)
}

func runGroupsLs(p *groupsLsParams, stdout, stderr io.Writer) int {
	wantOnline, applyState, err := parseStateFilter(p.State)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	if p.AllNodes {
		if p.Node != "" || p.Archived || p.State != "" {
			fmt.Fprintln(stderr, "Error: --all-nodes cannot be combined with --node, --archived or --state")
			return rcInvalidArg
		}
		return runGroupsLsAllNodes(p.JSON, stdout, stderr)
	}
	if p.Node != "" {
		if p.Archived || p.State != "" {
			fmt.Fprintln(stderr, "Error: --node cannot be combined with --archived or --state")
			return rcInvalidArg
		}
		return runPeerListing(p.Node, "groups", "", p.JSON, stdout, stderr)
	}
	path := "/v1/groups"
	if p.Archived {
		path += "?archived=1"
	}
	var groups []groupSummary
	if err := DaemonGet(path, &groups); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if applyState {
		filtered := make([]groupSummary, 0, len(groups))
		for _, g := range groups {
			if (g.Online > 0) == wantOnline {
				filtered = append(filtered, g)
			}
		}
		groups = filtered
	}
	if p.JSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(groups); err != nil {
			return rcIOFailure
		}
		return rcOK
	}
	if len(groups) == 0 {
		fmt.Fprintln(stdout, "(no groups)")
		return rcOK
	}
	// Group descriptions are a deprecated, display-only feature — the DESCR
	// column is hidden unless the operator opts in via config
	// dashboard.show_group_description (the same knob the dashboard 📝 chip
	// reads). --json is unaffected: it always carries the raw descr field.
	cfg, _ := config.Load()
	showDescr := cfg.ShowGroupDescription()
	cols := []table.Column{
		{Header: "NAME", MinWidth: 8, Weight: 0.6, Truncate: true},
		{Header: "MEMBERS", Width: 9, Align: table.AlignRight},
		{Header: "ONLINE", Width: 6, Align: table.AlignRight},
		{Header: "PROFILE", MinWidth: 7, Weight: 0.4, Truncate: true},
	}
	if showDescr {
		cols = append(cols, table.Column{Header: "DESCR", MinWidth: 10, Weight: 1.4, Truncate: true})
	}
	tbl := table.New(cols...)
	tbl.SetTerminalWidth(table.GetTerminalWidth())
	for _, g := range groups {
		name := g.Name
		if g.Archived {
			// Visually mark archived rows so the listing distinguishes
			// them from live groups when --archived is on.
			name += " (archived)"
		}
		if g.NotifyMuted {
			name += " 🔕"
		}
		// Show the member count against the cap (e.g. "3/10") when the
		// group has one; a bare count when it's unlimited.
		members := fmt.Sprintf("%d", g.Members)
		if g.MaxMembers > 0 {
			members = fmt.Sprintf("%d/%d", g.Members, g.MaxMembers)
		}
		cells := []string{
			name,
			members,
			fmt.Sprintf("%d", g.Online),
			g.DefaultProfile,
		}
		if showDescr {
			cells = append(cells, g.Descr)
		}
		tbl.AddRow(table.Row{Cells: cells})
	}
	fmt.Fprintln(stdout, tbl.Render())
	return rcOK
}

// --- groups create ---

// GroupsCreateParams drives `tclaude agent groups create`. The optional
// repeatable `--member` flag bootstraps a team in one shot: the CLI
// creates the group first, then spawns one fresh CC session per member
// (via the existing `groups.members.spawn` daemon endpoint).
type GroupsCreateParams struct {
	Name        string `pos:"true" help:"Group name"`
	Descr       string `long:"descr" short:"d" optional:"true" help:"Optional description"`
	Context     string `long:"context" optional:"true" help:"Shared startup context delivered to the inbox of agents spawned into this group. For multi-line context use --context-file."`
	ContextFile string `long:"context-file" optional:"true" help:"Read the group startup context from this file (alternative to --context)."`
	// Members is registered manually as a non-splitting StringArray in
	// groupsCreateCmd's InitFuncCtx — see there for the boa/StringSlice why.
	Members    []string `long:"member" optional:"true"`
	MaxMembers int      `long:"max-members" optional:"true" help:"Hard cap on the group's member count (0 = unlimited, the default). A spawn that would exceed it is refused. Change later with 'groups set-max-members'."`
	AskHuman   string   `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s' or '60'). Capped at 300s. Timeout = deny."`
}

// memberFlagHelp documents the repeatable `--member` flag. It lives here (not
// in a struct tag) because the flag is registered manually as a StringArray —
// see GroupsCreateParams.Members and groupsCreateCmd's InitFuncCtx.
const memberFlagHelp = "Bootstrap a team member: comma-separated key=value pairs (name=NAME,role=TAG,descr=TEXT,cwd=PATH). Repeatable. 'name' is required (it becomes the new agent's conversation title); 'cwd' defaults to caller's cwd. Values cannot contain commas (a value may contain '='); for richer descriptions use 'groups update-member' afterwards."

func groupsCreateCmd() *cobra.Command {
	return boa.CmdT[GroupsCreateParams]{
		Use:   "create",
		Short: "Create a new group, optionally bootstrapping members in one call",
		Long: "Create a new group. With one or more `--member` flags, immediately " +
			"spawn fresh CC sessions for each member and add them to the group. Each " +
			"`--member` value is a comma-separated list of key=value pairs: " +
			"`name=lead,role=tech-lead,descr=Owns the diff,cwd=.`. The `name` becomes " +
			"the new agent's conversation title. Member spawn requires `groups.members.spawn` " +
			"(default human-only).",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *GroupsCreateParams, cmd *cobra.Command) error {
			// `Name` is brand-new on create; no value-completion to offer.
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			// Register `--member` as a non-splitting StringArray. boa maps a
			// []string field to pflag's StringSlice, which CSV-splits each
			// flag value on commas at parse time; parseMemberSpec ALSO splits
			// on commas, so the two collide and it only ever sees the first
			// "name=..." fragment (every later pair arrives as its own
			// nameless member). SetNoFlag suppresses boa's own registration,
			// then StringArrayVar binds --member directly into the shared
			// params struct so the whole spec reaches parseMemberSpec intact.
			boa.GetParamT(ctx, &p.Members).SetNoFlag(true)
			cmd.Flags().StringArrayVar(&p.Members, "member", nil, memberFlagHelp)
			return nil
		},
		RunFunc: func(p *GroupsCreateParams, _ *cobra.Command, _ []string) {
			os.Exit(RunGroupsCreate(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

// memberSpec is the parsed shape of one `--member` flag value.
type memberSpec struct {
	Name  string
	Role  string
	Descr string
	Cwd   string
}

// parseMemberSpec turns "name=lead,role=tech-lead,descr=Owns the diff,cwd=."
// into a memberSpec. Values can't contain commas or '=' (for v1) — the
// helper documents this trade-off in the user-facing error.
func parseMemberSpec(s string) (*memberSpec, error) {
	spec := &memberSpec{}
	parts := strings.Split(s, ",")
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			return nil, fmt.Errorf("--member %q: expected key=value pairs separated by commas, got %q", s, part)
		}
		key := strings.ToLower(strings.TrimSpace(kv[0]))
		val := strings.TrimSpace(kv[1])
		switch key {
		case "name":
			spec.Name = val
		case "role":
			spec.Role = val
		case "descr":
			spec.Descr = val
		case "cwd":
			spec.Cwd = val
		default:
			return nil, fmt.Errorf("--member %q: unknown key %q (allowed: name, role, descr, cwd)", s, key)
		}
	}
	if spec.Name == "" {
		return nil, fmt.Errorf("--member %q: 'name' is required", s)
	}
	return spec, nil
}

// RunGroupsCreate dispatches the create + (optional) bootstrap.
// Exported so flow tests can drive it directly through the agent
// client bridge.
func RunGroupsCreate(p *GroupsCreateParams, stdout, stderr io.Writer) int {
	if p.Name == "" {
		fmt.Fprintf(stderr, "Error: group name is required\n")
		return rcInvalidArg
	}

	// Resolve the optional startup context: --context inline or
	// --context-file from disk, not both.
	if p.Context != "" && p.ContextFile != "" {
		fmt.Fprintf(stderr, "Error: pass --context OR --context-file, not both\n")
		return rcInvalidArg
	}
	groupContext := p.Context
	if p.ContextFile != "" {
		data, err := os.ReadFile(p.ContextFile)
		if err != nil {
			fmt.Fprintf(stderr, "Error: reading %q: %v\n", p.ContextFile, err)
			return rcInvalidArg
		}
		groupContext = string(data)
	}

	if p.MaxMembers < 0 {
		fmt.Fprintf(stderr, "Error: --max-members must be >= 0 (0 = unlimited)\n")
		return rcInvalidArg
	}

	// Parse member specs up-front so a typo doesn't leave an empty
	// group sitting around. Fails the whole command before any DB work.
	specs := make([]*memberSpec, 0, len(p.Members))
	for _, m := range p.Members {
		spec, err := parseMemberSpec(m)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return rcInvalidArg
		}
		specs = append(specs, spec)
	}

	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	var resp struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	if err := agentwire.DaemonRequest(http.MethodPost, "/v1/groups", map[string]any{
		"name":            p.Name,
		"descr":           p.Descr,
		"default_context": groupContext,
		"max_members":     p.MaxMembers,
	}, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintf(stdout, "Created group %q (id=%d)\n", resp.Name, resp.ID)

	// Bootstrap members. Each spawn is independent — partial failure is
	// reported but doesn't abort the rest. The group already exists at
	// this point, so a half-bootstrapped team is a recoverable state
	// (the human can retry just the failures via `agent spawn`).
	if len(specs) > 0 {
		spawned, failed := bootstrapMembers(p.Name, specs, stdout, stderr)
		fmt.Fprintf(stdout, "Bootstrapped %d/%d members\n", spawned, len(specs))
		if failed > 0 && spawned == 0 {
			return rcIOFailure
		}
	}
	return rcOK
}

// bootstrapMembers iterates parsed member specs, calling the
// `groups.members.spawn` daemon endpoint for each. Returns (spawned, failed).
// Cwd defaults to the caller's cwd when the spec doesn't pin one,
// matching the pattern `agent spawn` and `--join-group` use.
func bootstrapMembers(groupName string, specs []*memberSpec, stdout, stderr io.Writer) (spawned, failed int) {
	callerCwd := ""
	if wd, err := os.Getwd(); err == nil {
		callerCwd = wd
	}
	path := "/v1/groups/" + groupName + "/spawn"
	for _, spec := range specs {
		cwd := spec.Cwd
		if cwd == "" {
			cwd = callerCwd
		}
		body := map[string]any{
			"name":            spec.Name,
			"role":            spec.Role,
			"descr":           spec.Descr,
			"cwd":             cwd,
			"timeout_seconds": 30,
		}
		var sresp agentwire.SpawnResponse
		if err := agentwire.DaemonRequest(http.MethodPost, path, body, &sresp, agentwire.DaemonOpts{}); err != nil {
			fmt.Fprintf(stderr, "  Failed to spawn member name=%q: %v\n", spec.Name, err)
			failed++
			continue
		}
		fmt.Fprintf(stdout, "  Spawned member name=%q agent=%s conv=%s tmux=%s\n",
			spec.Name, agentwire.ShortAgentID(sresp.AgentID, sresp.ConvID), agentwire.ShortID(sresp.ConvID), sresp.TmuxSession)
		spawned++
	}
	return spawned, failed
}

// --- groups rm ---

type groupsRmParams struct {
	Name     string `pos:"true" help:"Group name"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s' or '60'). Capped at 300s. Timeout = deny."`
	// Last, so that no other flag loses its letter.
	DeleteChat bool `long:"delete-chat" help:"Delete the group's chat with it: every channel, private ones too, with its posts and files. It cannot be undone. Operator only. By default the channels are kept for the operator to read."`
	Yes        bool `long:"yes" short:"y" help:"With --delete-chat: skip the confirmation prompt"`
}

func groupsRmCmd() *cobra.Command {
	return boa.CmdT[groupsRmParams]{
		Use:         "rm",
		Short:       "Delete a group (its messages, and its chat for the operator, are kept)",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsRmParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Name).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsRmParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsRm(p, os.Stdin, term.IsTerminal(int(os.Stdin.Fd())), cliStdout, cliStderr))
		},
	}.ToCobra()
}

// RunGroupsRm is `groups rm` for the flow tests.
func RunGroupsRm(name string, deleteChat, yes bool, stdin io.Reader, terminal bool, stdout, stderr io.Writer) int {
	return runGroupsRm(&groupsRmParams{Name: name, DeleteChat: deleteChat, Yes: yes}, stdin, terminal, stdout, stderr)
}

func runGroupsRm(p *groupsRmParams, stdin io.Reader, terminal bool, stdout, stderr io.Writer) int {
	if p.Name == "" {
		fmt.Fprintf(stderr, "Error: group name is required\n")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	path := "/v1/groups/" + url.PathEscape(p.Name)
	if p.DeleteChat {
		return groupsRmWithChat(p, path, stdin, terminal, stdout, stderr)
	}
	if err := agentwire.DaemonRequest(http.MethodDelete, path, nil, nil, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintf(stdout, "Deleted group %q\n", p.Name)
	return rcOK
}

// groupChatCounts is how much a group's chat has, as the daemon counts it.
type groupChatCounts struct {
	Channels int   `json:"channels"`
	Private  int   `json:"private_channels"`
	Posts    int   `json:"posts"`
	Files    int   `json:"files"`
	Bytes    int64 `json:"bytes"`
}

func (n groupChatCounts) String() string {
	out := groupexport.Count(n.Channels, "channel")
	if n.Private > 0 {
		out += fmt.Sprintf(" (%d private)", n.Private)
	}
	out += ", " + groupexport.Count(n.Posts, "post") + ", " + groupexport.Count(n.Files, "file")
	if n.Files > 0 {
		out += " (" + humanBytes(int(n.Bytes)) + ")"
	}
	return out
}

// groupsRmWithChat asks first, with what would go. The daemon refuses the count to all but the
// operator, and one that does not know the chat's part has no such route, so that
// nothing is deleted there.
func groupsRmWithChat(p *groupsRmParams, path string, stdin io.Reader, terminal bool, stdout, stderr io.Writer) int {
	var n groupChatCounts
	if err := DaemonGet(path+"/chat", &n); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if !p.Yes {
		fmt.Fprintf(stdout, "This deletes the group %q and its chat: %s. The chat cannot be brought back.\n", p.Name, n)
		if !terminal {
			fmt.Fprintln(stderr, "Error: not a terminal: pass --yes to delete them")
			return rcInvalidArg
		}
		fmt.Fprint(stdout, "Continue? [y/N]: ")
		answer, _ := bufio.NewReader(stdin).ReadString('\n')
		if answer = strings.ToLower(strings.TrimSpace(answer)); answer != "y" && answer != "yes" {
			fmt.Fprintln(stdout, "Aborted.")
			return rcOK
		}
	}
	if err := agentwire.DaemonRequest(http.MethodDelete, path+"?chat=delete", nil, &n, agentwire.DaemonOpts{}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintf(stdout, "Deleted group %q and its chat: %s\n", p.Name, n)
	return rcOK
}

// --- groups members ---

type groupsMembersParams struct {
	Name string `pos:"true" help:"Group name"`
	JSON bool   `long:"json" help:"Output JSON"`
}

func groupsMembersCmd() *cobra.Command {
	return boa.CmdT[groupsMembersParams]{
		Use:         "members",
		Short:       "List members of a group",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsMembersParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Name).SetAlternativesFunc(completeGroupNames)
			return nil
		},
		RunFunc: func(p *groupsMembersParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsMembers(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

type memberEntry struct {
	// AgentID is the stable actor key — the canonical ID shown for a member.
	AgentID string `json:"agent_id,omitempty"`
	ConvID  string `json:"conv_id"`
	Title   string `json:"title"`
	// CreatedAt is the conversation's creation timestamp (RFC3339); the
	// listing defaults to newest-first on it, surfaced as the AGE column.
	CreatedAt string `json:"created_at,omitempty"`
	Role      string `json:"role,omitempty"`
	Descr     string `json:"descr,omitempty"`
	// Branch is the git branch / worktree the member is working on,
	// from its conv_index row. Empty when not indexed / not in a repo.
	Branch string `json:"branch,omitempty"`
	Online bool   `json:"online"`
	Owner  bool   `json:"owner,omitempty"`
}

// relTimeAgo renders an RFC3339 timestamp as a coarse "N{s,m,h,d} ago"
// string, or "" when empty/unparseable. It is the Go port of the
// dashboard's relTime (helpers.js) — same buckets, same wording — so the
// AGE column reads identically in the CLI and the browser.
func relTimeAgo(iso string) string {
	if iso == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		return ""
	}
	sec := max(int(time.Since(t).Seconds()), 0)
	switch {
	case sec < 60:
		return fmt.Sprintf("%ds ago", sec)
	case sec < 3600:
		return fmt.Sprintf("%dm ago", sec/60)
	case sec < 86400:
		return fmt.Sprintf("%dh ago", sec/3600)
	default:
		return fmt.Sprintf("%dd ago", sec/86400)
	}
}

func runGroupsMembers(p *groupsMembersParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var members []memberEntry
	if err := DaemonGet("/v1/groups/"+url.PathEscape(p.Name)+"/members", &members); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if p.JSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(members); err != nil {
			return rcIOFailure
		}
		return rcOK
	}
	if len(members) == 0 {
		fmt.Fprintln(stdout, "(no members)")
		printKeptPermissionHolders(p.Name, stdout)
		return rcOK
	}
	tbl := table.New(
		table.Column{Header: "", Width: 1},
		table.Column{Header: "ID", Width: 12},
		table.Column{Header: "NAME", MinWidth: 8, Weight: 0.8, Truncate: true},
		table.Column{Header: "AGE", Width: 7},
		table.Column{Header: "ROLE", MinWidth: 6, Weight: 0.4, Truncate: true},
		table.Column{Header: "BRANCH", MinWidth: 8, Weight: 0.6, Truncate: true},
		table.Column{Header: "DESCR", MinWidth: 10, Weight: 1.2, Truncate: true},
	)
	tbl.SetTerminalWidth(table.GetTerminalWidth())
	for _, m := range members {
		// Tag owners inline so the human can see at a glance who's
		// privileged. A pure-owner (not a member) is surfaced by the
		// daemon with role=="owner" already, so we only need to
		// decorate the member case.
		role := m.Role
		if m.Owner && role != "" && role != "owner" {
			role = role + " (owner)"
		} else if m.Owner && role == "" {
			role = "owner"
		}
		// ID is the stable agent_id (short form); NAME is the display title.
		tbl.AddRow(table.Row{Cells: []string{
			onlineMark(m.Online),
			agentwire.ShortAgentID(m.AgentID, m.ConvID),
			m.Title,
			relTimeAgo(m.CreatedAt),
			role,
			m.Branch,
			m.Descr,
		}})
	}
	fmt.Fprintln(stdout, tbl.Render())
	printKeptPermissionHolders(p.Name, stdout)
	return rcOK
}

// printKeptPermissionHolders notes the non-members that still hold the
// group's permissions (a move that kept them), so editing the group's grants
// shows who else receives them. Older daemons lack the route; print nothing.
func printKeptPermissionHolders(group string, stdout io.Writer) {
	var holders []struct {
		AgentID string `json:"agent_id"`
		ConvID  string `json:"conv_id"`
		Title   string `json:"title"`
	}
	if err := DaemonGet("/v1/groups/"+url.PathEscape(group)+"/kept-permissions", &holders); err != nil || len(holders) == 0 {
		return
	}
	names := make([]string, 0, len(holders))
	for _, h := range holders {
		names = append(names, agentwire.ShortAgentID(h.AgentID, h.ConvID)+" "+h.Title)
	}
	fmt.Fprintf(stdout, "Also holding this group's permissions (kept after a move): %s\n", strings.Join(names, ", "))
}

// --- groups add ---

type groupsAddParams struct {
	Group    string `pos:"true" help:"Group name"`
	Conv     string `pos:"true" help:"Conversation: UUID, prefix, or current title"`
	Role     string `long:"role" short:"r" optional:"true" help:"Role label, e.g. 'lead', 'reviewer'"`
	Descr    string `long:"descr" short:"d" optional:"true" help:"Short description of this member"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s' or '60'). Capped at 300s. Timeout = deny."`
}

func groupsAddCmd() *cobra.Command {
	return boa.CmdT[groupsAddParams]{
		Use:         "add",
		Short:       "Add a conversation to a group",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsAddParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Group).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.Conv).SetAlternativesFunc(completeConvSelectors)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsAddParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsAdd(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsAdd(p *groupsAddParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	var resp struct {
		ConvID string `json:"conv_id"`
	}
	if err := agentwire.DaemonRequest(http.MethodPost, "/v1/groups/"+url.PathEscape(p.Group)+"/members", map[string]string{
		"conv":  p.Conv,
		"role":  p.Role,
		"descr": p.Descr,
	}, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	shortID := resp.ConvID
	if len(shortID) >= 8 {
		shortID = shortID[:8]
	}
	fmt.Fprintf(stdout, "Added %s to group %q (role=%q)\n", shortID, p.Group, p.Role)
	return rcOK
}

// --- groups remove ---

type groupsRemoveParams struct {
	Group    string `pos:"true" help:"Group name"`
	Conv     string `pos:"true" help:"Conversation: UUID, prefix, or current title"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s' or '60'). Capped at 300s. Timeout = deny."`
}

func groupsRemoveCmd() *cobra.Command {
	return boa.CmdT[groupsRemoveParams]{
		Use:         "remove",
		Short:       "Remove a conversation from a group",
		Aliases:     []string{"rm-member"},
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsRemoveParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Group).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.Conv).SetAlternativesFunc(completeConvSelectors)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsRemoveParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsRemove(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsRemove(p *groupsRemoveParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	if err := agentwire.DaemonRequest(http.MethodDelete, "/v1/groups/"+url.PathEscape(p.Group)+"/members/"+url.PathEscape(p.Conv), nil, nil, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintf(stdout, "Removed %s from group %q\n", p.Conv, p.Group)
	return rcOK
}

// --- groups move ---

type groupsMoveParams struct {
	Group           string `pos:"true" help:"Group the conversation is in now"`
	Conv            string `pos:"true" help:"Conversation: UUID, prefix, or current title"`
	To              string `pos:"true" help:"Group to move it to"`
	KeepSandbox     bool   `long:"keep-sandbox" optional:"true" help:"Keep the current group's sandbox profile instead of taking the new group's"`
	KeepEnvironment bool   `long:"keep-environment" optional:"true" help:"Keep the current group's environment variables instead of taking the new group's"`
	KeepPermissions bool   `long:"keep-permissions" optional:"true" help:"Also keep the current group's group permissions after leaving it (operator only; undo with groups drop-kept-permissions)"`
	AskHuman        string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s' or '60'). Capped at 300s. Timeout = deny."`
}

func groupsMoveCmd() *cobra.Command {
	return boa.CmdT[groupsMoveParams]{
		Use:   "move",
		Short: "Move a conversation to another group",
		Long: "Move a conversation from one group to another, keeping its role and description.\n\n" +
			"The new group's permissions apply immediately and the current group's stop, unless the " +
			"operator passes --keep-permissions, which keeps them (bound to that group, following its " +
			"later changes) until `groups drop-kept-permissions` or the group is deleted.\n\n" +
			"By default the agent takes the new group's sandbox profile and environment from its next " +
			"resume or restart; the running process is unchanged. --keep-sandbox and --keep-environment " +
			"leave either on the current group (following that group's later changes) instead. " +
			"Per-agent overrides are kept either way.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsMoveParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Group).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.Conv).SetAlternativesFunc(completeConvSelectors)
			boa.GetParamT(ctx, &p.To).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsMoveParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsMove(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsMove(p *groupsMoveParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	var resp struct {
		ConvID          string `json:"conv_id"`
		Sandbox         string `json:"sandbox"`
		Environment     string `json:"environment"`
		KeptPermissions bool   `json:"kept_permissions"`
	}
	path := "/v1/groups/" + url.PathEscape(p.Group) + "/members/" + url.PathEscape(p.Conv) + "/move"
	if err := agentwire.DaemonRequest(http.MethodPost, path, map[string]any{
		"to":               p.To,
		"keep_sandbox":     p.KeepSandbox,
		"keep_environment": p.KeepEnvironment,
		"keep_permissions": p.KeepPermissions,
	}, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	shortID := resp.ConvID
	if len(shortID) >= 8 {
		shortID = shortID[:8]
	}
	fmt.Fprintf(stdout, "Moved %s from group %q to %q\n", shortID, p.Group, p.To)
	if resp.Sandbox != "" {
		fmt.Fprintf(stdout, "  sandbox profile: %s\n  environment: %s\n  (applies at the agent's next resume or restart)\n",
			resp.Sandbox, resp.Environment)
	}
	if p.KeepPermissions {
		if !resp.KeptPermissions {
			// An older daemon ignores the field and moves with the defaults.
			fmt.Fprintf(stderr, "Warning: the daemon did not keep group %q's permissions (restart it to pick up --keep-permissions); the agent now has only %q's.\n", p.Group, p.To)
			return rcIOFailure
		}
		fmt.Fprintf(stdout, "  kept group %q's permissions (applies now)\n", p.Group)
	}
	return rcOK
}

// --- groups drop-kept-permissions ---

type groupsDropKeptParams struct {
	Group    string `pos:"true" help:"Group whose kept permissions to drop"`
	Conv     string `pos:"true" help:"Conversation: UUID, prefix, or current title"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s' or '60'). Capped at 300s. Timeout = deny."`
}

func groupsDropKeptCmd() *cobra.Command {
	return boa.CmdT[groupsDropKeptParams]{
		Use:         "drop-kept-permissions",
		Short:       "Stop an agent keeping a group's permissions after a move",
		Long:        "Ends the group permissions an agent kept from a group it was moved out of with `groups move --keep-permissions`. Applies immediately.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsDropKeptParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Group).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.Conv).SetAlternativesFunc(completeConvSelectors)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsDropKeptParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsDropKept(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsDropKept(p *groupsDropKeptParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, err := ParseAskHuman(p.AskHuman)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	path := "/v1/groups/" + url.PathEscape(p.Group) + "/kept-permissions/" + url.PathEscape(p.Conv)
	if err := agentwire.DaemonRequest(http.MethodDelete, path, nil, nil, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintf(stdout, "%s no longer keeps group %q's permissions\n", p.Conv, p.Group)
	return rcOK
}

// --- groups stop ---

type groupsStopParams struct {
	Name     string `pos:"true" help:"Group name"`
	Force    bool   `long:"force" help:"Use tmux kill-session instead of soft /exit"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s' or '60'). Capped at 300s. Timeout = deny."`
}

func groupsStopCmd() *cobra.Command {
	return boa.CmdT[groupsStopParams]{
		Use:         "stop",
		Short:       "End every member's running tmux session in a group",
		Long:        "Soft-stops by default: injects `/exit` into each online member's CC pane via tmux send-keys. With --force, uses `tmux kill-session` (drops any unsubmitted input). Members already offline are skipped — stop is idempotent.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsStopParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Name).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsStopParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsStop(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsStop(p *groupsStopParams, stdout, stderr io.Writer) int {
	if p.Name == "" {
		fmt.Fprintf(stderr, "Error: group name is required\n")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	path := "/v1/groups/" + url.PathEscape(p.Name) + "/stop"
	if p.Force {
		path += "?force=1"
	}
	return runGroupsLifecycle(path, ask, stdout, stderr)
}

// --- groups resume ---

type groupsResumeParams struct {
	Name     string `pos:"true" help:"Group name"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial or stopped-target provenance recovery, ask the human via popup with this timeout (e.g. '30s' or '60'). Capped at 300s. Timeout = deny."`
}

func groupsResumeCmd() *cobra.Command {
	return boa.CmdT[groupsResumeParams]{
		Use:         "resume",
		Short:       "Start a tclaude session for every offline member of a group",
		Long:        "For each member with a known conv-id and no live tmux session, spawns `tclaude session new -r <conv> -d --global`. Members already online are skipped — resume is idempotent. Useful as a 'wake the team' reconciliation.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsResumeParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Name).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsResumeParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsResume(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsResume(p *groupsResumeParams, stdout, stderr io.Writer) int {
	if p.Name == "" {
		fmt.Fprintf(stderr, "Error: group name is required\n")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, err := ParseAskHuman(p.AskHuman)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	path := "/v1/groups/" + url.PathEscape(p.Name) + "/resume"
	return runGroupsLifecycle(path, ask, stdout, stderr)
}

// --- groups retire ---

type groupsRetireParams struct {
	Name       string `pos:"true" help:"Group name"`
	Status     string `long:"status" optional:"true" help:"Only retire members of this live status (comma-separated). One or more of: idle, offline, working, awaiting, error. Default (or 'all') = every member." alts:"all,idle,offline,working,awaiting,error"`
	NoShutdown bool   `long:"no-shutdown" help:"Leave each retired member's running session alive. By default retire also soft-exits the running tmux pane (sends /exit); pass this to keep the processes running."`
	Reason     string `long:"reason" short:"r" optional:"true" help:"Why the members are being retired (recorded in the audit trail)"`
	// KeepDependents opts out of each member's cascade.
	KeepDependents bool   `long:"keep-dependents" help:"Keep what refers to each retired member. By default retire also removes its own cron jobs, standing orders and automations and those addressed to it, cancels the process runs scoped to it, and clears template steps pinned to it. Kept, the cron jobs and standing orders it owns are disabled instead."`
	AskHuman       string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s' or '60'). Capped at 300s. Timeout = deny."`
}

func groupsRetireCmd() *cobra.Command {
	return boa.CmdT[groupsRetireParams]{
		Use:   "retire",
		Short: "Retire every other member of a group (bulk soft-delete)",
		Long: "Retires every OTHER active-agent member of the group in one shot — the bulk parallel of `tclaude agent retire`. " +
			"Each member is demoted to a plain conversation: its group memberships are dropped and its permission/sudo grants " +
			"revoked, but the conversation itself (.jsonl, history) is left intact and reinstatable. This is the non-destructive " +
			"bulk cleanup, not `agent delete`. " +
			"\n\n" +
			"By default each retired member's running tmux pane is also soft-exited (sends /exit); pass --no-shutdown to leave " +
			"the processes running. The CALLER's own conversation is always skipped — an agent never retires itself. Members that " +
			"aren't active agents (placeholders, already-retired convs) are skipped; retire is idempotent. " +
			"\n\n" +
			"Gated on the `groups.members.retire` permission (default human-only). Note retire leaves ALL of a member's groups, not just this one.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsRetireParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Name).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsRetireParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsRetire(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsRetire(p *groupsRetireParams, stdout, stderr io.Writer) int {
	if p.Name == "" {
		fmt.Fprintf(stderr, "Error: group name is required\n")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	// Spell shutdown out explicitly so the CLI default is independent of
	// the server-side default (which also defaults shutdown ON).
	q := url.Values{}
	if p.NoShutdown {
		q.Set("shutdown", "0")
	} else {
		q.Set("shutdown", "1")
	}
	if reason := strings.TrimSpace(p.Reason); reason != "" {
		q.Set("reason", reason)
	}
	if status := strings.TrimSpace(p.Status); status != "" {
		q.Set("status", status)
	}
	setKeepDependents(q, p.KeepDependents)
	path := "/v1/groups/" + url.PathEscape(p.Name) + "/retire?" + q.Encode()

	var resp struct {
		Group    string              `json:"group"`
		Action   string              `json:"action"`
		Members  []groupMemberResult `json:"members"`
		Warnings []string            `json:"warnings,omitempty"`
	}
	opts := agentwire.DaemonOpts{AskHuman: ask}
	if err := agentwire.DaemonRequest(http.MethodPost, path, nil, &resp, opts); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if len(resp.Members) == 0 {
		fmt.Fprintf(stdout, "Group %q has no members.\n", resp.Group)
		return rcOK
	}
	rendered := renderMemberResults(resp.Members)
	fmt.Fprintf(stdout, "Group %q — %s:\n", resp.Group, resp.Action)
	fmt.Fprintln(stdout, rendered)
	for _, warn := range resp.Warnings {
		fmt.Fprintf(stdout, "⚠ %s\n", warn)
	}
	return rcOK
}

// --- groups rebrief ---

type groupsRebriefParams struct {
	Name     string `pos:"true" help:"Group name (a deployed force — has a source template)"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s' or '60'). Capped at 300s. Timeout = deny."`
}

func groupsRebriefCmd() *cobra.Command {
	return boa.CmdT[groupsRebriefParams]{
		Use:   "rebrief",
		Short: "Re-deliver a deployed force's work pattern with its mission",
		Long: "Re-briefs a task force deployed from a template: re-delivers the source template's CURRENT work pattern " +
			"to the force's live members, with the group's recorded mission interpolated ({{mission}}/{{task}}). Useful " +
			"when the roster has drifted or the original briefing has scrolled out of context. Gated: the human always, " +
			"group owners of the group, otherwise the templates.instantiate permission. Degrades clearly: a group with no source " +
			"template, a deleted template, or a template with no work pattern is a 4xx (nothing is sent).",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsRebriefParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Name).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsRebriefParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsRebrief(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsRebrief(p *groupsRebriefParams, stdout, stderr io.Writer) int {
	if p.Name == "" {
		fmt.Fprintf(stderr, "Error: group name is required\n")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	path := "/v1/groups/" + url.PathEscape(p.Name) + "/rebrief"
	var resp struct {
		Group            string   `json:"group"`
		Template         string   `json:"template"`
		Mission          string   `json:"mission"`
		PatternDelivered int      `json:"pattern_delivered"`
		PatternErrors    []string `json:"pattern_errors"`
	}
	if err := agentwire.DaemonRequest(http.MethodPost, path, nil, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintf(stdout, "Re-briefed group %q from template %q: %d message%s delivered.\n",
		resp.Group, resp.Template, resp.PatternDelivered, plural(resp.PatternDelivered))
	for _, e := range resp.PatternErrors {
		fmt.Fprintf(stdout, "⚠ %s\n", e)
	}
	return rcOK
}

// groupMemberResult is one member's row in the reply of a command that acts
// on every member of a group (retire, stop, resume, stand-down).
type groupMemberResult struct {
	AgentID  string   `json:"agent_id,omitempty"`
	ConvID   string   `json:"conv_id"`
	Title    string   `json:"title,omitempty"`
	Action   string   `json:"action"`
	Detail   string   `json:"detail,omitempty"`
	TmuxSes  string   `json:"tmux_session,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	Changes  []string `json:"changes,omitempty"`
}

// renderMemberResults renders those rows as the ID/NAME/ACTION/DETAIL table
// the commands share.
func renderMemberResults(members []groupMemberResult) string {
	tbl := table.New(
		table.Column{Header: "ID", Width: 12},
		table.Column{Header: "NAME", MinWidth: 8, Weight: 0.6, Truncate: true},
		table.Column{Header: "ACTION", MinWidth: 10, Weight: 0.6, Truncate: true},
		table.Column{Header: "DETAIL", MinWidth: 10, Weight: 1.4, Truncate: true},
	)
	tbl.SetTerminalWidth(table.GetTerminalWidth())
	for _, m := range members {
		name := m.Title
		if name == "" {
			name = "(unnamed)"
		}
		tbl.AddRow(table.Row{Cells: []string{
			agentwire.ShortAgentID(m.AgentID, m.ConvID), name, m.Action, m.Detail,
		}})
	}
	return tbl.Render()
}

// runGroupsLifecycle is shared between stop/resume — both endpoints
// return the same per-member result shape, only the action label
// changes.
func runGroupsLifecycle(path string, ask time.Duration, stdout, stderr io.Writer) int {
	var resp struct {
		Group   string              `json:"group"`
		Action  string              `json:"action"`
		Members []groupMemberResult `json:"members"`
	}
	// Both endpoints WAIT: stop holds until each agent's pane is actually gone,
	// resume until each resumed agent is confirmed online. With a fan-out over a
	// whole group that runs well past the 10s default, and a client that gave up
	// early would report "the daemon did not answer" for work the daemon is
	// finishing correctly — the exact case (an agent that never comes up) these
	// waits exist to report.
	opts := agentwire.DaemonOpts{AskHuman: ask, Timeout: 5 * time.Minute}
	err := agentwire.DaemonRequest(http.MethodPost, path, nil, &resp, opts)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if len(resp.Members) == 0 {
		fmt.Fprintf(stdout, "Group %q has no members.\n", resp.Group)
		return rcOK
	}
	rendered := renderMemberResults(resp.Members)
	fmt.Fprintf(stdout, "Group %q — %s:\n", resp.Group, resp.Action)
	fmt.Fprintln(stdout, rendered)
	for _, member := range resp.Members {
		for _, warning := range member.Warnings {
			fmt.Fprintf(stdout, "Warning (%s): %s\n",
				agentwire.ShortAgentID(member.AgentID, member.ConvID), warning)
		}
		for _, change := range member.Changes {
			fmt.Fprintf(stdout, "Changed since last launch (%s): %s\n",
				agentwire.ShortAgentID(member.AgentID, member.ConvID), change)
		}
	}
	return rcOK
}

// --- groups update-member ---

type groupsUpdateMemberParams struct {
	Group    string `pos:"true" help:"Group name"`
	Conv     string `pos:"true" help:"Conversation: UUID, prefix, or current title"`
	Role     string `long:"role" short:"r" optional:"true" help:"New role label (pass empty string to clear)"`
	Descr    string `long:"descr" short:"d" optional:"true" help:"New description (pass empty string to clear)"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s' or '60'). Capped at 300s. Timeout = deny."`
}

func groupsUpdateMemberCmd() *cobra.Command {
	return boa.CmdT[groupsUpdateMemberParams]{
		Use:         "update-member",
		Short:       "Edit role/descr on an existing group member",
		Long:        "Patch the role or descr of a member already in a group. Only the flags you pass are touched; pass an empty string (e.g. --role='') to clear a field. To rename an agent use `tclaude agent rename` — an agent's single name is its conversation title, not a per-group field. Same human-only gate as `add`/`remove`.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsUpdateMemberParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Group).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.Conv).SetAlternativesFunc(completeConvSelectors)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsUpdateMemberParams, cmd *cobra.Command, _ []string) {
			os.Exit(runGroupsUpdateMember(p, cmd, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsUpdateMember(p *groupsUpdateMemberParams, cmd *cobra.Command, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, err := ParseAskHuman(p.AskHuman)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	body := map[string]any{}
	if cmd.Flags().Changed("role") {
		body["role"] = p.Role
	}
	if cmd.Flags().Changed("descr") {
		body["descr"] = p.Descr
	}
	if len(body) == 0 {
		fmt.Fprintf(stderr, "Error: at least one of --role / --descr is required\n")
		return rcInvalidArg
	}
	if ask > 0 {
		fmt.Fprintf(stdout, "Waiting up to %s for human approval...\n", ask)
	}
	var resp struct {
		ConvID string `json:"conv_id"`
	}
	path := "/v1/groups/" + url.PathEscape(p.Group) + "/members/" + url.PathEscape(p.Conv)
	if err := agentwire.DaemonRequest(http.MethodPatch, path, body, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintf(stdout, "Updated %s in group %q\n", agentwire.ShortID(resp.ConvID), p.Group)
	return rcOK
}

// --- groups archive / unarchive ---

type groupsArchiveParams struct {
	Name     string `pos:"true" help:"Group name"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s'). Capped at 300s. Timeout = deny."`
}

func groupsArchiveCmd() *cobra.Command {
	return boa.CmdT[groupsArchiveParams]{
		Use:   "archive",
		Short: "Archive (soft-delete) a group",
		Long: "Soft-deletes the group: freezes membership + ownership, refuses " +
			"future mutating operations (add/remove members, grant/revoke owners, " +
			"messages), and hides the group from default listings. Message " +
			"history is preserved. Distinct from `groups rm` (which destroys " +
			"the group + history outright). Reverse with `groups unarchive`.\n\n" +
			"Note: archive does NOT auto-stop the group's running members. " +
			"If you also want to end the running tmux panes, run `groups stop` " +
			"first — the two-step keeps the destructive part visible.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsArchiveParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Name).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsArchiveParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsArchiveOrUnarchive(p.Name, "archive", p.AskHuman, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func groupsUnarchiveCmd() *cobra.Command {
	return boa.CmdT[groupsArchiveParams]{
		Use:         "unarchive",
		Short:       "Reverse `groups archive` — re-activate a soft-deleted group",
		Long:        "Clears the group's archived flag so mutating operations are accepted again and the group reappears in default listings. Idempotent on already-active groups.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsArchiveParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Name).SetAlternativesFunc(completeArchivedGroupNames)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsArchiveParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsArchiveOrUnarchive(p.Name, "unarchive", p.AskHuman, cliStdout, cliStderr))
		},
	}.ToCobra()
}

// --- groups nest ---

type groupsNestParams struct {
	Name     string `pos:"true" help:"Group to nest (the child)"`
	Under    string `long:"under" optional:"true" help:"Parent group to nest this one under."`
	None     bool   `long:"none" help:"Clear the parent — make this group top-level again."`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s'). Capped at 300s. Timeout = deny."`
}

func groupsNestCmd() *cobra.Command {
	return boa.CmdT[groupsNestParams]{
		Use:   "nest",
		Short: "Nest a group under another (dashboard tree), or clear its parent",
		Long: "Sets (with --under <parent>) or clears (with --none) a group's parent, " +
			"nesting it as a subgroup on the dashboard's Groups tab. A nested group draws " +
			"inside its parent, so collapsing the parent hides the whole subtree — a way to " +
			"declutter the board and bring groups back when needed.\n\n" +
			"This is board-organisation ONLY: nesting shapes the visual tree and does not " +
			"change messaging, permissions, cron multicast or spawn targets — none of those " +
			"traverse the parent edge. Arbitrary depth is allowed; a nesting that would form " +
			"a loop (a group under itself or one of its own descendants) is refused.\n\n" +
			"Reference is by group, and survives a parent rename. Deleting a parent group " +
			"automatically returns its children to the top level.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsNestParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Name).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.Under).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsNestParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsNest(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsNest(p *groupsNestParams, stdout, stderr io.Writer) int {
	if p.Name == "" {
		fmt.Fprintf(stderr, "Error: group name is required\n")
		return rcInvalidArg
	}
	under := strings.TrimSpace(p.Under)
	switch {
	case p.None && under != "":
		fmt.Fprintf(stderr, "Error: pass either --under <parent> or --none, not both\n")
		return rcInvalidArg
	case !p.None && under == "":
		fmt.Fprintf(stderr, "Error: specify a parent with --under <parent>, or --none to clear\n")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	var resp struct {
		Group  string `json:"group"`
		Parent string `json:"parent"`
		Action string `json:"action"`
	}
	// under == "" here means --none → clear the parent.
	body := map[string]any{"parent": under}
	path := "/v1/groups/" + url.PathEscape(p.Name) + "/parent"
	if err := agentwire.DaemonRequest(http.MethodPut, path, body, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if resp.Parent == "" {
		fmt.Fprintf(stdout, "%s: now top-level (parent cleared)\n", resp.Group)
	} else {
		fmt.Fprintf(stdout, "%s: nested under %s\n", resp.Group, resp.Parent)
	}
	return rcOK
}

// --- groups clone ---

type groupsCloneParams struct {
	Source   string `pos:"true" help:"Source group to clone"`
	NewName  string `pos:"true" optional:"true" help:"Optional new group name (defaults to <source>-c-<N>)"`
	NoAgents bool   `long:"no-agents" help:"Clone only the group's settings + owners — do NOT clone the member agents. The new group comes up with no members."`
	// NoBoardOptions leaves the board's setup out (docs/taskboard.md).
	NoBoardOptions bool   `long:"no-board-options" help:"Leave the task board's setup (options, custom columns; never tasks) out of the clone; it is copied by default"`
	AskHuman       string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s'). Capped at 300s. Timeout = deny."`
}

func groupsCloneCmd() *cobra.Command {
	return boa.CmdT[groupsCloneParams]{
		Use:   "clone",
		Short: "Clone an entire group: snapshot members + owners, fork each into a new group",
		Long: "Clones every member of <source> via the same `agent clone` machinery, " +
			"attaches the clones to a new group, and copies <source>'s owners (same conv-ids) " +
			"onto the new group. The source group is left untouched.\n\n" +
			"Default new group name is <source>-c-<N> (smallest free N globally). " +
			"Clone-of-a-clone strips the existing -c-<N> suffix before computing the next " +
			"so names don't nest.\n\n" +
			"Each member clone uses the copy-jsonl path so the clone starts with the " +
			"source's conversation history. Owners stay as the same conv-id (no clone). " +
			"Per-conv permissions on each member are copied to the clone (best-effort).\n\n" +
			"The new group always carries every source setting — default directory, " +
			"description, startup context, environment, attachment, default profile, max-members cap and the notify " +
			"switch, and its task board's setup (options and custom columns, never tasks) unless you pass " +
			"--no-board-options.\n\n" +
			"Pass --no-agents to clone only the group's settings + owners and skip the " +
			"member agents entirely (the new group comes up with no members).",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsCloneParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Source).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsCloneParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsClone(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsClone(p *groupsCloneParams, stdout, stderr io.Writer) int {
	if p.Source == "" {
		fmt.Fprintf(stderr, "Error: source group is required\n")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	body := map[string]any{}
	if p.NewName != "" {
		body["new_name"] = p.NewName
	}
	if p.NoAgents {
		body["no_clone_members"] = true
	}
	if p.NoBoardOptions {
		body["no_board_options"] = true
	}
	var resp struct {
		Group        string `json:"group"`
		SrcGroup     string `json:"src_group"`
		OwnersCopied int    `json:"owners_copied"`
		Members      []struct {
			SrcConv string `json:"src_conv"`
			NewConv string `json:"new_conv,omitempty"`
			Title   string `json:"title,omitempty"`
			Label   string `json:"label,omitempty"`
			Error   string `json:"error,omitempty"`
		} `json:"members"`
	}
	path := "/v1/groups/" + url.PathEscape(p.Source) + "/clone"
	if err := DaemonRequestWithWriteProof(http.MethodPost, path,
		func(token string) any { return withWriteProofToken(body, token) },
		&resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintf(stdout, "%s -> %s (%d owner(s) copied)\n",
		resp.SrcGroup, resp.Group, resp.OwnersCopied)
	if p.NoAgents {
		fmt.Fprintf(stdout, "  (settings + owners only — no member agents cloned)\n")
	}
	failed := 0
	for _, m := range resp.Members {
		if m.Error != "" {
			fmt.Fprintf(stdout, "  ! %s -> FAILED: %s\n", m.SrcConv, m.Error)
			failed++
			continue
		}
		fmt.Fprintf(stdout, "  + %s -> %s (title %s)\n",
			m.SrcConv, m.NewConv, m.Title)
	}
	if failed > 0 {
		fmt.Fprintf(stderr, "%d member(s) failed; retry with `tclaude agent clone <src-conv> --target %s`\n",
			failed, resp.Group)
		return rcIOFailure
	}
	return rcOK
}

// --- groups rename ---

type groupsRenameParams struct {
	Old      string `pos:"true" help:"Existing group name"`
	New      string `pos:"true" help:"New group name"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s'). Capped at 300s. Timeout = deny."`
}

func groupsRenameCmd() *cobra.Command {
	return boa.CmdT[groupsRenameParams]{
		Use:   "rename",
		Short: "Rename a group",
		Long: "Rename a group's canonical name. Membership, ownership, " +
			"messages, and cron jobs all stay attached (the schema uses " +
			"integer foreign keys, so the rename is a single-row update). " +
			"Same-name rename is a no-op. The previous name is recorded in " +
			"agent_group_audit so the history is debuggable.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsRenameParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Old).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsRenameParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsRename(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsRename(p *groupsRenameParams, stdout, stderr io.Writer) int {
	if p.Old == "" || p.New == "" {
		fmt.Fprintf(stderr, "Error: both <old> and <new> names are required\n")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	var resp struct {
		Group   string `json:"group"`
		OldName string `json:"old_name"`
		Action  string `json:"action"`
	}
	body := map[string]string{"new_name": p.New}
	path := "/v1/groups/" + url.PathEscape(p.Old) + "/rename"
	if err := agentwire.DaemonRequest(http.MethodPost, path, body, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if resp.OldName == resp.Group {
		fmt.Fprintf(stdout, "%s: no-op (same name)\n", resp.Group)
	} else {
		fmt.Fprintf(stdout, "%s -> %s\n", resp.OldName, resp.Group)
	}
	return rcOK
}

// --- groups set-descr ---

type groupsSetDescrParams struct {
	Group    string `pos:"true" help:"Group to configure"`
	Descr    string `pos:"true" optional:"true" help:"New one-line description for the group. Omit to clear it."`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s'). Capped at 300s. Timeout = deny."`
}

func groupsSetDescrCmd() *cobra.Command {
	return boa.CmdT[groupsSetDescrParams]{
		Use:   "set-descr",
		Short: "Set (or clear) a group's description",
		Long: "Set the group's own one-line description — the text shown next " +
			"to the group name on the dashboard. This is the group entity's " +
			"description, distinct from the per-member descr edited with " +
			"`groups update-member`. Pass the new description as the second " +
			"argument; omit it to clear the description. Gated on the " +
			"`groups.settings.description` permission (or the `groups.admin` umbrella; default human-only).",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsSetDescrParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Group).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsSetDescrParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsSetDescr(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsSetDescr(p *groupsSetDescrParams, stdout, stderr io.Writer) int {
	if p.Group == "" {
		fmt.Fprintf(stderr, "Error: group name is required\n")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	var resp struct {
		Group string `json:"group"`
		Descr string `json:"descr"`
	}
	// descr is *string server-side, so an omitted positional sends ""
	// — distinct from omitting the field — which clears the description.
	body := map[string]any{"descr": p.Descr}
	path := "/v1/groups/" + url.PathEscape(p.Group)
	if err := agentwire.DaemonRequest(http.MethodPatch, path, body, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if resp.Descr == "" {
		fmt.Fprintf(stdout, "%s: description cleared\n", resp.Group)
	} else {
		fmt.Fprintf(stdout, "%s: description set to %q\n", resp.Group, resp.Descr)
	}
	return rcOK
}

// --- groups set-default-dir ---

type groupsSetDefaultDirParams struct {
	Group    string `pos:"true" help:"Group to configure"`
	Dir      string `pos:"true" optional:"true" help:"Default working directory for agents spawned into this group. Relative paths resolve against the current directory. Omit to clear the default."`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s'). Capped at 300s. Timeout = deny."`
}

func groupsSetDefaultDirCmd() *cobra.Command {
	return boa.CmdT[groupsSetDefaultDirParams]{
		Use:   "set-default-dir",
		Short: "Set (or clear) a group's default spawn directory",
		Long: "Set the working directory pre-filled into the spawn form for " +
			"agents created directly into this group. The daemon also " +
			"substitutes it server-side when a spawn request leaves cwd " +
			"blank, so `tclaude agent spawn <group>` without --cwd and the " +
			"dashboard's '+ spawn agent' button both inherit it. Omit <dir> " +
			"to clear the default (`agent spawn` then uses the caller's cwd). " +
			"Gated on the `groups.settings.default-dir` permission (or the `groups.admin` umbrella; default human-only).",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsSetDefaultDirParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Group).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsSetDefaultDirParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsSetDefaultDir(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsSetDefaultDir(p *groupsSetDefaultDirParams, stdout, stderr io.Writer) int {
	if p.Group == "" {
		fmt.Fprintf(stderr, "Error: group name is required\n")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	// Resolve a non-empty path to absolute so the stored value is
	// unambiguous regardless of where the spawn later runs from.
	dir := strings.TrimSpace(p.Dir)
	if dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			fmt.Fprintf(stderr, "Error: resolving %q: %v\n", dir, err)
			return rcInvalidArg
		}
		dir = abs
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	var resp struct {
		Group      string `json:"group"`
		DefaultCwd string `json:"default_cwd"`
	}
	body := map[string]string{"default_cwd": dir}
	path := "/v1/groups/" + url.PathEscape(p.Group)
	if err := agentwire.DaemonRequest(http.MethodPatch, path, body, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if resp.DefaultCwd == "" {
		fmt.Fprintf(stdout, "%s: default spawn dir cleared\n", resp.Group)
	} else {
		fmt.Fprintf(stdout, "%s: default spawn dir set to %s\n", resp.Group, resp.DefaultCwd)
	}
	return rcOK
}

// --- groups set-default-profile ---

type groupsSetDefaultProfileParams struct {
	Group    string `pos:"true" help:"Group to configure"`
	Profile  string `pos:"true" optional:"true" help:"Name of the spawn profile whose launch fields fill blank spawn fields for this group's agents. Omit to clear the default."`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s'). Capped at 300s. Timeout = deny."`
}

func groupsSetDefaultProfileCmd() *cobra.Command {
	return boa.CmdT[groupsSetDefaultProfileParams]{
		Use:   "set-default-profile",
		Short: "Set (or clear) a group's default spawn profile",
		Long: "Set the spawn profile (JOH-210) whose launch fields " +
			"(harness/model/effort/sandbox/…) fill blank spawn fields server-side, " +
			"so `tclaude agent spawn <group>`, the dashboard's '+ spawn agent' " +
			"button and group-template instantiation all inherit it. The profile " +
			"carries its own harness, so a group can default its team onto a Codex " +
			"profile — the harness-correct replacement for the retired " +
			"`set-default-model`. Omit <profile> to clear the default. Gated on " +
			"the `groups.settings.default-profile` permission (or the `groups.admin` umbrella; default human-only).",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsSetDefaultProfileParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Group).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.Profile).SetAlternativesFunc(completeSpawnProfileNames)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsSetDefaultProfileParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsSetDefaultProfile(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsSetDefaultProfile(p *groupsSetDefaultProfileParams, stdout, stderr io.Writer) int {
	if p.Group == "" {
		fmt.Fprintf(stderr, "Error: group name is required\n")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	var resp struct {
		Group          string `json:"group"`
		DefaultProfile string `json:"default_profile"`
	}
	// The daemon validates the profile exists ("" clears the default).
	body := map[string]string{"default_profile": strings.TrimSpace(p.Profile)}
	path := "/v1/groups/" + url.PathEscape(p.Group)
	if err := agentwire.DaemonRequest(http.MethodPatch, path, body, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if resp.DefaultProfile == "" {
		fmt.Fprintf(stdout, "%s: default profile cleared\n", resp.Group)
	} else {
		fmt.Fprintf(stdout, "%s: default profile set to %s\n", resp.Group, resp.DefaultProfile)
	}
	return rcOK
}

// --- groups set-remote-control ---

type groupsSetRemoteControlParams struct {
	Group    string `pos:"true" help:"Group to configure"`
	Policy   string `pos:"true" optional:"true" help:"Remote-control policy: 'optin' (force Claude Code Remote Access on for this group's agents), 'deny' (force it off, overriding the profile), or 'inherit' (defer to the spawn profile's default). Omit to clear the override (inherit)."`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s'). Capped at 300s. Timeout = deny."`
}

func groupsSetRemoteControlCmd() *cobra.Command {
	return boa.CmdT[groupsSetRemoteControlParams]{
		Use:   "set-remote-control",
		Short: "Set (or clear) a group's remote-control policy",
		Long: "Set the group's remote-control DEFAULT, which overrides a spawn profile's " +
			"remote-control default at spawn (JOH-262): 'optin' defaults Claude Code's built-in " +
			"Remote Access on for agents spawned into the group, 'deny' defaults it off " +
			"(even when the profile defaults it on), and 'inherit' (the default) defers to the " +
			"profile. This is a default, not a lock — an explicit per-spawn value (the dashboard " +
			"checkbox / `agent spawn --remote-control`) wins over it. Omit <policy> to clear back " +
			"to inherit. Codex agents have no Remote Access, so a default-on is silently a no-op " +
			"for them. Gated on the `groups.settings.remote-control-policy` permission (or the `groups.admin` umbrella; default human-only).",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsSetRemoteControlParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Group).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.Policy).SetAlternatives([]string{"inherit", "optin", "deny"})
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsSetRemoteControlParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsSetRemoteControl(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsSetRemoteControl(p *groupsSetRemoteControlParams, stdout, stderr io.Writer) int {
	if p.Group == "" {
		fmt.Fprintf(stderr, "Error: group name is required\n")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	// Omitting the policy clears the override (inherit), mirroring the
	// set-default-profile "omit to clear" convention. The daemon validates the
	// token (inherit|optin|deny).
	policy := strings.TrimSpace(p.Policy)
	if policy == "" {
		policy = "inherit"
	}
	var resp struct {
		Group               string `json:"group"`
		RemoteControlPolicy string `json:"remote_control_policy"`
	}
	body := map[string]string{"remote_control_policy": policy}
	path := "/v1/groups/" + url.PathEscape(p.Group)
	if err := agentwire.DaemonRequest(http.MethodPatch, path, body, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintf(stdout, "%s: remote-control policy set to %s\n", resp.Group, resp.RemoteControlPolicy)
	return rcOK
}

// --- groups set-reinject ---

type groupsSetReinjectParams struct {
	Group    string `pos:"true" help:"Group to configure"`
	Mode     string `pos:"true" optional:"true" help:"What to re-inject after a compaction or /clear: 'contexts' (identity + group/profile startup context; the default), 'identity' (identity only), or 'off'. Omit to reset to contexts."`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s'). Capped at 300s. Timeout = deny."`
}

func groupsSetReinjectCmd() *cobra.Command {
	return boa.CmdT[groupsSetReinjectParams]{
		Use:   "set-reinject",
		Short: "Set what tclaude re-injects into a group's agents after compaction or /clear",
		Long: "After a member agent's context is compacted, tclaude queues a message re-injecting its " +
			"identity and the startup context it was spawned with (after /clear: identity only). " +
			"'contexts' (the default) does exactly that, 'identity' re-injects only the identity after " +
			"a compaction too, and 'off' re-injects nothing. The setting of the agent's spawn group " +
			"applies (or, once it has left it, its oldest-joined group). Gated on the " +
			"`groups.settings.default-context` permission (or the `groups.admin` umbrella).",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsSetReinjectParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Group).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.Mode).SetAlternatives([]string{"contexts", "identity", "off"})
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsSetReinjectParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsSetReinject(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsSetReinject(p *groupsSetReinjectParams, stdout, stderr io.Writer) int {
	if p.Group == "" {
		fmt.Fprintf(stderr, "Error: group name is required\n")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	mode := strings.TrimSpace(p.Mode)
	if mode == "" {
		mode = db.ReinjectContexts
	}
	if !db.ValidReinjectAfterCompact(mode) {
		fmt.Fprintf(stderr, "Error: invalid mode %q (want contexts, identity, or off)\n", mode)
		return rcInvalidArg
	}
	var resp struct {
		Group                string `json:"group"`
		ReinjectAfterCompact string `json:"reinject_after_compact"`
	}
	body := map[string]string{"reinject_after_compact": mode}
	path := "/v1/groups/" + url.PathEscape(p.Group)
	if err := agentwire.DaemonRequest(http.MethodPatch, path, body, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintf(stdout, "%s: re-inject after compact set to %s\n", resp.Group, resp.ReinjectAfterCompact)
	return rcOK
}

// --- groups set-task-channel ---

type groupsSetTaskChannelParams struct {
	Group    string `pos:"true" help:"Group to configure"`
	Channel  string `pos:"true" optional:"true" help:"'main' (the default), 'none', or a channel of the group or of one it is linked to: ch:name, ch:group/name, or its id. Omit to reset to main."`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s'). Capped at 300s. Timeout = deny."`
}

func groupsSetTaskChannelCmd() *cobra.Command {
	return boa.CmdT[groupsSetTaskChannelParams]{
		Use:   "set-task-channel",
		Short: "Set in which chat channel the tasks of a group's new agents are posted",
		Long: "With the chat on, the task that an agent is spawned with becomes a thread, and the agent reads it " +
			"there. This says where, for spawns that do not say it themselves (`tclaude agent spawn --thread-in`): " +
			"the group's main channel, another one, or 'none' for no thread. Gated on the " +
			"`groups.settings.task-channel` permission (or the `groups.admin` umbrella).",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsSetTaskChannelParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Group).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsSetTaskChannelParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsSetTaskChannel(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsSetTaskChannel(p *groupsSetTaskChannelParams, stdout, stderr io.Writer) int {
	if p.Group == "" {
		fmt.Fprintf(stderr, "Error: group name is required\n")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	channel := strings.TrimSpace(p.Channel)
	if channel == db.ChatMainName {
		channel = ""
	}
	var resp struct {
		Group            string `json:"group"`
		ChatStartChannel string `json:"chat_start_channel"`
	}
	if err := agentwire.DaemonRequest(http.MethodPatch, "/v1/groups/"+url.PathEscape(p.Group), map[string]string{"chat_start_channel": channel}, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	switch resp.ChatStartChannel {
	case "":
		fmt.Fprintf(stdout, "%s: the tasks of new agents are posted in the main channel\n", resp.Group)
	case db.ChatStartNone:
		fmt.Fprintf(stdout, "%s: new agents get their task directly, without a thread\n", resp.Group)
	default:
		fmt.Fprintf(stdout, "%s: the tasks of new agents are posted in %s\n", resp.Group, cmp.Or(channel, resp.ChatStartChannel))
	}
	return rcOK
}

// --- groups set-owner-scopes ---

type groupsSetOwnerScopesParams struct {
	Group    string `pos:"true" help:"Group to configure"`
	Scopes   string `pos:"true" optional:"true" help:"Owner-grant constraint map as JSON, e.g. '{\"groups.members.spawn\": {\"spawn_profile\": [\"reviewer\"]}}'. Omit (and omit --file) to clear every constraint."`
	File     string `long:"file" short:"f" optional:"true" help:"Read the JSON map from this file instead of the positional argument ('-' reads stdin). Mutually exclusive with the positional argument."`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s'). Capped at 300s. Timeout = deny."`
}

func groupsSetOwnerScopesCmd() *cobra.Command {
	return boa.CmdT[groupsSetOwnerScopesParams]{
		Use:   "set-owner-scopes",
		Short: "Constrain (or clear) this group's automatic owner grants",
		Long: "Owning a group contributes a documented set of ordinary permission grants scoped to that group. " +
			"This command adds constraints to those grants for one group, as a JSON map " +
			"from permission slug to scope: '{\"groups.members.spawn\": {\"spawn_profile\": [\"reviewer\"]}}' " +
			"means this group's automatic owner grant permits spawning only with the " +
			"reviewer profile, and is refused otherwise.\n\n" +
			"It constrains ONLY this group's owner-contributed grant. Other positive grants compose with it " +
			"and are untouched — constrain those with `permissions grant --scope`. It is also per-group: an owner " +
			"of this group and another is confined only when acting on this one. Omit <scopes> (and " +
			"--file) to clear the extra constraints. " +
			"Gated on `groups.settings.owner-scopes` (or `groups.admin`) plus `permissions.grant` and `permissions.revoke` " +
			"(default human-only), because a write can both add and remove a narrowing.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsSetOwnerScopesParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Group).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsSetOwnerScopesParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsSetOwnerScopes(p, os.Stdin, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsSetOwnerScopes(p *groupsSetOwnerScopesParams, stdin io.Reader, stdout, stderr io.Writer) int {
	if p.Group == "" {
		fmt.Fprintf(stderr, "Error: group name is required\n")
		return rcInvalidArg
	}
	source, rc := resolveBodyInput(p.Scopes, p.File, "the scopes argument", stdin, stderr)
	if rc != rcOK {
		return rc
	}
	raw := strings.TrimSpace(source)
	// An omitted map clears the narrowing. "{}" is the same statement written
	// out, and the daemon canonicalizes both to "no narrowing".
	if raw == "" {
		raw = "{}"
	}
	var scopes map[string]any
	if err := json.Unmarshal([]byte(raw), &scopes); err != nil {
		fmt.Fprintf(stderr, "Error: owner scopes must be a JSON object mapping a permission slug to a scope: %v\n", err)
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	var resp struct {
		Group       string         `json:"group"`
		OwnerScopes map[string]any `json:"owner_scopes"`
	}
	body := map[string]any{"owner_scopes": scopes}
	path := "/v1/groups/" + url.PathEscape(p.Group)
	if err := agentwire.DaemonRequest(http.MethodPatch, path, body, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if len(resp.OwnerScopes) == 0 {
		fmt.Fprintf(stdout, "%s: owner-grant constraints cleared\n", resp.Group)
		return rcOK
	}
	rendered, err := json.Marshal(resp.OwnerScopes)
	if err != nil {
		fmt.Fprintf(stdout, "%s: owner-grant constraints set for %d slug(s)\n", resp.Group, len(resp.OwnerScopes))
		return rcOK
	}
	fmt.Fprintf(stdout, "%s: owner-grant constraints set to %s\n", resp.Group, rendered)
	return rcOK
}

// --- groups set-environment ---

type groupsSetEnvironmentParams struct {
	Group       string   `pos:"true" help:"Group to configure"`
	Environment []string `long:"env" optional:"true" help:"NAME=value entry. Repeatable; omit all entries to clear."`
	AskHuman    string   `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout."`
}

func groupsSetEnvironmentCmd() *cobra.Command {
	return boa.CmdT[groupsSetEnvironmentParams]{
		Use:         "set-environment",
		Short:       "Replace or clear a group's common spawn environment",
		Long:        "Replace the environment inherited by fresh spawns in this group. Repeat --env NAME=value; omit --env to clear it. A running process keeps its environment; the group values are read again on its next stop/resume, restart, clone or reincarnate.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsSetEnvironmentParams, cmd *cobra.Command) error {
			boa.GetParamT(ctx, &p.Group).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			boa.GetParamT(ctx, &p.Environment).SetNoFlag(true)
			cmd.Flags().StringArrayVar(&p.Environment, "env", nil, "NAME=value entry. Repeatable; values may contain commas or '='. Omit all entries to clear.")
			return nil
		},
		RunFunc: func(p *groupsSetEnvironmentParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsSetEnvironment(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsSetEnvironment(p *groupsSetEnvironmentParams, stdout, stderr io.Writer) int {
	if strings.TrimSpace(p.Group) == "" {
		fmt.Fprintln(stderr, "Error: group name is required")
		return rcInvalidArg
	}
	environment, err := parseEnvironmentFlags(p.Environment)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, err := ParseAskHuman(p.AskHuman)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	var resp struct {
		Group       string                           `json:"group"`
		Environment []sandboxpolicy.EnvironmentEntry `json:"environment"`
	}
	body := map[string]any{"environment": environment}
	if err := agentwire.DaemonRequest(http.MethodPatch, "/v1/groups/"+url.PathEscape(p.Group), body, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintf(stdout, "%s: spawn environment set (%d variables)\n", resp.Group, len(resp.Environment))
	return rcOK
}

// --- groups set-context ---

type groupsSetContextParams struct {
	Group    string `pos:"true" help:"Group to configure"`
	Context  string `pos:"true" optional:"true" help:"Startup context delivered to the inbox of agents spawned into this group. Omit (and omit --file) to clear it."`
	File     string `long:"file" short:"f" optional:"true" help:"Read the startup context from this file instead of the positional argument ('-' reads stdin). Sidesteps shell quoting — best for long, multi-line, or backtick-containing context. Mutually exclusive with the positional argument."`
	IfMatch  string `long:"if-match" optional:"true" help:"Write only if the current context still has this hash (the hash groups show prints); otherwise refuse with the current hash and change nothing. A check, never a permission."`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s'). Capped at 300s. Timeout = deny."`
}

func groupsSetContextCmd() *cobra.Command {
	return boa.CmdT[groupsSetContextParams]{
		Use:   "set-context",
		Short: "Set (or clear) a group's shared startup context",
		Long: "Set a block of guidance that the daemon delivers to the inbox of every " +
			"agent spawned into this group, as part of its startup briefing. Pass " +
			"the context as the second argument, or with --file to load it from " +
			"a file (--file - reads stdin). The file form is better for long or " +
			"multi-line context and sidesteps shell quoting, including backticks " +
			"the shell would otherwise eat from an inline string. Omit both to " +
			"clear it. Each spawn can still opt out individually (the dashboard's " +
			"'include group default context' checkbox). Read the current context " +
			"and its hash with `groups show` first, and pass --if-match <hash> so a " +
			"context changed meanwhile is never overwritten: the write is then refused " +
			"with the current hash. Gated on the " +
			"`groups.settings.default-context` permission (or the `groups.admin` umbrella; default human-only).",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsSetContextParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Group).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsSetContextParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsSetContext(p, os.Stdin, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsSetContext(p *groupsSetContextParams, stdin io.Reader, stdout, stderr io.Writer) int {
	if p.Group == "" {
		fmt.Fprintf(stderr, "Error: group name is required\n")
		return rcInvalidArg
	}
	context, rc := resolveBodyInput(p.Context, p.File, "the context argument", stdin, stderr)
	if rc != rcOK {
		return rc
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	var resp struct {
		Group          string `json:"group"`
		DefaultContext string `json:"default_context"`
	}
	body := map[string]string{"default_context": context}
	if p.IfMatch != "" {
		body["default_context_if_match"] = p.IfMatch
	}
	path := "/v1/groups/" + url.PathEscape(p.Group)
	if err := agentwire.DaemonRequest(http.MethodPatch, path, body, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		if rc, ok := renderGroupContextConflict(err, p.Group, stderr); ok {
			return rc
		}
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if resp.DefaultContext == "" {
		fmt.Fprintf(stdout, "%s: startup context cleared\n", resp.Group)
	} else {
		fmt.Fprintf(stdout, "%s: startup context set (%d chars)\n", resp.Group, len(resp.DefaultContext))
	}
	return rcOK
}

// RunGroupsSetContext is groups set-context for callers outside the CLI's
// flag parsing (flow tests): ifMatch is --if-match, "" for none.
func RunGroupsSetContext(group, context, ifMatch string, stdout, stderr io.Writer) int {
	return runGroupsSetContext(&groupsSetContextParams{Group: group, Context: context, IfMatch: ifMatch}, strings.NewReader(""), stdout, stderr)
}

// renderGroupContextConflict explains a refused --if-match: the context
// changed since it was read, with the hash it has now.
func renderGroupContextConflict(err error, group string, stderr io.Writer) (int, bool) {
	var daemonErr *agentwire.DaemonError
	if !errors.As(err, &daemonErr) || daemonErr.Status != http.StatusConflict || daemonErr.Code != "group_context_conflict" {
		return 0, false
	}
	var conflict struct {
		CurrentHash string `json:"current_hash"`
	}
	_ = json.Unmarshal([]byte(daemonErr.Raw), &conflict)
	if conflict.CurrentHash == "" {
		fmt.Fprintf(stderr, "Error: %s's startup context changed since you read it; nothing was written.\n", group)
		fmt.Fprintf(stderr, "Read it again with `tclaude agent groups show %s` (it needs groups.context.read), merge, and retry with its hash. Never blind-overwrite.\n", group)
		return MapDaemonErrorToRC(err), true
	}
	fmt.Fprintf(stderr, "Error: %s's startup context changed since you read it (current hash %s); nothing was written.\n", group, conflict.CurrentHash)
	fmt.Fprintf(stderr, "Read it again with `tclaude agent groups show %s`, merge, and retry with --if-match %s. Never blind-overwrite.\n", group, conflict.CurrentHash)
	return MapDaemonErrorToRC(err), true
}

// --- groups set-max-members ---

type groupsSetMaxMembersParams struct {
	Group    string `pos:"true" help:"Group to configure"`
	Max      string `pos:"true" optional:"true" help:"Hard cap on the group's member count. A spawn that would exceed it is refused. Omit (or pass 0) to clear the cap (unlimited)."`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s'). Capped at 300s. Timeout = deny."`
}

func groupsSetMaxMembersCmd() *cobra.Command {
	return boa.CmdT[groupsSetMaxMembersParams]{
		Use:   "set-max-members",
		Short: "Set (or clear) a group's hard member cap",
		Long: "Cap how many members a group may hold. A `tclaude agent spawn` " +
			"that would push the group over the cap is refused with 409 — the " +
			"spawn-guardrail layer that keeps a spawn-capable agent from growing " +
			"a team without bound. The cap is a hard property of the group: it " +
			"applies to every caller, the human included; a human raises it to " +
			"add more. Omit <max> or pass 0 to clear it (unlimited, the " +
			"default). Gated on the `groups.settings.max-members` permission (or the " +
			"`groups.admin` umbrella; default human-only).",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsSetMaxMembersParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Group).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsSetMaxMembersParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsSetMaxMembers(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsSetMaxMembers(p *groupsSetMaxMembersParams, stdout, stderr io.Writer) int {
	if p.Group == "" {
		fmt.Fprintf(stderr, "Error: group name is required\n")
		return rcInvalidArg
	}
	// An omitted <max> clears the cap; otherwise parse it. A negative
	// value is rejected here rather than silently clamped, so a typo
	// surfaces at the CLI instead of becoming a confusing "unlimited".
	maxMembers := 0
	if s := strings.TrimSpace(p.Max); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil {
			fmt.Fprintf(stderr, "Error: invalid <max> %q: expected a non-negative integer\n", p.Max)
			return rcInvalidArg
		}
		if n < 0 {
			fmt.Fprintf(stderr, "Error: <max> must be >= 0 (0 clears the cap)\n")
			return rcInvalidArg
		}
		maxMembers = n
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	var resp struct {
		Group      string `json:"group"`
		MaxMembers int    `json:"max_members"`
	}
	body := map[string]any{"max_members": maxMembers}
	path := "/v1/groups/" + url.PathEscape(p.Group)
	if err := agentwire.DaemonRequest(http.MethodPatch, path, body, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if resp.MaxMembers == 0 {
		fmt.Fprintf(stdout, "%s: member cap cleared (unlimited)\n", resp.Group)
	} else {
		fmt.Fprintf(stdout, "%s: member cap set to %d\n", resp.Group, resp.MaxMembers)
	}
	return rcOK
}

type groupsSetNotificationsParams struct {
	Group    string `pos:"true" help:"Group to configure"`
	Mode     string `pos:"true" help:"on = OS notifications for member agents (the default); off = mute the whole group (a per-agent 'on' override still notifies)"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s'). Capped at 300s. Timeout = deny."`
}

func groupsSetNotificationsCmd() *cobra.Command {
	return boa.CmdT[groupsSetNotificationsParams]{
		Use:   "set-notifications",
		Short: "Mute or unmute OS notifications for a group's agents",
		Long: "Flip the group's OS-notification switch. `off` mutes " +
			"state-transition desktop notifications for every member agent; " +
			"`on` restores the default. A per-agent override (set from the " +
			"dashboard) still wins either way, and the global " +
			"notifications.enabled config toggle sits above both. Gated on " +
			"the `groups.settings.notifications` permission (or the `groups.admin` umbrella; default human-only).",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsSetNotificationsParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Group).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.Mode).SetAlternatives([]string{"on", "off"})
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsSetNotificationsParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsSetNotifications(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsSetNotifications(p *groupsSetNotificationsParams, stdout, stderr io.Writer) int {
	if p.Group == "" {
		fmt.Fprintf(stderr, "Error: group name is required\n")
		return rcInvalidArg
	}
	var enabled bool
	switch strings.ToLower(strings.TrimSpace(p.Mode)) {
	case "on":
		enabled = true
	case "off":
		enabled = false
	default:
		fmt.Fprintf(stderr, "Error: invalid mode %q: expected on or off\n", p.Mode)
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	var resp struct {
		Group         string `json:"group"`
		NotifyEnabled bool   `json:"notify_enabled"`
	}
	body := map[string]any{"notify_enabled": enabled}
	path := "/v1/groups/" + url.PathEscape(p.Group)
	if err := agentwire.DaemonRequest(http.MethodPatch, path, body, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if resp.NotifyEnabled {
		fmt.Fprintf(stdout, "%s: OS notifications on\n", resp.Group)
	} else {
		fmt.Fprintf(stdout, "%s: OS notifications muted\n", resp.Group)
	}
	return rcOK
}

func runGroupsArchiveOrUnarchive(name, verb, askHuman string, stdout, stderr io.Writer) int {
	if name == "" {
		fmt.Fprintf(stderr, "Error: group name is required\n")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(askHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	var resp struct {
		Group  string `json:"group"`
		Action string `json:"action"`
		Note   string `json:"note,omitempty"`
	}
	path := "/v1/groups/" + url.PathEscape(name) + "/" + verb
	if err := agentwire.DaemonRequest(http.MethodPost, path, nil, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintf(stdout, "%s: %s\n", resp.Group, resp.Action)
	if resp.Note != "" {
		fmt.Fprintf(stdout, "  %s\n", resp.Note)
	}
	return rcOK
}
