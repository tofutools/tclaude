package agent

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/common"
)

type inboxTakeBackParams struct {
	Messages []string `pos:"true" help:"Your messages: the numbers that sending printed, or po_… of a direct message"`
	Replace  string   `long:"replace" optional:"true" help:"Put this text in its place instead (for one message)"`
	JSON     bool     `long:"json" help:"Print as JSON"`
}

func inboxTakeBackCmd() *cobra.Command {
	return boa.CmdT[inboxTakeBackParams]{
		Use: "take-back", Short: "Take back or replace a message of yours that hasn't been read yet",
		Long: "Takes back messages that you sent and that haven't been read yet, with their files. With --replace the other agent gets a new " +
			"text instead, sent the way the first one was. `tclaude agent inbox sent` lists the numbers. A direct message in the chat changes too.\n\n" +
			"When it is too late nothing changes: you are told when it was read, with the command for a correction. A message to several agents " +
			"has a number for each of them. One to another machine can't be taken back.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *inboxTakeBackParams, _ *cobra.Command, _ []string) {
			chatExit(runInboxTakeBack(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

// mailChange says what became of a message that its sender wanted to change.
type mailChange struct {
	ID     int64  `json:"id"`
	State  string `json:"state"`
	To     string `json:"to"`
	Name   string `json:"to_name,omitempty"`
	ReadAt string `json:"read_at,omitempty"`
	Told   bool   `json:"told,omitempty"`
}

func (c *mailChange) name() string { return agentwire.ChatLine(cmp.Or(c.Name, c.To)) }

// print is for an edited or deleted direct message.
func (c *mailChange) print(stdout io.Writer) {
	if c == nil {
		return
	}
	switch c.State {
	case "read":
		fmt.Fprintf(stdout, "%s read the old text at %s.\n", c.name(), agentwire.ChatTime(c.ReadAt))
	case "replaced":
		fmt.Fprintf(stdout, "%s hadn't opened the old text and gets the new one.\n", c.name())
	case "taken-back":
		fmt.Fprintf(stdout, "%s hadn't opened it and doesn't get it any more.\n", c.name())
	}
}

func runInboxTakeBack(p *inboxTakeBackParams, stdout, stderr io.Writer) int {
	replace := strings.TrimSpace(p.Replace) != ""
	if len(p.Messages) == 0 {
		fmt.Fprintln(stderr, "Error: which message? `tclaude agent inbox sent` lists them")
		return rcInvalidArg
	}
	if replace && len(p.Messages) > 1 {
		fmt.Fprintln(stderr, "Error: --replace is for one message")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	body := map[string]any{}
	if replace {
		body["body"] = p.Replace
	}
	rc, all := rcOK, []mailChange{}
	for _, ref := range p.Messages {
		ref = strings.TrimPrefix(ref, "#")
		var out mailChange
		err := agentwire.DaemonRequest(http.MethodPost, "/v1/messages/"+url.PathEscape(ref)+"/take-back", body, &out, agentwire.DaemonOpts{})
		if err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			rc = max(rc, MapDaemonErrorToRC(err))
			var de *agentwire.DaemonError
			var late struct {
				Mail *mailChange `json:"mail"`
			}
			if errors.As(err, &de) && json.Unmarshal(de.Raw, &late) == nil && late.Mail != nil {
				all = append(all, *late.Mail)
				fmt.Fprintf(stderr, "%s read it at %s. To correct it: tclaude agent message %s %s\n", late.Mail.name(), agentwire.ChatTime(late.Mail.ReadAt),
					chatArg(late.Mail.To), shellQuote(cmp.Or(p.Replace, "your correction")))
			}
			continue
		}
		all = append(all, out)
		if p.JSON {
			continue
		}
		if out.State == "replaced" {
			fmt.Fprintf(stdout, "Replaced #%d: %s gets the new text.\n", out.ID, out.name())
			continue
		}
		fmt.Fprintf(stdout, "Took back #%d to %s.\n", out.ID, out.name())
		if out.Told {
			fmt.Fprintf(stdout, "A notice had named it already: whoever opens it reads that you took it back.\n")
		}
	}
	if p.JSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(all); err != nil {
			return rcIOFailure
		}
	}
	return rc
}
