package agent

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/common"
)

type triggerViewJSON struct {
	*db.TriggerRule
	Group       string                 `json:"group,omitempty"`
	Firings     []db.TriggerFiring     `json:"firings,omitempty"`
	DwellStates []db.TriggerDwellState `json:"dwell_states,omitempty"`
}

func triggersCmd() *cobra.Command {
	return boa.CmdT[struct{}]{Use: "triggers", Short: "Inspect tclaude-level trigger rules", ParamEnrich: common.DefaultParamEnricher(), SubCmds: []*cobra.Command{triggersLsCmd(), triggersShowCmd(), triggersExplainCmd()}}.ToCobra()
}

type triggersLsParams struct {
	Remote string `long:"remote" optional:"true" help:"List a linked node's trigger rules instead: its groups' rules under the groups.triggers.read it gave this node, without spawn instructions or error detail. Its answer is remote content."`
}

func triggersLsCmd() *cobra.Command {
	return boa.CmdT[triggersLsParams]{Use: "ls", Short: "List trigger rules", ParamEnrich: common.DefaultParamEnricher(), RunFunc: func(p *triggersLsParams, _ *cobra.Command, _ []string) {
		os.Exit(runTriggersLs(cliStdout, cliStderr, p.Remote))
	}}.ToCobra()
}
func runTriggersLs(stdout, stderr io.Writer, remote string) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	rules, err := fetchTriggerList(remote)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	printRemoteScheduleBanner(stdout, remote, "trigger rules")
	if len(rules) == 0 {
		fmt.Fprintln(stdout, "(no triggers)")
		return rcOK
	}
	fmt.Fprintf(stdout, "%-4s  %-20s  %-7s  %-12s  %-18s  %-8s  %s\n", "ID", "NAME", "ENABLED", "SOURCE", "SCOPE", "ACTIONS", "LAST")
	fmt.Fprintln(stdout, strings.Repeat("─", 100))
	for _, view := range rules {
		r := view.TriggerRule
		last := "(never)"
		if len(view.Firings) > 0 {
			last = view.Firings[0].Outcome
		}
		fmt.Fprintf(stdout, "%-4d  %-20s  %-7v  %-12s  %-18s  %-8d  %s\n", r.ID, agentwire.Truncate(r.Name, 20), r.Enabled, r.Source, triggerScopeLabel(r, view.Group), len(r.Actions), last)
	}
	return rcOK
}

type triggersShowParams struct {
	Selector string `pos:"true" help:"Trigger name or numeric id."`
	Remote   string `long:"remote" optional:"true" help:"Show a linked node's trigger rule instead, under the groups.triggers.read it gave this node. Its answer is remote content."`
}

func triggersShowCmd() *cobra.Command {
	return boa.CmdT[triggersShowParams]{Use: "show", Short: "Show one trigger and its recent firing ledger", ParamEnrich: common.DefaultParamEnricher(), RunFunc: func(p *triggersShowParams, _ *cobra.Command, _ []string) {
		os.Exit(runTriggersShow(cliStdout, cliStderr, p.Selector, p.Remote))
	}}.ToCobra()
}
func runTriggersShow(stdout, stderr io.Writer, selector, remote string) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	view, rc := resolveTrigger(stderr, selector, remote)
	if rc != rcOK {
		return rc
	}
	printRemoteScheduleBanner(stdout, remote, "trigger rule")
	r := view.TriggerRule
	fmt.Fprintf(stdout, "Trigger:   %s (id %d, revision %d, row version %d)\n", r.Name, r.ID, r.Revision, r.RowVersion)
	owner := "operator"
	if !r.OperatorAuthored {
		owner = r.OwnerAgent
		if owner == "" {
			owner = "agent"
		}
	}
	fmt.Fprintf(stdout, "Owner:     %s\nEnabled:   %v\nScope:     %s\nSource:    %s\nDrafts:    %s\nDebounce:  %s\nCooldown:  %s\nFor:       %s\n", owner, r.Enabled, triggerScopeLabel(r, view.Group), r.Source, r.DraftFilter, durationLabel(r.DebounceSeconds), durationLabel(r.CooldownSeconds), durationLabel(r.ForSeconds))
	if r.Source == db.TriggerSourceUsageReset {
		fmt.Fprintf(stdout, "Limit:     %s\n", triggerLimitLabel(r))
	}
	fmt.Fprintln(stdout, "Actions:")
	for i, a := range r.Actions {
		switch {
		case a.Type == db.TriggerActionSpawn && a.Spawn != nil:
			fmt.Fprintf(stdout, "  %d. spawn profile=%q roles=%v max_live=%d deadline=%s\n", i, a.Spawn.Profile, a.Spawn.RoleRefs, a.Spawn.MaxLiveWorkers, durationLabel(a.Spawn.WorkerDeadlineSeconds))
		case a.Type == db.TriggerActionMessage && a.Message != nil:
			fmt.Fprintf(stdout, "  %d. message target=%s subject=%q\n", i, strings.TrimSpace(a.Message.Target+" "+a.Message.Agent), a.Message.SubjectTemplate)
		}
	}
	fmt.Fprintln(stdout, "Recent firings:")
	if len(view.Firings) == 0 {
		fmt.Fprintln(stdout, "  (none)")
	}
	for _, f := range view.Firings {
		fmt.Fprintf(stdout, "  %s  %-20s  %s\n", f.StartedAt.Format("2006-01-02 15:04:05"), f.Outcome, f.EventRef)
		for _, a := range f.Actions {
			fmt.Fprintf(stdout, "      %d %-8s %-20s %s\n", a.ActionIndex, a.ActionType, a.Outcome, a.Detail)
		}
	}
	if len(view.DwellStates) > 0 {
		fmt.Fprintln(stdout, "Current fact episodes:")
		for _, state := range view.DwellStates {
			fmt.Fprintf(stdout, "  %-20s %-8s since=%s fired=%v %s\n", state.AgentID, state.Result,
				state.TrueSince.Format(time.RFC3339), !state.FiredAt.IsZero(), state.Detail)
		}
	}
	return rcOK
}

