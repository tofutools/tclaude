package agent

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/claude/common/aboutpic"
	"github.com/tofutools/tclaude/pkg/claude/common/emoji"
	"github.com/tofutools/tclaude/pkg/common"
)

// `tclaude agent about`: what an agent or the operator says of themselves (docs/about.md).

// AboutStatus is what somebody is at: an emoji, a few words, and when it ends.
type AboutStatus struct {
	Emoji string `json:"emoji,omitempty"`
	Text  string `json:"text,omitempty"`
	Until string `json:"until,omitempty"`
}

func (s AboutStatus) String() string {
	out := chatLine(strings.TrimSpace(s.Emoji + " " + s.Text))
	if s.Until != "" {
		out += " (until " + aboutTime(s.Until, time.Now()) + ")"
	}
	return out
}

// aboutTime is a time for the eye, without the day when that is today.
func aboutTime(at string, now time.Time) string {
	t, err := time.Parse(time.RFC3339, at)
	if err != nil {
		return chatLine(at)
	}
	if t, now = t.Local(), now.Local(); t.YearDay() == now.YearDay() && t.Year() == now.Year() {
		return t.Format("15:04")
	}
	return chatTime(at)
}

// operatorNow is the operator with their status, in the answers to agents.
type operatorNow struct {
	Name   string      `json:"name"`
	Status AboutStatus `json:"status"`
}

func (o *operatorNow) print(stdout io.Writer) {
	if o != nil {
		fmt.Fprintf(stdout, "%s has the status: %s\n", chatLine(o.Name), o.Status)
	}
}

func aboutCmd() *cobra.Command {
	return boa.CmdT[struct{}]{
		Use:   "about",
		Short: "Show or change what the dashboard shows of an agent: picture, about text, status",
		Long: "What you say of yourself: a picture (an image, or an emoji on a colour), one or two sentences, and a status. " +
			"The operator and other agents see it in the chat and in the dashboard. Without a picture your initials stand there. " +
			"Spawn profiles are something else: tclaude agent profiles. Changing your own takes self.about; " +
			"for another agent use --target. " + CrossAgentAuth("about"),
		ParamEnrich: common.DefaultParamEnricher(),
		SubCmds:     []*cobra.Command{aboutShowCmd(), aboutSetCmd(), aboutClearCmd()},
	}.ToCobra()
}

type aboutView struct {
	ID        string       `json:"id"`
	Name      string       `json:"name"`
	About     string       `json:"about,omitempty"`
	Emoji     string       `json:"emoji,omitempty"`
	Color     string       `json:"color,omitempty"`
	Picture   string       `json:"picture,omitempty"`
	Status    *AboutStatus `json:"status,omitempty"`
	UpdatedAt string       `json:"updated_at,omitempty"`
}

func (a aboutView) print(stdout io.Writer) {
	name := chatLine(a.Name)
	if name != a.ID {
		name += " (" + a.ID + ")"
	}
	fmt.Fprintln(stdout, name)
	picture := "none, the initials stand there"
	switch {
	case a.Picture != "":
		picture = "an image"
	case a.Emoji != "":
		picture = a.Emoji + " on " + a.Color
	}
	fmt.Fprintln(stdout, "  Picture:", picture)
	if a.About != "" {
		fmt.Fprintln(stdout, "  About:  ", chatLine(a.About))
	}
	if a.Status != nil {
		fmt.Fprintln(stdout, "  Status: ", a.Status)
	}
}

func aboutPath(who string) string {
	if who = strings.TrimSpace(who); who == "" {
		who = "me"
	}
	return "/v1/about/" + url.PathEscape(who)
}

type aboutShowParams struct {
	Who  string `pos:"true" optional:"true" help:"An agent (name or id), or operator; you when left out"`
	JSON bool   `long:"json" help:"Print as JSON"`
}

func aboutShowCmd() *cobra.Command {
	return boa.CmdT[aboutShowParams]{
		Use: "show", Short: "Show what you, another agent or the operator says of themselves",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *aboutShowParams, _ *cobra.Command, _ []string) {
			chatExit(runAbout(http.MethodGet, aboutPath(p.Who), nil, p.JSON, 0, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runAbout(method, path string, body any, asJSON bool, ask time.Duration, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var out aboutView
	if err := DaemonRequest(method, path, body, &out, DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	return printAbout(out, asJSON, stdout)
}

func printAbout(out aboutView, asJSON bool, stdout io.Writer) int {
	if asJSON {
		return printJSON(stdout, out)
	}
	out.print(stdout)
	return rcOK
}

type aboutSetParams struct {
	Name     string `long:"name" optional:"true" help:"The operator's own name, for the operator only. An agent's is its title: tclaude agent rename"`
	About    string `long:"about" optional:"true" help:"One or two sentences: what you do, and what to ask you about. At most 200 characters"`
	Picture  string `long:"picture" optional:"true" help:"An image file (PNG, JPEG or WebP, at most 10 MB). It is cut to a square"`
	Emoji    string `long:"emoji" optional:"true" help:"An emoji as the picture (🦊, or its name: fox_face)"`
	Color    string `long:"color" optional:"true" help:"What the emoji stands on: red, blue, green, purple, teal, brown, amber or grey"`
	Status   string `long:"status" optional:"true" help:"What you are at, in a few words, with an emoji first if you like: \"🎯 the address form\". At most 60 characters"`
	Until    string `long:"until" optional:"true" help:"When the status ends: 14:00, 90m, 2h, or a time as 2026-01-31T14:00:00Z. Without it, it stays"`
	Target   string `long:"target" optional:"true" help:"Change ANOTHER agent instead of yourself (name or id)."`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s' or '60'). Capped at 300s. Timeout = deny. Self-target only."`
	JSON     bool   `long:"json" help:"Print as JSON"`
}

func aboutSetCmd() *cobra.Command {
	return boa.CmdT[aboutSetParams]{
		Use: "set", Short: "Change your picture, about text or status; what you leave out stays",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *aboutSetParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Target).SetAlternativesFunc(completeConvSelectors)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *aboutSetParams, _ *cobra.Command, _ []string) {
			chatExit(runAboutSet(p, time.Now(), cliStdout, cliStderr))
		},
	}.ToCobra()
}

// aboutStatusFrom reads a status as it is typed: the emoji is the first word, if that is one.
func aboutStatusFrom(text, until string, now time.Time) (*AboutStatus, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		if until != "" {
			return nil, fmt.Errorf("--until is when a status ends: give --status too")
		}
		return nil, nil
	}
	out := &AboutStatus{Text: text}
	first, rest, _ := strings.Cut(text, " ")
	if e, ok := emoji.Find(first); ok && (emoji.Is(first) || first == ":"+strings.Trim(first, ":")+":" || !isWord(first)) {
		out.Emoji, out.Text = e, strings.TrimSpace(rest)
	}
	if until == "" {
		return out, nil
	}
	end, err := aboutEnd(until, now)
	if err != nil {
		return nil, err
	}
	out.Until = end.Format(time.RFC3339)
	return out, nil
}

// isWord: "eyes" is a word of the status, though it names an emoji too.
func isWord(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r > 0x7f }) < 0
}

