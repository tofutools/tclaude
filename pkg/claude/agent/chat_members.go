package agent

import (
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/common"
)

type chatMembersParams struct {
	Channel string `pos:"true" help:"The channel"`
	JSON    bool   `long:"json" help:"Print as JSON"`
}

func chatMembersCmd() *cobra.Command {
	return boa.CmdT[chatMembersParams]{
		Use: "members", Short: "List the agents that can read a channel",
		Long:        "Lists the agents that can read a channel. The operator can read every channel, and is listed only as a stored member.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatMembersParams, _ *cobra.Command, _ []string) {
			chatExit(runChatMembers(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runChatMembers(p *chatMembersParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var out struct {
		Channel chatChannel `json:"channel"`
		Members []struct {
			chatNamed
			Invited bool   `json:"invited"`
			AddedBy string `json:"added_by,omitempty"`
		} `json:"members"`
	}
	if err := DaemonGet("/v1/chat/members?"+url.Values{"channel": {p.Channel}}.Encode(), &out); err != nil {
		return chatFail(stderr, err)
	}
	if p.JSON {
		return printJSON(stdout, out)
	}
	fmt.Fprintf(stdout, "%s (%s)\n", out.Channel.title(), out.Channel.state())
	for _, m := range out.Members {
		line := "  " + chatLine(m.Name)
		if m.ID != m.Name {
			line += " (" + m.ID + ")"
		}
		if m.Invited && out.Channel.Kind != "direct" && m.AddedBy != m.ID {
			line += "  invited by " + chatLine(m.AddedBy)
		}
		fmt.Fprintln(stdout, line)
	}
	return rcOK
}

type chatMemberParams struct {
	Channel string `pos:"true" help:"The channel"`
	Agent   string `pos:"true" help:"The agent: its name or id"`
}

type chatRemoveParams struct {
	Channel string `pos:"true" help:"The channel"`
	Agent   string `pos:"true" help:"The agent: its name or id, or 'me' to leave"`
}

func chatInviteCmd() *cobra.Command {
	return boa.CmdT[chatMemberParams]{
		Use: "invite", Short: "Let an agent into a private channel, or a guest into an open one",
		Long: "Any member of a private channel can invite an agent of the group. An agent from outside the group, to a private or an " +
			"open channel, takes the right to manage the channel. You must be allowed to message whom you invite. Whoever is invited can read all that " +
			"was written before.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatMemberParams, _ *cobra.Command, _ []string) {
			chatExit(runChatMember(http.MethodPost, p.Channel, p.Agent, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func chatRemoveCmd() *cobra.Command {
	return boa.CmdT[chatRemoveParams]{
		Use: "remove", Short: "Take an invited agent out of a channel, or leave it ('me')",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatRemoveParams, _ *cobra.Command, _ []string) {
			chatExit(runChatMember(http.MethodDelete, p.Channel, p.Agent, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runChatMember(method, channel, who string, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var out struct {
		Address string    `json:"address"`
		Member  chatNamed `json:"member"`
		Changed bool      `json:"changed"`
	}
	path, body := "/v1/chat/members", any(map[string]any{"channel": channel, "agent": who})
	if method == http.MethodDelete {
		path, body = path+"?"+url.Values{"channel": {channel}, "agent": {who}}.Encode(), nil
	}
	if err := DaemonRequest(method, path, body, &out, DaemonOpts{}); err != nil {
		return chatFail(stderr, err)
	}
	did := map[bool]map[bool]string{
		true:  {true: "is now in", false: "was already in"},
		false: {true: "is no longer in", false: "was not invited to"},
	}[method == http.MethodPost][out.Changed]
	fmt.Fprintf(stdout, "%s %s %s.\n", chatLine(out.Member.Name), did, chatLine(out.Address))
	return rcOK
}