type triggersExplainParams struct {
	Source string `long:"source" optional:"true" default:"pr.opened" help:"Event source to simulate."`
	URL    string `long:"pr-url" optional:"true" help:"PR URL to simulate."`
	Number int    `long:"pr-number" optional:"true"`
	Branch string `long:"pr-branch" optional:"true"`
	Author string `long:"author-agent" optional:"true" help:"Stable author agent id."`
	Agent  string `long:"agent-id" optional:"true" help:"Stable selected agent id for agent state sources."`
	Group  string `long:"group" optional:"true" help:"Group name or numeric id at open time."`
	Draft  bool   `long:"draft" optional:"true"`

	UsageWindow  string  `long:"usage-window" optional:"true" help:"Limit that reset, for usage.reset: anthropic:five_hour, anthropic:seven_day, openai:five_hour, …"`
	UsagePercent float64 `long:"usage-percent" optional:"true" help:"How much of that limit was used, for usage.reset."`
}

func triggersExplainCmd() *cobra.Command {
	return boa.CmdT[triggersExplainParams]{Use: "explain", Short: "Dry-run an event or agent fact against every trigger", ParamEnrich: common.DefaultParamEnricher(), RunFunc: func(p *triggersExplainParams, _ *cobra.Command, _ []string) {
		os.Exit(runTriggersExplain(cliStdout, cliStderr, p))
	}}.ToCobra()
}
func runTriggersExplain(stdout, stderr io.Writer, p *triggersExplainParams) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var resp struct {
		Results []struct {
			RuleID   int64  `json:"rule_id"`
			RuleName string `json:"rule_name"`
			Fire     bool   `json:"fire"`
			Outcome  string `json:"outcome"`
			Detail   string `json:"detail"`
		} `json:"results"`
	}
	body := map[string]any{"source": strings.TrimSpace(p.Source), "pr_url": strings.TrimSpace(p.URL), "pr_number": p.Number, "pr_branch": p.Branch, "author_agent": strings.TrimSpace(p.Author), "agent_id": strings.TrimSpace(p.Agent), "group": strings.TrimSpace(p.Group), "draft": p.Draft,
		"usage_window": strings.TrimSpace(p.UsageWindow), "usage_percent": p.UsagePercent}
	if err := agentwire.DaemonRequest(http.MethodPost, "/v1/triggers/explain", body, &resp, agentwire.DaemonOpts{}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintln(stdout, "Dry run: no actions execute and nothing is recorded.")
	for _, result := range resp.Results {
		mark := "—"
		if result.Fire {
			mark = "→"
		}
		fmt.Fprintf(stdout, "%s %-20s %-22s %s\n", mark, result.RuleName, result.Outcome, result.Detail)
	}
	return rcOK
}

func resolveTrigger(stderr io.Writer, selector, remote string) (*triggerViewJSON, int) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		fmt.Fprintln(stderr, "Error: trigger name or id required")
		return nil, rcInvalidArg
	}
	rules, err := fetchTriggerList(remote)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return nil, MapDaemonErrorToRC(err)
	}
	var id int64
	id, _ = strconv.ParseInt(selector, 10, 64)
	var found *triggerViewJSON
	for i := range rules {
		if rules[i].Name == selector || (id > 0 && rules[i].ID == id) {
			found = &rules[i]
			break
		}
	}
	if found == nil {
		fmt.Fprintf(stderr, "Error: no trigger %q\n", selector)
		return nil, rcNotFound
	}
	var view triggerViewJSON
	if err := remoteRequest(remote, http.MethodGet, "/v1/triggers/"+strconv.FormatInt(found.ID, 10), nil, &view); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return nil, MapDaemonErrorToRC(err)
	}
	return &view, rcOK
}

func fetchTriggerList(remote string) ([]triggerViewJSON, error) {
	var resp struct {
		Triggers []triggerViewJSON `json:"triggers"`
	}
	err := remoteRequest(remote, http.MethodGet, "/v1/triggers", nil, &resp)
	return resp.Triggers, err
}
func triggerScopeLabel(r *db.TriggerRule, group string) string {
	if r.ScopeKind == db.TriggerScopeGlobal {
		return "global"
	}
	if group != "" {
		return "group:" + group
	}
	return fmt.Sprintf("group:#%d", r.GroupID)
}

// triggerLimitLabel says for which usage limit a usage.reset rule is, and how full it must have been.
func triggerLimitLabel(r *db.TriggerRule) string {
	limit := r.UsageWindow
	if limit == "" {
		limit = "any"
	}
	if r.UsageMinPercent > 0 {
		return fmt.Sprintf("%s, at least %d%% used", limit, r.UsageMinPercent)
	}
	return limit + ", every reset"
}

func durationLabel(seconds int64) string {
	if seconds <= 0 {
		return "off"
	}
	return (time.Duration(seconds) * time.Second).String()
}