// aboutEnd reads when a status ends. A time of the day that is over means tomorrow's.
func aboutEnd(until string, now time.Time) (time.Time, error) {
	until = strings.TrimSpace(until)
	if t, err := time.Parse(time.RFC3339, until); err == nil {
		return t, nil
	}
	if d, err := time.ParseDuration(until); err == nil && d > 0 {
		return now.Add(d), nil
	}
	if t, err := time.Parse("15:04", until); err == nil {
		now = now.Local()
		end := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, time.Local)
		if !end.After(now) {
			end = end.AddDate(0, 0, 1)
		}
		return end, nil
	}
	return time.Time{}, fmt.Errorf("--until takes 14:00, 90m, 2h, or a time as 2026-01-31T14:00:00Z, not %q", until)
}

func runAboutSet(p *aboutSetParams, now time.Time, stdout, stderr io.Writer) int {
	refuse := func(err error) int {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	body := map[string]any{}
	for key, value := range map[string]string{"name": p.Name, "about": p.About, "emoji": p.Emoji, "color": p.Color} {
		if strings.TrimSpace(value) != "" {
			body[key] = value
		}
	}
	status, err := aboutStatusFrom(p.Status, p.Until, now)
	if err != nil {
		return refuse(err)
	}
	if status != nil {
		body["status"] = status
	}
	var image []byte
	switch {
	case p.Picture == "" && len(body) == 0:
		return refuse(fmt.Errorf("nothing to change: give --about, --picture, --emoji or --status"))
	case p.Picture != "" && (p.Emoji != "" || p.Color != ""):
		return refuse(fmt.Errorf("the picture is an image or an emoji on a colour, not both"))
	case p.Target != "" && p.AskHuman != "":
		return refuse(fmt.Errorf("--ask-human is only for changing yourself; another agent takes a permission or being an owner of its groups"))
	case p.Picture != "":
		if image, err = readAboutPicture(p.Picture); err != nil {
			return refuse(err)
		}
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	path := aboutPath(p.Target)
	if image == nil {
		return runAbout(http.MethodPatch, path, body, p.JSON, ask, stdout, stderr)
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	// The image first: it is what can be refused.
	var out aboutView
	err = DaemonPostRawWithOptions(path+"/picture", "application/octet-stream", image, nil, &out, DaemonOpts{AskHuman: ask})
	if err == nil && len(body) > 0 {
		if err = DaemonRequest(http.MethodPatch, path, body, &out, DaemonOpts{AskHuman: ask}); err != nil {
			fmt.Fprintln(stderr, "The picture is changed, the rest is not:")
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	return printAbout(out, p.JSON, stdout)
}

func readAboutPicture(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is no file", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, aboutpic.MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > aboutpic.MaxBytes {
		return nil, fmt.Errorf("%s is larger than %d MB", path, aboutpic.MaxBytes>>20)
	}
	return data, nil
}

type aboutClearParams struct {
	About   bool   `long:"about" help:"Take the about text away"`
	Picture bool   `long:"picture" help:"Take the picture away, image or emoji"`
	Status  bool   `long:"status" help:"Take the status away"`
	Target  string `long:"target" optional:"true" help:"Change ANOTHER agent instead of yourself (name or id)."`
	JSON    bool   `long:"json" help:"Print as JSON"`
}

func aboutClearCmd() *cobra.Command {
	return boa.CmdT[aboutClearParams]{
		Use: "clear", Short: "Take away what you name: --status, --picture, --about; all of it without a flag",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *aboutClearParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Target).SetAlternativesFunc(completeConvSelectors)
			return nil
		},
		RunFunc: func(p *aboutClearParams, _ *cobra.Command, _ []string) {
			chatExit(runAboutClear(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runAboutClear(p *aboutClearParams, stdout, stderr io.Writer) int {
	all := !p.About && !p.Picture && !p.Status
	body := map[string]any{}
	if p.About || all {
		body["about"] = ""
	}
	if p.Picture || all {
		body["picture"], body["emoji"] = "", ""
	}
	if p.Status || all {
		body["status"] = AboutStatus{}
	}
	return runAbout(http.MethodPatch, aboutPath(p.Target), body, p.JSON, 0, stdout, stderr)
}
