package agent

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/common"
)

// ---- edit ----

type cronEditParams struct {
	ID       string `pos:"true" help:"Cron job ID (from 'tclaude agent cron ls')."`
	Wheel    string `long:"wheel" optional:"true" help:"Draw each tick's message from this wheel of context (name or whl_ id); the body becomes an optional prefix. You need read access to the wheel."`
	NoWheel  bool   `long:"no-wheel" optional:"true" help:"Stop drawing from a wheel; the job sends its fixed body again (which must then be set)."`
	Body     string `long:"body" optional:"true" help:"New message body (with a wheel: the prefix; pass --body '' to clear it)."`
	Subject  string `long:"subject" optional:"true" help:"New subject (with a wheel and no subject, the drawn entry's subject is used)."`
	AskHuman string `long:"ask-human" optional:"true" help:"When agents could not be started by it as things are, or on permission denial, ask the human via popup with this timeout (e.g. 60s). Capped at 300s; timeout means deny."`
}

func cronEditCmd() *cobra.Command {
	return boa.CmdT[cronEditParams]{
		Use:         "edit",
		Short:       "Change a cron job's message: its body, subject, or the wheel it draws from",
		Long:        "Changes only the flags given. --wheel makes the job send a message drawn from a wheel of context each tick (one draw per recipient, so a group job deals each member its own), with the body as an optional prefix; --no-wheel goes back to the fixed body. " + CronJobAuth(),
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *cronEditParams, cmd *cobra.Command, _ []string) {
			os.Exit(runCronEdit(p, cmd.Flags().Changed("body"), cmd.Flags().Changed("subject"), cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runCronEdit(p *cronEditParams, bodySet, subjectSet bool, stdout, stderr io.Writer) int {
	id, err := strconv.ParseInt(strings.TrimSpace(p.ID), 10, 64)
	if err != nil {
		fmt.Fprintf(stderr, "Error: id must be an integer; got %q\n", p.ID)
		return rcInvalidArg
	}
	wheel := strings.TrimSpace(p.Wheel)
	if wheel != "" && p.NoWheel {
		fmt.Fprintln(stderr, "Error: --wheel and --no-wheel are mutually exclusive")
		return rcInvalidArg
	}
	if wheel == "" && !p.NoWheel && !bodySet && !subjectSet {
		fmt.Fprintln(stderr, "Error: nothing to change — pass --wheel, --no-wheel, --body or --subject")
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
	if wheel != "" {
		wheelID, err := resolveWheelSelector(wheel)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return MapDaemonErrorToRC(err)
		}
		body["body_wheel_id"] = wheelID
	}
	if p.NoWheel {
		body["body_wheel_id"] = ""
	}
	if bodySet {
		body["body"] = p.Body
	}
	if subjectSet {
		body["subject"] = p.Subject
	}
	var resp cronJobJSON
	if err := remoteRequestOpts("", http.MethodPatch, "/v1/cron/"+strconv.FormatInt(id, 10), body, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	defer printCronWarnings(stdout, resp.Warnings)
	if resp.BodyWheelID != "" {
		name := resp.BodyWheelName
		if name == "" {
			name = resp.BodyWheelID
		}
		fmt.Fprintf(stdout, "Updated cron job #%d: draws from wheel %s\n", id, name)
		return rcOK
	}
	fmt.Fprintf(stdout, "Updated cron job #%d\n", id)
	return rcOK
}

// resolveWheelSelector turns a wheel name or whl_ id into its id, among the
// wheels the caller can read. A name two readable wheels share is ambiguous.
func resolveWheelSelector(sel string) (string, error) {
	if strings.HasPrefix(sel, "whl_") {
		return sel, nil
	}
	var resp struct {
		Wheels []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"wheels"`
	}
	if err := remoteRequest("", http.MethodGet, "/v1/wheels?name="+url.QueryEscape(sel), nil, &resp); err != nil {
		return "", fmt.Errorf("look up wheel %q: %w", sel, err)
	}
	var ids []string
	for _, w := range resp.Wheels {
		if w.Name == sel {
			ids = append(ids, w.ID)
		}
	}
	switch len(ids) {
	case 0:
		return "", fmt.Errorf("no wheel named %q that you can read", sel)
	case 1:
		return ids[0], nil
	}
	return "", fmt.Errorf("%d wheels are named %q; pass its id (%s)", len(ids), sel, strings.Join(ids, ", "))
}
