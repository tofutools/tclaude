package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/table"
	"github.com/tofutools/tclaude/pkg/common"
)

// linkEntry mirrors the daemon's linkJSON payload.
type linkEntry struct {
	Peer        string `json:"peer,omitempty"`
	Direction   string `json:"direction,omitempty"`
	LocalState  string `json:"local_state,omitempty"`
	RemoteState string `json:"remote_state,omitempty"`
	ID          any    `json:"id"`
	From        string `json:"from"`
	To          string `json:"to"`
	Mode        string `json:"mode"`
	CreatedAt   string `json:"created_at"`
	// MemberVisibility is a cross-node link's half of member visibility on
	// this node; absent for a local link.
	MemberVisibility *bool `json:"member_visibility,omitempty"`
	// Messaging is a cross-node link's half of messaging on this node;
	// absent for a local link.
	Messaging *bool `json:"messaging,omitempty"`
	// ByAgent is the stable agent_id of the creator (the actor); ByConv is the
	// conv-id snapshot. Surfaced on `--json`; "" for a human/un-enrolled creator.
	ByAgent string `json:"by_agent,omitempty"`
	ByConv  string `json:"by_conv,omitempty"`
	// Channels: a local link also opens the open chat channels of To; absent while the
	// chat is off.
	Channels *bool `json:"channels,omitempty"`
	// Rests: why a cross-node link carries nothing now though it is active.
	Rests string `json:"rests,omitempty"`
}

// --- groups link (parent) ---

func groupsLinkCmd() *cobra.Command {
	return boa.CmdT[struct{}]{
		Use:   "link",
		Short: "Manage inter-group communication links (directed edges between groups)",
		Long: "An inter-group link enables `tclaude agent message` from one " +
			"group's members (or owners) to another group's members, without " +
			"requiring co-membership or owner bridging. Links are directional. " +
			"Making or changing a link needs the permission `groups.link.add`, which owning a " +
			"group does not give; without it, --ask-human asks the operator for the one link. " +
			"Removing one needs `groups.link.remove`, which an owner of the FROM group has. " +
			"Read subcommands are open.",
		ParamEnrich: common.DefaultParamEnricher(),
		SubCmds: []*cobra.Command{
			groupsLinkLsCmd(),
			groupsLinkAddCmd(),
			groupsLinkSetModeCmd(),
			groupsLinkSetCmd(),
			groupsLinkRmCmd(),
		},
	}.ToCobra()
}

// --- groups links (overview across all groups) ---

type groupsLinksAllParams struct {
	JSON bool `long:"json" help:"Output JSON"`
}

