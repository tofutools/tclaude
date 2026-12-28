package agent

import (
	"cmp"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/common"
)

type chatMembersParams struct {
	Channel string `pos:"true" help:"The channel"`
	JSON    bool   `long:"json" help:"Print as JSON"`
}

func chatMembersCmd() *cobra.Command {
	return boa.CmdT[chatMembersParams]{
		Use: "members", Short: "List the agents that can read a channel",
		Long:        "Lists the agents that can read a channel, who of them owns its group or is an admin of the channel, who is invited and has not answered, what each does, and how many messages it has still to work on: the last two only of agents that `agent ls` shows to you. The operator can read every channel, and is listed only as a stored member.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatMembersParams, _ *cobra.Command, _ []string) {
			chatExit(runChatMembers(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

type chatMemberRow struct {
	chatNamed
	Online  bool   `json:"online"`
	Invited bool   `json:"invited"`
	Steward bool   `json:"steward,omitempty"`
	Guest   bool   `json:"guest,omitempty"`
	AddedBy string `json:"added_by,omitempty"`
	Owner   bool   `json:"owner,omitempty"`
	Admin   bool   `json:"admin,omitempty"`
	State   *struct {
		Status        string `json:"status,omitempty"`
		SubagentCount int    `json:"subagent_count,omitempty"`
		Waiting       int    `json:"waiting"`
		Full          bool   `json:"full,omitempty"`
	} `json:"state,omitempty"`
}

func runChatMembers(p *chatMembersParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var out struct {
		Channel chatChannel     `json:"channel"`
		Members []chatMemberRow `json:"members"`
		// Steward: whoever is the Steward is in it.
		Steward bool `json:"steward"`
		Pending []struct {
			chatNamed
			InvitedBy chatNamed `json:"invited_by"`
			InvitedAt string    `json:"invited_at"`
		} `json:"pending"`
	}
	if err := DaemonGet("/v1/chat/members?"+url.Values{"channel": {p.Channel}, "state": {"1"}}.Encode(), &out); err != nil {
		return chatFail(stderr, err)
	}
	if p.JSON {
		return printJSON(stdout, out)
	}
	fmt.Fprintf(stdout, "%s (%s)\n", out.Channel.title(), out.Channel.state())
	if out.Steward && !slices.ContainsFunc(out.Members, func(m chatMemberRow) bool { return m.Steward }) {
		fmt.Fprintln(stdout, "  the Steward: nobody now")
	}
	names := map[string]string{}
	for _, m := range out.Members {
		names[m.ID] = m.Name
	}
	for _, m := range out.Members {
		line := "  " + agentwire.ChatLine(m.Name)
		if m.ID != m.Name {
			line += " (" + m.ID + ")"
		}
		if m.Steward {
			line += "  as the Steward"
		}
		if m.Owner {
			line += "  owner"
		}
		if m.Admin {
			line += "  admin"
		}
		switch {
		case m.ID == "operator":
		case m.State != nil && m.State.Status == "away":
			line += "  on another machine"
		case !m.Online:
			line += "  offline"
		case m.State == nil || m.State.Status == "":
			line += "  online"
		default:
			line += "  " + strings.ReplaceAll(agentwire.ChatLine(m.State.Status), "_", " ")
			if n := m.State.SubagentCount; n > 0 {
				line += fmt.Sprintf(" (+%d subagents)", n)
			}
		}
		if m.State != nil && m.State.Waiting > 0 {
			line += fmt.Sprintf("  %d waiting for it", m.State.Waiting)
			if m.State.Full {
				line += ", takes no more"
			}
		}
		if m.Invited && out.Channel.Kind != "direct" && m.AddedBy != m.ID {
			line += "  added by " + agentwire.ChatLine(cmp.Or(names[m.AddedBy], m.AddedBy))
		}
		fmt.Fprintln(stdout, line)
	}
	for _, i := range out.Pending {
		fmt.Fprintf(stdout, "  %s (%s)  invited by %s at %s, has not answered\n", agentwire.ChatLine(i.Name), i.ID, agentwire.ChatLine(i.InvitedBy.Name), agentwire.ChatTime(i.InvitedAt))
	}
	return rcOK
}

type chatMemberParams struct {
	Channel string `pos:"true" help:"The channel"`
	Agent   string `pos:"true" help:"The agent: its name or id"`
}

type chatAddParams struct {
	Channel string `pos:"true" help:"The channel"`
	Agent   string `pos:"true" help:"The agent: its name or id"`
	Post    string `long:"post" optional:"true" help:"The post that named the agent (po_…): once it is in, the agent is told of it"`
}

type chatRemoveParams struct {
	Channel string `pos:"true" help:"The channel"`
	Agent   string `pos:"true" help:"The agent: its name or id, or 'me' to leave"`
}

type chatInviteParams struct {
	Channel string `pos:"true" help:"The channel"`
	Agent   string `pos:"true" help:"The agent: its name or id"`
	Cancel  bool   `long:"cancel" help:"Take the invitation back"`
	Post    string `long:"post" optional:"true" help:"The post that named the agent (po_…): when it joins, the agent is told of it"`
}

func chatAddCmd() *cobra.Command {
	return boa.CmdT[chatAddParams]{
		Use: "add", Short: "Let an agent into a private channel, or a guest into an open one, at once",
		Long: "The agent is in the channel at once, can read all that was written before, and gets a message that says so. To ask " +
			"it first, use 'channels invite'. Both take being an admin of the channel, or chat.channels.manage; for an agent from " +
			"outside the group also the right to message it. Anybody in a private channel can add the operator, who then has it in their list.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatAddParams, _ *cobra.Command, _ []string) {
			chatExit(runChatMember(http.MethodPost, p.Channel, p.Agent, p.Post, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func chatInviteCmd() *cobra.Command {
	return boa.CmdT[chatInviteParams]{
		Use: "invite", Short: "Ask an agent into a channel; it is in once it joins",
		Long: "The agent gets a message with the channel's name, what it is for and who asks, and joins or declines. Until then it can " +
			"read nothing there, and 'channels members' shows it as invited. --cancel takes the invitation back. An invitation " +
			"holds only while the channel is open and whoever sent it may still invite. 'channels add' lets an agent in at once.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatInviteParams, _ *cobra.Command, _ []string) {
			chatExit(runChatInvite(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runChatInvite(p *chatInviteParams, stdout, stderr io.Writer) int {
	var out struct {
		Address string    `json:"address"`
		Agent   chatNamed `json:"agent"`
		Changed bool      `json:"changed"`
	}
	method := http.MethodPost
	if p.Cancel {
		method = http.MethodDelete
	}
	if rc := chatMemberCall(method, "/v1/chat/invitations", p.Channel, p.Agent, p.Post, &out, stderr); rc != rcOK {
		return rc
	}
	did := map[bool]map[bool]string{
		false: {true: "is invited to", false: "is in or invited already:"},
		true:  {true: "is no longer invited to", false: "was not invited to"},
	}[p.Cancel][out.Changed]
	fmt.Fprintf(stdout, "%s %s %s.\n", agentwire.ChatLine(out.Agent.Name), did, agentwire.ChatLine(out.Address))
	return rcOK
}

// chatMemberCall asks the daemon for a change about one agent in a channel. post is the one
// that named it, "" for none.
func chatMemberCall(method, path, channel, who, post string, out any, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	in := map[string]any{"channel": channel, "agent": who}
	if post != "" {
		in["post"] = post
	}
	body := any(in)
	if method == http.MethodDelete {
		path, body = path+"?"+url.Values{"channel": {channel}, "agent": {who}}.Encode(), nil
	}
	if err := agentwire.DaemonRequest(method, path, body, out, agentwire.DaemonOpts{}); err != nil {
		return chatFail(stderr, err)
	}
	return rcOK
}

func chatAdminsCmd() *cobra.Command {
	verb := func(use, short, method string) *cobra.Command {
		return boa.CmdT[chatMemberParams]{
			Use: use, Short: short,
			ParamEnrich: common.DefaultParamEnricher(),
			RunFunc: func(p *chatMemberParams, _ *cobra.Command, _ []string) {
				chatExit(runChatAdmin(method, p, cliStdout, cliStderr))
			},
		}.ToCobra()
	}
	return boa.CmdT[struct{}]{
		Use: "admins", Short: "Make an agent an admin of a channel, or no longer one",
		Long: "An admin can rename, describe, archive and reopen the channel, add, invite and take out agents, and make others admins. " +
			"Whoever makes a channel is its first one, and there can be several. Only an agent in the channel can be one. " +
			"'channels members' shows who is.",
		ParamEnrich: common.DefaultParamEnricher(),
		SubCmds: []*cobra.Command{verb("add", "Make an agent in the channel an admin of it", http.MethodPost),
			verb("remove", "Make an agent no longer an admin ('me' for yourself)", http.MethodDelete)},
	}.ToCobra()
}

func runChatAdmin(method string, p *chatMemberParams, stdout, stderr io.Writer) int {
	var out chatMemberChange
	if rc := chatMemberCall(method, "/v1/chat/admins", p.Channel, p.Agent, "", &out, stderr); rc != rcOK {
		return rc
	}
	did := map[bool]map[bool]string{
		true:  {true: "is now an admin of", false: "was already an admin of"},
		false: {true: "is no longer an admin of", false: "was no admin of"},
	}[method == http.MethodPost][out.Changed]
	out.print(stdout, did)
	return rcOK
}

// chatMemberChange is the daemon's answer to a change of who is in a channel or its admin.
type chatMemberChange struct {
	Address string    `json:"address"`
	Member  chatNamed `json:"member"`
	Changed bool      `json:"changed"`
	Admins  *int      `json:"admins"`
}

func (m chatMemberChange) print(stdout io.Writer, did string) {
	fmt.Fprintf(stdout, "%s %s %s.\n", agentwire.ChatLine(m.Member.Name), did, agentwire.ChatLine(m.Address))
	if m.Changed && m.Admins != nil && *m.Admins == 0 {
		fmt.Fprintln(stdout, "The channel has no admins now. The operator can make one, and in an open channel the owners of its group.")
	}
}

func chatInvitationsCmd() *cobra.Command {
	return boa.CmdT[chatInvitationsParams]{
		Use: "invitations", Short: "List the channels that you are invited to",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatInvitationsParams, _ *cobra.Command, _ []string) {
			chatExit(runChatInvitations(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

type chatInvitationsParams struct {
	JSON bool `long:"json" help:"Print as JSON"`
}

func runChatInvitations(p *chatInvitationsParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var out struct {
		Invitations []struct {
			ChannelID string    `json:"channel_id"`
			Name      string    `json:"name"`
			Group     string    `json:"group"`
			Descr     string    `json:"description,omitempty"`
			Private   bool      `json:"private"`
			InvitedBy chatNamed `json:"invited_by"`
			InvitedAt string    `json:"invited_at"`
		} `json:"invitations"`
	}
	if err := DaemonGet("/v1/chat/invitations", &out); err != nil {
		return chatFail(stderr, err)
	}
	if p.JSON {
		return printJSON(stdout, out)
	}
	if len(out.Invitations) == 0 {
		fmt.Fprintln(stdout, "No invitations.")
	}
	for _, i := range out.Invitations {
		fmt.Fprintf(stdout, "%s  %s/%s  by %s at %s", i.ChannelID, agentwire.ChatLine(i.Group), agentwire.ChatLine(i.Name), agentwire.ChatLine(i.InvitedBy.Name), agentwire.ChatTime(i.InvitedAt))
		if i.Descr != "" {
			fmt.Fprintf(stdout, "  %s", agentwire.ChatLine(i.Descr))
		}
		fmt.Fprintf(stdout, "\n  tclaude agent chat channels join %s   (or decline)\n", i.ChannelID)
	}
	return rcOK
}

type chatAnswerParams struct {
	Channel string `pos:"true" help:"The channel: its id, ch:group/name or ch:name"`
}

func chatAnswerCmd(use, short string, join bool) *cobra.Command {
	return boa.CmdT[chatAnswerParams]{
		Use: use, Short: short,
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatAnswerParams, _ *cobra.Command, _ []string) {
			chatExit(runChatAnswer(p.Channel, join, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runChatAnswer(channel string, join bool, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var out struct {
		Address string `json:"address"`
	}
	if err := agentwire.DaemonRequest(http.MethodPost, "/v1/chat/invitations/answer", map[string]any{"channel": channel, "join": join}, &out, agentwire.DaemonOpts{}); err != nil {
		return chatFail(stderr, err)
	}
	if join {
		fmt.Fprintf(stdout, "You are in %s now. Read it with: tclaude agent chat history %s\n", agentwire.ChatLine(out.Address), chatArg(out.Address))
	} else {
		fmt.Fprintf(stdout, "Declined the invitation to %s.\n", agentwire.ChatLine(out.Address))
	}
	return rcOK
}

func chatRemoveCmd() *cobra.Command {
	return boa.CmdT[chatRemoveParams]{
		Use: "remove", Short: "Take an agent out of a channel that it was added to, or leave it ('me')",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatRemoveParams, _ *cobra.Command, _ []string) {
			chatExit(runChatMember(http.MethodDelete, p.Channel, p.Agent, "", cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runChatMember(method, channel, who, post string, stdout, stderr io.Writer) int {
	var out chatMemberChange
	if rc := chatMemberCall(method, "/v1/chat/members", channel, who, post, &out, stderr); rc != rcOK {
		return rc
	}
	did := map[bool]map[bool]string{
		true:  {true: "is now in", false: "was already in"},
		false: {true: "is no longer in", false: "was not added to"},
	}[method == http.MethodPost][out.Changed]
	out.print(stdout, did)
	return rcOK
}
