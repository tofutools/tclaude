package agent

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/common"
)

type chatMuteParams struct {
	What  string `pos:"true" help:"A channel (ch:…), a direct message (dm:…), any post of a thread (po_…), a group's name, or @machine for all of a linked one"`
	For   string `long:"for" optional:"true" help:"For how long: 30m, 4h, 2d or 1w"`
	Until string `long:"until" optional:"true" help:"Until when: 08:00 (the next time it is that), tomorrow (08:00), 2026-12-27, or 2026-12-27T09:00"`
}

func chatMuteCmd() *cobra.Command {
	return boa.CmdT[chatMuteParams]{
		Use: "mute", Short: "For the operator: hear nothing of a channel, a thread or a group, for good or for a time",
		Long: "For the operator, not for agents. In what is muted new posts give no number and no push. For good, a post that names or asks the operator " +
			"still gives the number, but no push. With --for or --until not even that: a thread is left out of 'chat threads' and 'chat waiting' " +
			"until then, and at the end one message says what came meanwhile (in 'chat waiting', and as one push). A group takes its subgroups along, and channels that are made later. Without " +
			"--for and --until it holds until 'chat unmute'. Muting again changes the time. Agents have 'chat unfollow'.\n\n" +
			"What is on a linked machine is muted as it is written, ch:web/plans@laptop or po_…@laptop, and @laptop is all of it. " +
			"There a post that names the operator gives no number either, only one that asks.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatMuteParams, _ *cobra.Command, _ []string) {
			chatExit(runChatMute(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

type chatUnmuteParams struct {
	What string `pos:"true" help:"What was muted, as in 'chat muted'"`
}

func chatUnmuteCmd() *cobra.Command {
	return boa.CmdT[chatUnmuteParams]{
		Use: "unmute", Short: "For the operator: hear of a channel, a thread or a group again",
		Long:        "What came while it was muted is new then.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatUnmuteParams, _ *cobra.Command, _ []string) {
			chatExit(runChatUnmute(p.What, cliStdout, cliStderr))
		},
	}.ToCobra()
}

type chatMutedParams struct {
	JSON bool `long:"json" help:"Output as JSON"`
}

func chatMutedCmd() *cobra.Command {
	return boa.CmdT[chatMutedParams]{
		Use: "muted", Short: "For the operator: what is muted, and until when",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatMutedParams, _ *cobra.Command, _ []string) {
			chatExit(runChatMuted(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

// chatMuteTarget is the kind of what is muted, by how it is written.
func chatMuteTarget(what string) string {
	if strings.HasPrefix(what, "po_") {
		return "thread"
	} else if isChatTarget(what) {
		return "channel"
	} else if strings.HasPrefix(what, "@") {
		return "machine"
	}
	return "group"
}

// parseUntil reads a time to come. One without a day is the next that comes.
func parseUntil(s string, now time.Time) (time.Time, error) {
	if s == "tomorrow" {
		return time.Date(now.Year(), now.Month(), now.Day()+1, 8, 0, 0, 0, now.Location()), nil
	}
	if t, err := time.Parse("15:04", s); err == nil {
		at := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
		if !at.After(now) {
			at = time.Date(now.Year(), now.Month(), now.Day()+1, t.Hour(), t.Minute(), 0, 0, now.Location())
		}
		return at, nil
	}
	if at, err := parseWhen(s, now); err == nil && at.After(now) {
		return at, nil
	}
	return time.Time{}, fmt.Errorf("%q is no time to come: write 08:00, tomorrow, a day (2026-12-27) or a day and time (2026-12-27T09:00), or use --for 4h", s)
}

func chatMutedUntil(until string) string {
	if until == "" {
		return "until you unmute it"
	}
	return "until " + agentwire.ChatTime(until)
}

func runChatMute(p *chatMuteParams, stdout, stderr io.Writer) int {
	body := map[string]any{chatMuteTarget(p.What): p.What, "for": p.For}
	if p.Until != "" {
		at, err := parseUntil(p.Until, time.Now())
		if err != nil {
			fmt.Fprintf(stderr, "Error: --until: %v\n", err)
			return rcInvalidArg
		}
		body["until"] = at.Format(time.RFC3339)
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var out struct {
		Mute struct {
			Until string `json:"until"`
		} `json:"mute"`
	}
	if err := agentwire.DaemonRequest(http.MethodPost, "/v1/chat/mutes", body, &out, agentwire.DaemonOpts{}); err != nil {
		return chatFail(stderr, err)
	}
	fmt.Fprintf(stdout, "%s is muted %s.\n", agentwire.ChatLine(p.What), chatMutedUntil(out.Mute.Until))
	return rcOK
}

func runChatUnmute(what string, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var out struct {
		Changed bool `json:"changed"`
	}
	if err := agentwire.DaemonRequest(http.MethodDelete, "/v1/chat/mutes?"+url.Values{chatMuteTarget(what): {what}}.Encode(), nil, &out, agentwire.DaemonOpts{}); err != nil {
		return chatFail(stderr, err)
	}
	if !out.Changed {
		fmt.Fprintf(stdout, "%s was not muted itself. What is: tclaude agent chat muted\n", agentwire.ChatLine(what))
		return rcOK
	}
	fmt.Fprintf(stdout, "%s is not muted any more.\n", agentwire.ChatLine(what))
	return rcOK
}

func runChatMuted(p *chatMutedParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	type entry struct {
		Channel string `json:"channel,omitempty"`
		Thread  string `json:"thread,omitempty"`
		Group   string `json:"group,omitempty"`
		Machine string `json:"machine,omitempty"`
		Name    string `json:"name"`
		Until   string `json:"until,omitempty"`
		Since   string `json:"since"`
	}
	var out struct {
		Mutes []entry `json:"mutes"`
	}
	if err := agentwire.DaemonRequest(http.MethodGet, "/v1/chat/mutes", nil, &out, agentwire.DaemonOpts{}); err != nil {
		return chatFail(stderr, err)
	}
	if p.JSON {
		return printJSON(stdout, out)
	}
	if len(out.Mutes) == 0 {
		fmt.Fprintln(stdout, "Nothing is muted.")
	}
	for _, m := range out.Mutes {
		what := agentwire.ChatLine(m.Name)
		if m.Thread != "" {
			what = m.Thread + " in " + what
		} else if m.Group != "" {
			what = "group " + what
		} else if m.Machine != "" {
			what = "machine " + what
		}
		fmt.Fprintf(stdout, "%s  %s\n", what, chatMutedUntil(m.Until))
	}
	return rcOK
}

// chatLaterCount is what is left out of a list because it is muted until a time.
type chatLaterCount struct {
	n    int
	next string
}

// chatWithoutLater takes out the rows that until gives a time for, and counts them.
func chatWithoutLater[T any](c *chatLaterCount, rows []T, until func(i int) string) (out []T) {
	for i, row := range rows {
		at := until(i)
		if at == "" {
			out = append(out, row)
			continue
		}
		c.n++
		if c.next == "" || at < c.next { // both in UTC, to the second
			c.next = at
		}
	}
	return out
}

func (c *chatLaterCount) print(stdout io.Writer) {
	if c.n > 0 {
		fmt.Fprintf(stdout, "\n%d in threads muted until later, the next until %s: tclaude agent chat waiting --muted\n", c.n, agentwire.ChatTime(c.next))
	}
}

func chatLaterText(until string) string {
	if until == "" {
		return ""
	}
	return ", muted " + chatMutedUntil(until)
}

// chatBack is something whose mute is over.
type chatBack struct {
	ID        int64     `json:"id"`
	Thread    string    `json:"thread,omitempty"`
	ChannelID string    `json:"channel_id,omitempty"`
	Group     string    `json:"group,omitempty"`
	Machine   string    `json:"machine,omitempty"`
	Channel   string    `json:"channel,omitempty"`
	Name      string    `json:"name,omitempty"`
	First     *chatPost `json:"first,omitempty"`
	New       *int      `json:"new,omitempty"`
	Questions int       `json:"questions,omitempty"`
	Ended     string    `json:"ended"`
}

func (b chatBack) String() string {
	what := chatArg(b.Channel)
	switch {
	case b.Thread != "":
		what = b.Thread + "  " + what
		if b.Name != "" {
			what += "  " + agentwire.ChatLine(b.Name)
		} else if b.First != nil {
			what += "  " + chatOnePost(chatAuthorMarked(b.First.AuthorName, b.First.Author, b.First.Outside), b.First.Body, b.First.DeletedAt != "", len(b.First.Files))
		}
	case b.Group != "":
		what = "group " + agentwire.ChatLine(b.Group)
	case b.Machine != "":
		what = "machine " + agentwire.ChatLine(b.Machine)
	}
	came := ""
	if b.New != nil && *b.New > 0 {
		came = fmt.Sprintf(": %d new", *b.New)
	} else if b.New != nil && b.Questions == 0 {
		came = ": nothing new"
	}
	if b.Questions > 0 {
		came += map[bool]string{true: ": ", false: ", "}[came == ""] + fmt.Sprintf("%d to answer", b.Questions)
	}
	return what + came
}

// printChatBack lists what is back. It stays until the operator took note of it in the dashboard.
func printChatBack(stdout io.Writer, back []chatBack, more int) {
	if len(back) == 0 {
		return
	}
	fmt.Fprintln(stdout, "Back, as the time for which you muted it is over:")
	for _, b := range back {
		fmt.Fprintln(stdout, "  "+b.String())
	}
	if more > 0 {
		fmt.Fprintf(stdout, "  … and %d more\n", more)
	}
	fmt.Fprintln(stdout)
}