func groupsLinksAllCmd() *cobra.Command {
	return boa.CmdT[groupsLinksAllParams]{
		Use:         "links",
		Short:       "List every inter-group link across all groups",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *groupsLinksAllParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsLinksAll(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsLinksAll(p *groupsLinksAllParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var links []linkEntry
	if err := DaemonGet("/v1/links", &links); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	return renderLinks(links, p.JSON, stdout)
}

// --- groups link ls ---

type groupsLinkLsParams struct {
	Group string `pos:"true" help:"Group name (or numeric id)"`
	Dir   string `long:"dir" optional:"true" help:"out | in | both (default both)"`
	JSON  bool   `long:"json" help:"Output JSON"`
}

func groupsLinkLsCmd() *cobra.Command {
	return boa.CmdT[groupsLinkLsParams]{
		Use:         "ls",
		Short:       "List inter-group links touching the given group",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *groupsLinkLsParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsLinkLs(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsLinkLs(p *groupsLinkLsParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	dir := strings.TrimSpace(p.Dir)
	if dir == "" {
		dir = "both"
	}
	switch dir {
	case "out", "in", "both":
	default:
		fmt.Fprintf(stderr, "Error: --dir must be one of: out, in, both\n")
		return rcInvalidArg
	}
	path := "/v1/groups/" + url.PathEscape(p.Group) + "/links?dir=" + dir
	var links []linkEntry
	if err := DaemonGet(path, &links); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	return renderLinks(links, p.JSON, stdout)
}

func renderLinks(links []linkEntry, asJSON bool, stdout io.Writer) int {
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(links); err != nil {
			return rcIOFailure
		}
		return rcOK
	}
	if len(links) == 0 {
		fmt.Fprintln(stdout, "(no links)")
		return rcOK
	}
	// A cross-node link also says whether its members see each other's
	// member lists; the column shows only when one is listed.
	remote, chat := false, false
	for _, l := range links {
		remote = remote || l.MemberVisibility != nil
		chat = chat || l.Channels != nil
	}
	cols := []table.Column{
		{Header: "ID", Width: 6, Align: table.AlignRight},
		{Header: "FROM", MinWidth: 8, Weight: 0.8, Truncate: true},
		{Header: "TO", MinWidth: 8, Weight: 0.8, Truncate: true},
		{Header: "MODE", Width: 18},
	}
	if remote {
		cols = append(cols, table.Column{Header: "MEMBERS", Width: 8}, table.Column{Header: "MESSAGING", Width: 9})
	}
	if chat {
		cols = append(cols, table.Column{Header: "CHANNELS", Width: 8})
	}
	tbl := table.New(append(cols, table.Column{Header: "CREATED", Width: 20})...)
	tbl.SetTerminalWidth(table.GetTerminalWidth())
	for _, l := range links {
		cells := []string{fmt.Sprint(l.ID), l.From, l.To, l.Mode}
		if remote {
			cells = append(cells, linkMembersCell(l.MemberVisibility), linkMessagingCell(l.Messaging))
		}
		if chat {
			cells = append(cells, linkMessagingCell(l.Channels))
		}
		tbl.AddRow(table.Row{Cells: append(cells, l.CreatedAt)})
	}
	fmt.Fprintln(stdout, tbl.Render())
	for _, l := range links {
		if l.Rests != "" {
			fmt.Fprintf(stdout, "%v rests, it carries nothing: %s\n", l.ID, l.Rests)
		}
	}
	return rcOK
}

// --- groups link add ---

type groupsLinkAddParams struct {
	Peer   string `long:"peer" short:"p" optional:"true" help:"Trusted remote node; TO is its shared group name or opaque ID (operator only)"`
	From   string `pos:"true" help:"Source group (members of this group can message into 'to')"`
	To     string `pos:"true" help:"Destination group"`
	Mode   string `long:"mode" optional:"true" help:"members->members (default) | owners->members"`
	Bidir  bool   `long:"bidir" default:"true" help:"Also create the reverse link (TO → FROM), the default; --bidir=false or --one-way for one direction only"`
	OneWay bool   `long:"one-way" help:"Create only FROM → TO, without the reverse link (same as --bidir=false)"`
	// MemberVisibility applies to a cross-node link (--peer) only.
	Messaging        bool   `long:"messaging" default:"true" help:"With --peer: members can message each other over the link (who may send is still the mode), the default. --messaging=false turns this node's half off; explicit grants such as message.direct still apply"`
	MemberVisibility bool   `long:"member-visibility" default:"true" help:"With --peer: the linked groups' members can see each other's member lists and runtime status (names, roles, agent ids, state; read-only, as agents.status.read for the linked group), the default. --member-visibility=false turns this node's half off"`
	AskHuman         string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout."`
	JSON             bool   `long:"json" help:"Output JSON"`
}

func groupsLinkAddCmd() *cobra.Command {
	return boa.CmdT[groupsLinkAddParams]{
		Use:         "add",
		Short:       "Add an inter-group communication link",
		Long:        "Members of FROM may message members of TO (subject to mode). The reverse link (TO → FROM, same mode) is created too unless --one-way (or --bidir=false) is passed. An agent needs `groups.link.add` for FROM, also as its owner, or --ask-human.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsLinkAddParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsLinkAddParams, cmd *cobra.Command, _ []string) {
			if p.OneWay && p.Bidir && cmd.Flags().Changed("bidir") {
				fmt.Fprintln(cliStderr, "Error: --one-way and --bidir contradict each other; pass one")
				os.Exit(rcInvalidArg)
			}
			os.Exit(runGroupsLinkAdd(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

// wantsReverse says whether link add also creates TO → FROM. Two-way is the
// default (the operator wants it nearly every time); --one-way or
// --bidir=false opts out. The daemon API itself stays explicit: it only adds
// the reverse edge when the request carries "bidir": true.
func (p *groupsLinkAddParams) wantsReverse() bool { return p.Bidir && !p.OneWay }

func runGroupsLinkAdd(p *groupsLinkAddParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	body := map[string]any{"to": p.To}
	if p.Peer != "" {
		var targets struct {
			Peers []struct {
				Peer        string `json:"peer"`
				Label       string `json:"label"`
				LinkCapable bool   `json:"link_capable"`
				Groups      []struct {
					ID   string `json:"id"`
					Name string `json:"name"`
				} `json:"groups"`
			} `json:"peers"`
		}
		if err := DaemonGet("/v1/federation/link-targets", &targets); err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return MapDaemonErrorToRC(err)
		}
		found := false
		for _, peer := range targets.Peers {
			if peer.Peer != p.Peer && peer.Label != p.Peer {
				continue
			}
			if !peer.LinkCapable {
				continue
			}
			for _, g := range peer.Groups {
				if g.ID == p.To || g.Name == p.To {
					body = map[string]any{"to_peer": peer.Peer, "to_group_id": g.ID}
					found = true
				}
			}
		}
		if !found {
			fmt.Fprintln(stderr, "Error: no link-capable peer shared that group; use federation proposals targets")
			return rcInvalidArg
		}
	}

	if mode := strings.TrimSpace(p.Mode); mode != "" {
		body["mode"] = mode
	}
	if p.wantsReverse() {
		body["bidir"] = true
	}
	if p.Peer != "" && !p.MemberVisibility {
		body["member_visibility"] = false
	}
	if p.Peer != "" && !p.Messaging {
		body["messaging"] = false
	}
	var resp map[string]any
	dur, err := ParseAskHuman(p.AskHuman)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	opts := agentwire.DaemonOpts{AskHuman: dur}
	path := "/v1/groups/" + url.PathEscape(p.From) + "/links"
	if err := agentwire.DaemonRequest("POST", path, body, &resp, opts); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if p.JSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(resp); err != nil {
			return rcIOFailure
		}
		return rcOK
	}
	if edges, ok := resp["edges"]; ok {
		fmt.Fprintf(stdout, "cross-node link proposal: %v\n", edges)
		printLinkChannelsNote(stdout, resp)
		return rcOK
	}
	fmt.Fprintf(stdout, "linked %v → %v (link id %v)\n", resp["from"], resp["to"], resp["id"])
	printLinkChannelsNote(stdout, resp)
	if rev, ok := resp["reverse_id"]; ok {
		fmt.Fprintf(stdout, "  + reverse link: %v\n", rev)
	}
	// Partial-failure: forward succeeded, reverse failed (and wasn't
	// a benign already-exists). Surface a non-zero rc so automation
	// can distinguish this from a clean success.
	if revErr, ok := resp["reverse_error"]; ok {
		fmt.Fprintf(stderr, "  (reverse link failed: %v)\n", revErr)
		if !p.OneWay {
			fmt.Fprintln(stderr, "  (pass --one-way to create only the forward link)")
		}
		return rcIOFailure
	}
	return rcOK
}

func printLinkChannelsNote(stdout io.Writer, resp map[string]any) {
	if note, ok := resp["channels_note"].(string); ok {
		fmt.Fprintf(stdout, "  %s\n", note)
	}
}

// --- groups link set-mode ---

type groupsLinkSetModeParams struct {
	Group    string `pos:"true" help:"Group the link is scoped to (FROM or TO side)"`
	ID       string `pos:"true" help:"Link id (numeric, from 'groups link ls')"`
	Mode     string `pos:"true" help:"New mode: members->members | owners->members"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout."`
}

func groupsLinkSetModeCmd() *cobra.Command {
	return boa.CmdT[groupsLinkSetModeParams]{
		Use:         "set-mode",
		Short:       "Change the mode of an existing link",
		Long:        "Only the link's mode is mutable; from/to are immutable (re-pointing an edge is delete + re-add). An agent needs `groups.link.add`, also as an owner, or --ask-human.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsLinkSetModeParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsLinkSetModeParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsLinkSetMode(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsLinkSetMode(p *groupsLinkSetModeParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	id, err := strconv.ParseInt(strings.TrimSpace(p.ID), 10, 64)
	if err != nil {
		fmt.Fprintf(stderr, "Error: link id must be numeric, got %q\n", p.ID)
		return rcInvalidArg
	}
	dur, err := ParseAskHuman(p.AskHuman)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	opts := agentwire.DaemonOpts{AskHuman: dur}
	path := "/v1/groups/" + url.PathEscape(p.Group) + "/links/" + strconv.FormatInt(id, 10)
	body := map[string]any{"mode": p.Mode}
	var resp map[string]any
	if err := agentwire.DaemonRequest("PATCH", path, body, &resp, opts); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if changed, _ := resp["changed"].(bool); changed {
		fmt.Fprintf(stdout, "link %d mode set to %s\n", id, p.Mode)
		printLinkChannelsNote(stdout, resp)
	} else {
		fmt.Fprintf(stdout, "link %d already has mode %s; no change\n", id, p.Mode)
	}
	return rcOK
}

// --- groups link set ---

type groupsLinkSetParams struct {
	Group            string `pos:"true" help:"Group the link is in"`
	ID               string `pos:"true" help:"Link id, from 'groups link ls'"`
	Channels         string `long:"channels" optional:"true" help:"on: the link also opens the open chat channels of the group it leads to; off: it carries messages only. Of one with another machine, this side of it"`
	MemberVisibility string `long:"member-visibility" optional:"true" help:"Of a cross-node link (xlink_…). on: the linked groups' members can see each other's member lists; off: this node's half is turned off"`
	Messaging        string `long:"messaging" optional:"true" help:"Of a cross-node link. on: members can message each other over the link (the mode says who may send); off: this node's half is turned off"`
	AskHuman         string `long:"ask-human" optional:"true" help:"With --channels: on permission denial, ask the human via popup with this timeout."`
}

func groupsLinkSetCmd() *cobra.Command {
	return boa.CmdT[groupsLinkSetParams]{
		Use:   "set",
		Short: "Turn a link's chat channels, or a cross-node link's member visibility or messaging, on or off",
		Long: "--channels on has a link on this machine also open the open chat channels of the " +
			"group it leads to, for the agents that may message its members; off leaves messages " +
			"only. On takes `groups.link.add` for that group; off, an owner of either group can.\n\nA cross-node link lets its members message each other and see each " +
			"other's member lists (read-only: names, roles, agent ids and runtime " +
			"status, as agents.status.read for that group). Each node holds its own " +
			"half of each: on an outbound link, this node's members send and see; " +
			"on an inbound one, this node accepts their mail and shares its group's " +
			"members. These two are for the operator only.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsLinkSetParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsLinkSetParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsLinkSet(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func parseOnOff(name, v string) (*bool, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "":
		return nil, nil
	case "on", "true", "yes":
		t := true
		return &t, nil
	case "off", "false", "no":
		f := false
		return &f, nil
	}
	return nil, fmt.Errorf("--%s must be on or off, got %q", name, v)
}

func runGroupsLinkSet(p *groupsLinkSetParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	channels, err := parseOnOff("channels", p.Channels)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	if channels != nil {
		return runGroupsLinkSetChannels(p, *channels, stdout, stderr)
	}
	visible, err := parseOnOff("member-visibility", p.MemberVisibility)
	if err == nil {
		var messaging *bool
		if messaging, err = parseOnOff("messaging", p.Messaging); err == nil {
			id := strings.TrimSpace(p.ID)
			switch {
			case visible == nil && messaging == nil:
				err = fmt.Errorf("pass --channels, or for a cross-node link --member-visibility and/or --messaging (on or off)")
			case !strings.HasPrefix(id, "xlink_"):
				err = fmt.Errorf("these settings belong to cross-node links (xlink_…); a local link has neither")
			default:
				body := map[string]any{}
				if visible != nil {
					body["member_visibility"] = *visible
				}
				if messaging != nil {
					body["messaging"] = *messaging
				}
				var resp struct {
					MemberVisibility *bool `json:"member_visibility"`
					Messaging        *bool `json:"messaging"`
				}
				path := "/v1/groups/" + url.PathEscape(p.Group) + "/links/" + url.PathEscape(id)
				if derr := agentwire.DaemonRequest("PATCH", path, body, &resp, agentwire.DaemonOpts{}); derr != nil {
					fmt.Fprintf(stderr, "Error: %v\n", derr)
					return MapDaemonErrorToRC(derr)
				}
				fmt.Fprintf(stdout, "link %s: members %s, messaging %s\n", id, linkMembersCell(resp.MemberVisibility), linkMessagingCell(resp.Messaging))
				return rcOK
			}
		}
	}
	fmt.Fprintf(stderr, "Error: %v\n", err)
	return rcInvalidArg
}

func runGroupsLinkSetChannels(p *groupsLinkSetParams, on bool, stdout, stderr io.Writer) int {
	id := strings.TrimSpace(p.ID)
	_, err := strconv.ParseInt(id, 10, 64)
	if err != nil && !strings.HasPrefix(id, "xlink_") || p.MemberVisibility != "" || p.Messaging != "" {
		fmt.Fprintln(stderr, "Error: --channels takes the id of one link, from 'groups link ls', and stands alone")
		return rcInvalidArg
	}
	dur, err := ParseAskHuman(p.AskHuman)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	path := "/v1/groups/" + url.PathEscape(p.Group) + "/links/" + url.PathEscape(id)
	if err := agentwire.DaemonRequest("PATCH", path, map[string]any{"channels": on}, nil, agentwire.DaemonOpts{AskHuman: dur}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if on {
		fmt.Fprintf(stdout, "link %s also opens the open chat channels\n", id)
	} else {
		fmt.Fprintf(stdout, "link %s carries messages only\n", id)
	}
	return rcOK
}

func linkMessagingCell(v *bool) string {
	switch {
	case v == nil:
		return "-"
	case *v:
		return "on"
	default:
		return "off"
	}
}

func linkMembersCell(v *bool) string {
	switch {
	case v == nil:
		return "-"
	case *v:
		return "visible"
	default:
		return "hidden"
	}
}

// --- groups link rm ---

type groupsLinkRmParams struct {
	Group    string `pos:"true" help:"Group the link is scoped to (FROM or TO side)"`
	ID       string `pos:"true" help:"Link id (numeric, from 'groups link ls')"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout."`
}

func groupsLinkRmCmd() *cobra.Command {
	return boa.CmdT[groupsLinkRmParams]{
		Use:         "rm",
		Short:       "Remove an inter-group communication link",
		Long:        "Pass the group the link is scoped under (either endpoint) and the link's numeric id. Requires `groups.link.remove` for agents not owning the FROM group.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsLinkRmParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *groupsLinkRmParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsLinkRm(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsLinkRm(p *groupsLinkRmParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	idString := strings.TrimSpace(p.ID)
	_, err := strconv.ParseInt(idString, 10, 64)
	if err != nil && !strings.HasPrefix(idString, "xlink_") {
		fmt.Fprintf(stderr, "Error: link id must be numeric or xlink_…, got %q\n", p.ID)
		return rcInvalidArg
	}
	dur, err := ParseAskHuman(p.AskHuman)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	opts := agentwire.DaemonOpts{AskHuman: dur}
	path := "/v1/groups/" + url.PathEscape(p.Group) + "/links/" + url.PathEscape(idString)
	if err := agentwire.DaemonRequest("DELETE", path, nil, nil, opts); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintf(stdout, "removed link %s\n", idString)
	return rcOK
}

// --- groups why-can-i-message ---

type whyCanMessageParams struct {
	Target string `pos:"true" help:"Target conv-id or display title"`
	From   string `long:"from" optional:"true" help:"Override the sender; defaults to caller's conv-id"`
	JSON   bool   `long:"json" help:"Output JSON"`
}

func groupsWhyCanMessageCmd() *cobra.Command {
	return boa.CmdT[whyCanMessageParams]{
		Use:         "why-can-i-message",
		Short:       "Explain which group / link authorises (or fails to authorise) a send to this target",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *whyCanMessageParams, _ *cobra.Command, _ []string) {
			os.Exit(runWhyCanMessage(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

type canMessageResp struct {
	Allowed  bool   `json:"allowed"`
	Reason   string `json:"reason,omitempty"`
	ViaGroup string `json:"via_group,omitempty"`
	LinkID   any    `json:"link_id,omitempty"`
	Message  string `json:"message,omitempty"`
}

func runWhyCanMessage(p *whyCanMessageParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	q := url.Values{}
	q.Set("to", p.Target)
	if from := strings.TrimSpace(p.From); from != "" {
		q.Set("from", from)
	}
	var resp canMessageResp
	if err := DaemonGet("/v1/can-message?"+q.Encode(), &resp); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if p.JSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(resp); err != nil {
			return rcIOFailure
		}
		return rcOK
	}
	if !resp.Allowed {
		fmt.Fprintln(stdout, "allowed: no")
		if resp.Message != "" {
			fmt.Fprintf(stdout, "reason:  %s\n", resp.Message)
		}
		return rcOK
	}
	fmt.Fprintln(stdout, "allowed: yes")
	fmt.Fprintf(stdout, "reason:  %s\n", resp.Reason)
	fmt.Fprintf(stdout, "via:     %s\n", resp.ViaGroup)
	if resp.LinkID != nil && fmt.Sprint(resp.LinkID) != "0" {
		fmt.Fprintf(stdout, "link:    #%v\n", resp.LinkID)
	}
	return rcOK
}
