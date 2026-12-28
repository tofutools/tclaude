package agent

import (
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/common"
)

type filesLsParams struct {
	Limit int  `long:"limit" short:"n" optional:"true" default:"20" help:"How many to show, the largest first. 0 for all"`
	JSON  bool `long:"json" help:"Print as JSON"`
}

type filesRmParams struct {
	Files []string `pos:"true" help:"The files' ids, as 'files ls' shows them"`
}

// filesCmd is the operator's view of the files on messages and posts.
func filesCmd() *cobra.Command {
	return boa.CmdT[struct{}]{
		Use: "files", Short: "See and remove the stored files of agents' messages and of the chat (operator only)",
		Long: "The files that agents attach to messages and to posts in the chat are kept until the message or the post is deleted, up to a " +
			"limit for each agent and for all together. This shows them, the largest first, and removes some. The message or post stays.",
		ParamEnrich: common.DefaultParamEnricher(),
		SubCmds: []*cobra.Command{
			boa.CmdT[filesLsParams]{
				Use: "ls", Short: "List the stored files, the largest first, and how much of the limit is used",
				ParamEnrich: common.DefaultParamEnricher(),
				RunFunc: func(p *filesLsParams, _ *cobra.Command, _ []string) {
					chatExit(runFilesLs(p, cliStdout, cliStderr))
				},
			}.ToCobra(),
			boa.CmdT[filesRmParams]{
				Use: "rm", Short: "Remove stored files for good; their messages and posts stay",
				ParamEnrich: common.DefaultParamEnricher(),
				RunFunc: func(p *filesRmParams, _ *cobra.Command, _ []string) {
					chatExit(runFilesRm(p, cliStdout, cliStderr))
				},
			}.ToCobra(),
		},
	}.ToCobra()
}

type storedMessageFile struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	SizeBytes int64  `json:"size_bytes"`
	Agent     string `json:"agent,omitempty"`
	AgentName string `json:"agent_name"`
	MessageID int64  `json:"message_id,omitempty"`
	Post      string `json:"post,omitempty"`
	SentAt    string `json:"sent_at"`
	Alike     int    `json:"alike,omitempty"`
}

func runFilesLs(p *filesLsParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var out struct {
		Files            []storedMessageFile `json:"files"`
		AgentsBytes      int64               `json:"agents_bytes"`
		AgentsFiles      int64               `json:"agents_files"`
		MaxBytes         int64               `json:"max_bytes"`
		MaxFiles         int64               `json:"max_files"`
		MaxBytesPerAgent int64               `json:"max_bytes_per_agent"`
		MaxFilesPerAgent int64               `json:"max_files_per_agent"`
	}
	if err := DaemonGet("/v1/message-files", &out); err != nil {
		return chatFail(stderr, err)
	}
	if p.JSON {
		return printJSON(stdout, out)
	}
	fmt.Fprintf(stdout, "Agents' files: %s of %s, %d of %d files. For one agent at most %s and %d files.\n", humanBytes(int(out.AgentsBytes)), humanBytes(int(out.MaxBytes)),
		out.AgentsFiles, out.MaxFiles, humanBytes(int(out.MaxBytesPerAgent)), out.MaxFilesPerAgent)
	shown := out.Files
	if p.Limit > 0 && len(shown) > p.Limit {
		shown = shown[:p.Limit]
	}
	for _, f := range shown {
		where := ""
		if f.MessageID != 0 {
			where = fmt.Sprintf("  message #%d", f.MessageID)
		}
		if f.Post != "" {
			where += "  post " + f.Post
		}
		if f.Alike > 0 {
			where += fmt.Sprintf("  stored once with %d more", f.Alike)
		}
		fmt.Fprintf(stdout, "\n%s  %s  from %s  %s%s\n  %s\n", humanBytes(int(f.SizeBytes)), agentwire.ChatLine(f.Name), agentwire.ChatLine(f.AgentName), agentwire.ChatTime(f.SentAt), where, agentwire.ChatLine(f.ID))
	}
	if rest := len(out.Files) - len(shown); rest > 0 {
		fmt.Fprintf(stdout, "\n%d more: tclaude agent files ls -n 0\n", rest)
	}
	if len(shown) > 0 {
		fmt.Fprintln(stdout, "\nRemove one for good: tclaude agent files rm <id>")
	}
	return rcOK
}

func runFilesRm(p *filesRmParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	for _, id := range p.Files {
		var out struct {
			Name      string `json:"name"`
			SizeBytes int64  `json:"size_bytes"`
			Shared    bool   `json:"shared"`
		}
		if err := agentwire.DaemonRequest(http.MethodDelete, "/v1/message-files?"+url.Values{"file": {id}}.Encode(), nil, &out, agentwire.DaemonOpts{}); err != nil {
			return chatFail(stderr, fmt.Errorf("%s: %w", id, err))
		}
		fmt.Fprintf(stdout, "Removed %s (%s).\n", agentwire.ChatLine(out.Name), humanBytes(int(out.SizeBytes)))
		if out.Shared {
			fmt.Fprintln(stdout, "  The same bytes are on another message, post or notification; the disk has the space back when that file goes too.")
		}
	}
	return rcOK
}
