package processcmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/process/engine"
	"github.com/tofutools/tclaude/pkg/common"
)

const (
	defaultProcessEventPayloadDisplayBytes = 120
	processEventPageMax                    = 16
	maxProcessEventPayloadDisplayBytes     = 512
	// processCommandNeedsReconcile mirrors the daemon's per-command state
	// label; the CLI keys on it to offer the right next action.
	processCommandNeedsReconcile = "needs_reconcile"
)

var errProcessDaemonAlreadyReported = errors.New("daemon requirement already reported")

type processRunJSON struct {
	ID                    string                   `json:"id"`
	TemplateRef           string                   `json:"templateRef"`
	Params                map[string]string        `json:"params"`
	ProgramAuthorizations []string                 `json:"programAuthorizations"`
	Status                engine.RunStatus         `json:"status"`
	Failure               *engine.StepFailure      `json:"failure,omitempty"`
	StateVersion          int64                    `json:"stateVersion"`
	Checkpoint            engine.Checkpoint        `json:"checkpoint"`
	Action                string                   `json:"action"`
	Warnings              []string                 `json:"warnings,omitempty"`
	NeedsReconcile        bool                     `json:"needsReconcile"`
	AwaitingDecision      *processRunDecisionJSON  `json:"awaitingDecision,omitempty"`
	AwaitingDecisions     []processRunDecisionJSON `json:"awaitingDecisions"`
	Commands              []processRunCommandJSON  `json:"commands"`
	Blocked               []processRunBlockedJSON  `json:"blocked"`
	Scope                 processRunScopeJSON      `json:"scope"`
	Paused                *processRunPauseJSON     `json:"paused,omitempty"`
	Gates                 []processRunGateJSON     `json:"gates,omitempty"`
	Overseer              *processRunOverseerJSON  `json:"overseer,omitempty"`
	Concerns              []processRunConcernJSON  `json:"concerns,omitempty"`
	CreatedAt             time.Time                `json:"createdAt"`
	UpdatedAt             time.Time                `json:"updatedAt"`
}

// processRunGateJSON mirrors the daemon's view of an agreement gate whose
// votes are out.
type processRunGateJSON struct {
	NodeID string `json:"nodeId"`
	Agree  string `json:"agree"`
	Agreed int    `json:"agreed"`
	Total  int    `json:"total"`
	Votes  []struct {
		NodeID  string `json:"nodeId"`
		Decider string `json:"decider"`
		Verdict string `json:"verdict,omitempty"`
	} `json:"votes"`
	Summary string `json:"summary"`
}

// processRunPauseJSON mirrors the daemon's operator-pause view.
type processRunPauseJSON struct {
	At time.Time `json:"at"`
	By string    `json:"by,omitempty"`
}

// processRunDecisionJSON mirrors the daemon's awaited-decision view. Attempt is
// present only for a recurring plan-approval gate, whose window reopens once per
// human rework; an authored decision opens exactly once and reports zero.
type processRunDecisionJSON struct {
	NodeID   string   `json:"nodeId"`
	Verdicts []string `json:"verdicts"`
	// Kind is "decision" or "task" (a step a person performs); Ask and
	// Prompt are what the person is asked and told, and Outputs what a
	// passing choice fills in. All omitted as the daemon omits them.
	Kind    string   `json:"kind,omitempty"`
	Ask     string   `json:"ask,omitempty"`
	Prompt  string   `json:"prompt,omitempty"`
	Passing []string `json:"passing,omitempty"`
	Outputs []string `json:"outputs,omitempty"`
	// omitempty mirrors the daemon's own tag deliberately: --json decodes this
	// view and re-encodes it, so a plain tag would put "attempt":0 back onto every
	// ordinary authored decision the daemon had omitted it from.
	Attempt int `json:"attempt,omitempty"`
}

type processRunBlockedJSON struct {
	NodeID  string `json:"nodeId"`
	Attempt int    `json:"attempt"`
	Reason  string `json:"reason"`
}

type processRunCommandJSON struct {
	CommandID string                   `json:"commandId"`
	NodeID    string                   `json:"nodeId"`
	Kind      engine.CommandKind       `json:"kind"`
	Attempt   int                      `json:"attempt"`
	Profile   string                   `json:"profile"`
	Program   string                   `json:"program"`
	State     string                   `json:"state"`
	Performer *processRunPerformerJSON `json:"performer,omitempty"`
	Parkable  bool                     `json:"parkable,omitempty"`
	Wait      *processRunWaitJSON      `json:"wait,omitempty"`
}

// processRunPerformerJSON mirrors the daemon's per-attempt performer view.
type processRunPerformerJSON struct {
	NodeID     string `json:"nodeId"`
	Attempt    int    `json:"attempt"`
	State      string `json:"state"`
	AgentID    string `json:"agentId"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Resolution string `json:"resolution"`
	WaitReason string `json:"waitReason"`
	Outcome    string `json:"outcome"`
}

// performerLabel is the PROGRAM column of an agent command: who performs it.
func (c processRunCommandJSON) performerLabel() string {
	if c.Performer == nil || c.Performer.AgentID == "" {
		return "agent: -"
	}
	if c.Performer.Name != "" {
		return "agent: " + c.Performer.Name
	}
	return "agent: " + c.Performer.AgentID
}

// processRunScopeJSON mirrors the daemon's run scope binding.
type processRunScopeJSON struct {
	Kind    string `json:"kind"`
	GroupID int64  `json:"groupId,omitempty"`
	Group   string `json:"group,omitempty"`
	AgentID string `json:"agentId,omitempty"`
	Owner   string `json:"owner,omitempty"`
	State   string `json:"state"`
	// Task is the board task the run is for, TaskTitle its title.
	Task      string `json:"task,omitempty"`
	TaskTitle string `json:"taskTitle,omitempty"`
}

// String renders the binding for tables: none, group:<name>, agent:<id>,
// with an orphaned suffix once the target is gone.
func (s processRunScopeJSON) String() string {
	label := s.Kind
	switch s.Kind {
	case "group":
		name := s.Group
		if name == "" {
			name = "#" + strconv.FormatInt(s.GroupID, 10)
		}
		label = "group:" + name
	case "agent":
		label = "agent:" + s.AgentID
	case "":
		label = "none"
	}
	if s.State == "orphaned" {
		label += " (orphaned)"
	}
	return label
}

type processRunSummaryJSON struct {
	ID           string              `json:"id"`
	TemplateRef  string              `json:"templateRef"`
	Status       engine.RunStatus    `json:"status"`
	Failure      *engine.StepFailure `json:"failure,omitempty"`
	StateVersion int64               `json:"stateVersion"`
	Scope        processRunScopeJSON `json:"scope"`
	CreatedAt    time.Time           `json:"createdAt"`
	UpdatedAt    time.Time           `json:"updatedAt"`
}

type processRunEventJSON struct {
	Sequence   int64           `json:"sequence"`
	OccurredAt time.Time       `json:"occurredAt"`
	NodeID     string          `json:"nodeId"`
	Kind       string          `json:"kind"`
	Payload    json.RawMessage `json:"payload"`
	Actor      string          `json:"actor"`
}

type processRunParams struct {
	TemplateID string   `pos:"true" help:"Saved process-template id to instantiate"`
	RunID      string   `long:"run-id" optional:"true" help:"Explicit run id (normally generated by agentd)"`
	Params     []string `long:"param" optional:"true"`
	Authorize  []string `long:"authorize-program-profile" optional:"true"`
	Group      string   `long:"group" optional:"true" help:"Bind the run to this group (name or id); needs process.runs.start covering it (group owners have it)"`
	Agent      string   `long:"agent" optional:"true" help:"Bind the run to this agent; self needs self.process, another agent agent.process or groups.members.process"`
	Remote     string   `long:"remote" optional:"true" help:"Start the run on a trusted peer node (label or instance id), scoped to one of its groups (--group, by name) or agents (--agent, by agt_ id); needs that node's process.runs.start or groups.members.process grant to this node"`
	Overseer   string   `long:"overseer" optional:"true" help:"Who oversees the run: an agent name or id, or operator. Default: the group's lead, else whoever starts the run"`
	AskHuman   string   `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout"`
	Task       string   `long:"task" optional:"true" help:"Run it for this board task (tk_ id): scoped to the task's group unless --agent, the task's text and id fill {{params.task}} and {{params.task_ref}}, its card shows the run's progress, and the run's end closes the task (done) or blocks it (failed)"`
}

func processRunCmd() *cobra.Command {
	return boa.CmdT[processRunParams]{
		Use:         "run",
		Short:       "Instantiate and run the saved template head through agentd",
		Long:        "Pins the exact saved template head and initial checkpoint transactionally. Repeat --param key=value and --authorize-program-profile profile for every exact program profile the run may execute. Use --authorize-program-profile= to explicitly authorize an empty profile. --group or --agent binds the run's scope; without either it is unscoped. --task runs it for a board task, in the task's group.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *processRunParams, cmd *cobra.Command) error {
			boa.GetParamT(ctx, &p.Params).SetNoFlag(true)
			cmd.Flags().StringArrayVar(&p.Params, "param", nil, "Template parameter key=value. Repeatable; values may contain commas or '='.")
			boa.GetParamT(ctx, &p.Authorize).SetNoFlag(true)
			cmd.Flags().StringArrayVar(&p.Authorize, "authorize-program-profile", nil, "Explicitly authorize one exact program profile for this run. Repeatable.")
			return nil
		},
		RunFunc: func(p *processRunParams, _ *cobra.Command, _ []string) {
			exitProcessRuntime(runProcessRun(p, os.Stdout, os.Stderr), os.Stderr)
		},
	}.ToCobra()
}

func runProcessRun(p *processRunParams, stdout, stderr io.Writer) error {
	if err := requireProcessRuntime(stderr); err != nil {
		return err
	}
	params, err := parseProcessParams(p.Params)
	if err != nil {
		return err
	}
	ask, err := agent.ParseAskHuman(p.AskHuman)
	if err != nil {
		return err
	}
	request := struct {
		ID                       string            `json:"id,omitempty"`
		TemplateID               string            `json:"templateId"`
		Params                   map[string]string `json:"params"`
		AuthorizeProgramProfiles []string          `json:"authorizeProgramProfiles"`
		Group                    string            `json:"group,omitempty"`
		Agent                    string            `json:"agent,omitempty"`
		Task                     string            `json:"task,omitempty"`
		Overseer                 string            `json:"overseer,omitempty"`
	}{
		ID: strings.TrimSpace(p.RunID), TemplateID: strings.TrimSpace(p.TemplateID),
		Params: params, AuthorizeProgramProfiles: append([]string(nil), p.Authorize...),
		Group: strings.TrimSpace(p.Group), Agent: strings.TrimSpace(p.Agent),
		Task:     strings.TrimSpace(p.Task),
		Overseer: strings.TrimSpace(p.Overseer),
	}
	if request.TemplateID == "" {
		return fmt.Errorf("template id is required")
	}
	if request.Group != "" && request.Agent != "" {
		return fmt.Errorf("--group and --agent are mutually exclusive")
	}
	remote := strings.TrimSpace(p.Remote)
	if remote != "" && request.Task != "" {
		return fmt.Errorf("--task runs a process for a task on this node's board; --remote cannot take it")
	}
	if remote != "" && request.Overseer != "" {
		return fmt.Errorf("--overseer is not available with --remote: a peer's run takes its default overseer")
	}
	if remote != "" && request.Group == "" && request.Agent == "" {
		return fmt.Errorf("--remote starts a run scoped to one of the peer's groups (--group) or agents (--agent)")
	}
	var run processRunJSON
	if err := processRequest(remote, http.MethodPost, "/v1/process/runs", request, &run,
		agentwire.DaemonOpts{AskHuman: ask, RetryOutput: stderr}); err != nil {
		return err
	}
	printProcessRemoteBanner(stdout, remote)
	fmt.Fprintf(stdout, "Created process run %s\n", run.ID)
	for _, warning := range run.Warnings {
		fmt.Fprintf(stdout, "Warning: %s\n", displayProcessEventField(warning))
	}
	printProcessRun(stdout, &run)
	if remote != "" {
		fmt.Fprintf(stdout, "Next: tclaude process show %s --remote %s\n", run.ID, proto.SafeName(remote, false))
		return nil
	}
	fmt.Fprintf(stdout, "Next: tclaude process show %s; tclaude process events %s\n", run.ID, run.ID)
	return nil
}

type processRunsLsParams struct {
	After     string `long:"after" optional:"true" help:"Exclusive run-id cursor"`
	Limit     int    `long:"limit" optional:"true" help:"Maximum rows (1..32)"`
	Group     string `long:"group" optional:"true" help:"Only runs scoped to this group (name or id)"`
	Agent     string `long:"agent" optional:"true" help:"Only runs scoped to this agent"`
	Performer string `long:"performer" optional:"true" help:"Only runs this agent performs in"`
	Task      string `long:"task" optional:"true" help:"Only runs for this board task (tk_ id)"`
	Remote    string `long:"remote" optional:"true" help:"List a trusted peer node's runs instead (label or instance id); needs its process.runs.read grant to this node"`
	AskHuman  string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (for example 30s). Capped at 300s; timeout means deny."`
}

func processRunsLsCmd() *cobra.Command {
	return boa.CmdT[processRunsLsParams]{
		Use:         "ls",
		Short:       "List daemon-owned process runs",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *processRunsLsParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *processRunsLsParams, _ *cobra.Command, _ []string) {
			exitProcessRuntime(runProcessRunsLs(p, os.Stdout, os.Stderr), os.Stderr)
		},
	}.ToCobra()
}

func runProcessRunsLs(p *processRunsLsParams, stdout, stderr io.Writer) error {
	ask, err := agent.ParseAskHuman(p.AskHuman)
	if err != nil {
		return err
	}
	if err := requireProcessRuntime(stderr); err != nil {
		return err
	}
	query := url.Values{}
	if after := strings.TrimSpace(p.After); after != "" {
		query.Set("after", after)
	}
	if p.Limit != 0 {
		if p.Limit < 1 || p.Limit > 32 {
			return fmt.Errorf("--limit must be 1..32")
		}
		query.Set("limit", strconv.Itoa(p.Limit))
	}
	for key, value := range map[string]string{"group": p.Group, "agent": p.Agent, "performer": p.Performer, "task": p.Task} {
		if value = strings.TrimSpace(value); value != "" {
			query.Set(key, value)
		}
	}
	path := "/v1/process/runs"
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var response struct {
		Runs []processRunSummaryJSON `json:"runs"`
		Next string                  `json:"next"`
	}
	if err := processRequest(p.Remote, http.MethodGet, path, nil, &response,
		agentwire.DaemonOpts{AskHuman: ask, RetryOutput: stderr}); err != nil {
		return err
	}
	printProcessRemoteBanner(stdout, p.Remote)
	if len(response.Runs) == 0 {
		fmt.Fprintln(stdout, "No process runs.")
		return nil
	}
	tw := newTable(stdout)
	fmt.Fprintln(tw, "ID\tTEMPLATE\tSTATUS\tSCOPE\tUPDATED")
	for _, run := range response.Runs {
		status := string(run.Status)
		if run.Failure != nil {
			status += " at " + displayProcessEventField(run.Failure.NodeID)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", run.ID, run.TemplateRef, status, run.Scope, formatTime(run.UpdatedAt))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if response.Next != "" {
		fmt.Fprintf(stdout, "next=%s\n", response.Next)
	}
	return nil
}

type processRunIDParams struct {
	RunID    string `pos:"true" help:"Process run id"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (for example 30s). Capped at 300s; timeout means deny."`
}

type processShowParams struct {
	RunID    string `pos:"true" help:"Process run id"`
	JSON     bool   `long:"json" help:"Output the complete run snapshot as JSON"`
	Remote   string `long:"remote" optional:"true" help:"Show a run on a trusted peer node instead (label or instance id); needs its process.runs.read grant to this node"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (for example 30s). Capped at 300s; timeout means deny."`
}

func processShowCmd() *cobra.Command {
	return boa.CmdT[processShowParams]{
		Use: "show", Short: "Show one daemon-owned process run",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *processShowParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *processShowParams, _ *cobra.Command, _ []string) {
			if strings.TrimSpace(p.Remote) != "" {
				exitProcessRuntime(runProcessShowRemote(p, os.Stdout, os.Stderr), os.Stderr)
				return
			}
			exitProcessRuntime(runProcessShow(p.RunID, p.AskHuman, false, p.JSON, os.Stdout, os.Stderr), os.Stderr)
		},
	}.ToCobra()
}

type processEventsParams struct {
	RunID        string `pos:"true" help:"Process run id"`
	After        int64  `long:"after" optional:"true" help:"Exclusive event-sequence cursor"`
	Limit        int    `long:"limit" optional:"true" default:"16" help:"Maximum rows (1..16)"`
	JSON         bool   `long:"json" help:"Output the complete event page as JSON"`
	JSONLines    bool   `long:"json-lines" help:"Output one event object per line"`
	PayloadBytes int    `long:"payload-bytes" default:"120" help:"Table payload preview bytes (0 hides the column; maximum 512)"`
	AskHuman     string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (for example 30s). Capped at 300s; timeout means deny."`
}

func processEventsCmd() *cobra.Command {
	return boa.CmdT[processEventsParams]{
		Use:         "events",
		Short:       "Show ordered human-facing evidence for one process run",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *processEventsParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *processEventsParams, _ *cobra.Command, _ []string) {
			exitProcessRuntime(runProcessEvents(p, os.Stdout, os.Stderr), os.Stderr)
		},
	}.ToCobra()
}

func runProcessEvents(p *processEventsParams, stdout, stderr io.Writer) error {
	runID := strings.TrimSpace(p.RunID)
	if runID == "" {
		return fmt.Errorf("run id is required")
	}
	if p.JSON && p.JSONLines {
		return fmt.Errorf("--json and --json-lines are mutually exclusive")
	}
	if (p.JSON || p.JSONLines) && p.PayloadBytes != defaultProcessEventPayloadDisplayBytes {
		return fmt.Errorf("--payload-bytes is only valid for table output")
	}
	if p.After < 0 {
		return fmt.Errorf("--after must be a non-negative sequence")
	}
	if p.Limit < 1 || p.Limit > processEventPageMax {
		return fmt.Errorf("--limit must be 1..%d", processEventPageMax)
	}
	if p.PayloadBytes < 0 || p.PayloadBytes > maxProcessEventPayloadDisplayBytes {
		return fmt.Errorf("--payload-bytes must be 0..%d", maxProcessEventPayloadDisplayBytes)
	}
	ask, err := agent.ParseAskHuman(p.AskHuman)
	if err != nil {
		return err
	}
	if err := requireProcessRuntime(stderr); err != nil {
		return err
	}
	query := url.Values{}
	if p.After != 0 {
		query.Set("after", strconv.FormatInt(p.After, 10))
	}
	query.Set("limit", strconv.Itoa(p.Limit))
	path := "/v1/process/runs/" + url.PathEscape(runID) + "/events"
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var response struct {
		Events []processRunEventJSON `json:"events"`
		Next   int64                 `json:"next"`
	}
	if err := agentwire.DaemonRequest(http.MethodGet, path, nil, &response,
		agentwire.DaemonOpts{AskHuman: ask, RetryOutput: stderr}); err != nil {
		return err
	}
	if p.JSON {
		return json.NewEncoder(stdout).Encode(response)
	}
	if p.JSONLines {
		encoder := json.NewEncoder(stdout)
		for i := range response.Events {
			if err := encoder.Encode(response.Events[i]); err != nil {
				return err
			}
		}
		return nil
	}
	if len(response.Events) == 0 {
		if p.After == 0 {
			fmt.Fprintf(stdout, "No evidence recorded for process run %s.\n", runID)
		} else {
			fmt.Fprintf(stdout, "No evidence after sequence %d for process run %s.\n", p.After, runID)
		}
		return nil
	}
	tw := newTable(stdout)
	if p.PayloadBytes == 0 {
		fmt.Fprintln(tw, "SEQ\tTIME\tNODE\tKIND\tACTOR")
	} else {
		fmt.Fprintln(tw, "SEQ\tTIME\tNODE\tKIND\tACTOR\tPAYLOAD")
	}
	for _, event := range response.Events {
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s",
			event.Sequence, formatTime(event.OccurredAt), displayProcessEventField(event.NodeID),
			event.Kind, displayProcessEventField(event.Actor))
		if p.PayloadBytes > 0 {
			fmt.Fprintf(tw, "\t%s", formatProcessEventPayload(event.Payload, p.PayloadBytes))
		}
		fmt.Fprintln(tw)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if response.Next != 0 {
		fmt.Fprintf(stdout, "next=%d\n", response.Next)
	}
	return nil
}

func displayProcessEventField(value string) string {
	if value == "" {
		return "-"
	}
	return value
}

func formatProcessEventPayload(payload json.RawMessage, maxBytes int) string {
	var compact bytes.Buffer
	if err := json.Compact(&compact, payload); err != nil {
		return "<invalid JSON>"
	}
	value := compact.String()
	if len(value) <= maxBytes {
		return value
	}
	ellipsis := "..."
	if maxBytes < len(ellipsis) {
		ellipsis = ellipsis[:maxBytes]
	}
	cut := maxBytes - len(ellipsis)
	for cut > 0 && !utf8.ValidString(value[:cut]) {
		cut--
	}
	return value[:cut] + ellipsis
}

func processReconcileCmd() *cobra.Command {
	return processRunReadCmd("reconcile", "Inspect whether a run needs explicit reconciliation", true)
}

func processRunReadCmd(use, short string, reconcileOnly bool) *cobra.Command {
	return boa.CmdT[processRunIDParams]{
		Use: use, Short: short, ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *processRunIDParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *processRunIDParams, _ *cobra.Command, _ []string) {
			exitProcessRuntime(runProcessShow(p.RunID, p.AskHuman, reconcileOnly, false, os.Stdout, os.Stderr), os.Stderr)
		},
	}.ToCobra()
}

func runProcessShow(runID, askHuman string, reconcileOnly, jsonOutput bool, stdout, stderr io.Writer) error {
	ask, err := agent.ParseAskHuman(askHuman)
	if err != nil {
		return err
	}
	if err := requireProcessRuntime(stderr); err != nil {
		return err
	}
	run, err := fetchProcessRun(runID, ask, stderr)
	if err != nil {
		return err
	}
	if jsonOutput {
		return json.NewEncoder(stdout).Encode(run)
	}
	if reconcileOnly && !run.NeedsReconcile {
		fmt.Fprintf(stdout, "Process run %s does not need reconciliation (action=%s).\n", run.ID, run.Action)
		return nil
	}
	printProcessRun(stdout, run)
	return nil
}

func processPauseCmd() *cobra.Command {
	return boa.CmdT[processRunMutationParams]{
		Use: "pause", Short: "Pause a process run: no new agent turns or program commands until resumed",
		Long: "Holds a run. Attempts already in flight finish and are recorded, and human inputs " +
			"(decisions, reports) are still accepted, but nothing new is dispatched until " +
			"`tclaude process resume` releases it.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *processRunMutationParams, _ *cobra.Command, _ []string) {
			exitProcessRuntime(runProcessMutation(p, "/pause", nil, os.Stdout, os.Stderr), os.Stderr)
		},
	}.ToCobra()
}

func processResumeCmd() *cobra.Command {
	return boa.CmdT[processRunMutationParams]{
		Use: "resume", Short: "Resume a paused process run, or tick one runnable run",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *processRunMutationParams, _ *cobra.Command, _ []string) {
			exitProcessRuntime(runProcessMutation(p, "/resume", nil, os.Stdout, os.Stderr), os.Stderr)
		},
	}.ToCobra()
}

func processReissueCmd() *cobra.Command {
	return boa.CmdT[processReissueParams]{
		Use:   "reissue",
		Short: "Explicitly reissue a cold outstanding program command",
		Long: "Records an explicit operator retry for one outstanding command. " +
			"A run can hold several at once, so --node is required unless exactly one command needs reconciliation.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *processReissueParams, _ *cobra.Command, _ []string) {
			request := map[string]any{}
			if node := strings.TrimSpace(p.Node); node != "" {
				request["nodeId"] = node
			}
			exitProcessRuntime(runProcessMutation(&processRunMutationParams{
				RunID: p.RunID, AskHuman: p.AskHuman,
			}, "/reissue", request, os.Stdout, os.Stderr), os.Stderr)
		},
	}.ToCobra()
}

type processRunMutationParams struct {
	RunID    string `pos:"true" help:"Process run id"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout"`
	Remote   string `long:"remote" optional:"true" help:"Act on a run of a trusted peer node instead (label or instance id); needs its process.runs.manage grant to this node, and the run must execute no host programs and spawn no performers there (assign then takes an agt_ id)"`
}

type processReissueParams struct {
	RunID    string `pos:"true" help:"Process run id"`
	Node     string `long:"node" optional:"true" help:"Node id of the outstanding command to reissue; required when more than one needs reconciliation"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout"`
}

func runProcessMutation(p *processRunMutationParams, suffix string, request map[string]any, stdout, stderr io.Writer) error {
	if err := requireProcessRuntime(stderr); err != nil {
		return err
	}
	ask, err := agent.ParseAskHuman(p.AskHuman)
	if err != nil {
		return err
	}
	if request == nil {
		request = map[string]any{}
	}
	var response struct {
		Started  bool           `json:"started"`
		Changed  bool           `json:"changed"`
		Unpaused bool           `json:"unpaused"`
		Run      processRunJSON `json:"run"`
	}
	path := "/v1/process/runs/" + url.PathEscape(strings.TrimSpace(p.RunID)) + suffix
	if err := processRequest(p.Remote, http.MethodPost, path, request, &response,
		agentwire.DaemonOpts{AskHuman: ask, RetryOutput: stderr}); err != nil {
		return err
	}
	printProcessRemoteBanner(stdout, p.Remote)
	switch {
	case suffix == "/pause" && response.Changed:
		fmt.Fprintf(stdout, "Process run %s: paused\n", response.Run.ID)
	case suffix == "/pause":
		fmt.Fprintf(stdout, "Process run %s: already paused\n", response.Run.ID)
	case response.Unpaused:
		fmt.Fprintf(stdout, "Process run %s: unpaused, started=%t\n", response.Run.ID, response.Started)
	default:
		fmt.Fprintf(stdout, "Process run %s: started=%t\n", response.Run.ID, response.Started)
	}
	printProcessRun(stdout, &response.Run)
	return nil
}

type processRecordOutcomeParams struct {
	RunID    string `pos:"true" help:"Process run id"`
	Node     string `long:"node" optional:"true" help:"Node id of the outstanding command; required when more than one needs reconciliation"`
	Outcome  string `long:"outcome" help:"Operator-supplied outcome: succeeded or failed"`
	ExitCode int    `long:"exit-code" optional:"true" help:"Observed program exit code"`
	Error    string `long:"error" optional:"true" help:"Observed failure text"`
	Note     string `long:"note" optional:"true" help:"Operator reconciliation note"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout"`
}

func processRecordOutcomeCmd() *cobra.Command {
	return boa.CmdT[processRecordOutcomeParams]{
		Use:         "record-outcome",
		Short:       "Record an operator-supplied outcome for a cold outstanding command",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *processRecordOutcomeParams, _ *cobra.Command, _ []string) {
			exitProcessRuntime(runProcessRecordOutcome(p, os.Stdout, os.Stderr), os.Stderr)
		},
	}.ToCobra()
}

func runProcessRecordOutcome(p *processRecordOutcomeParams, stdout, stderr io.Writer) error {
	if err := requireProcessRuntime(stderr); err != nil {
		return err
	}
	outcome := engine.ProgramOutcome(strings.TrimSpace(p.Outcome))
	if outcome != engine.ProgramSucceeded && outcome != engine.ProgramFailed {
		return fmt.Errorf("--outcome must be succeeded or failed")
	}
	ask, err := agent.ParseAskHuman(p.AskHuman)
	if err != nil {
		return err
	}
	request := struct {
		NodeID   string                `json:"nodeId,omitempty"`
		Outcome  engine.ProgramOutcome `json:"outcome"`
		ExitCode int                   `json:"exitCode"`
		Error    string                `json:"error,omitempty"`
		Note     string                `json:"note,omitempty"`
	}{NodeID: strings.TrimSpace(p.Node), Outcome: outcome, ExitCode: p.ExitCode, Error: p.Error, Note: p.Note}
	var response struct {
		Started bool           `json:"started"`
		Run     processRunJSON `json:"run"`
	}
	path := "/v1/process/runs/" + url.PathEscape(strings.TrimSpace(p.RunID)) + "/record-outcome"
	if err := agentwire.DaemonRequest(http.MethodPost, path, request, &response,
		agentwire.DaemonOpts{AskHuman: ask, RetryOutput: stderr}); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Recorded outcome for process run %s.\n", response.Run.ID)
	printProcessRun(stdout, &response.Run)
	return nil
}

type processDecideParams struct {
	RunID    string   `pos:"true" help:"Process run id"`
	Node     string   `long:"node" help:"Awaited decision node id, or an open step a person performs"`
	Verdict  string   `long:"verdict" help:"Authored outcome label to select; for a person's step, the choice to finish it with (done or failed unless the step names its own)"`
	Evidence string   `long:"evidence" optional:"true" help:"Human-facing evidence recorded with the decision; for a person's step, the note (and the reason, when it fails)"`
	Output   []string `long:"output" optional:"true" help:"For a person's step: an output it asks for, as name=value; repeat for each. With one output, --evidence stands in for it"`
	Attempt  int      `long:"attempt" optional:"true" help:"Exact decision window from tclaude process show: a plan-approval gate's, or a loop decision's from round two on; omitted, a loop decision takes its current window"`
	AskHuman string   `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout"`
	// attemptSet records that --attempt was given, so --attempt 0 pins a
	// loop decision's first window instead of meaning "current".
	attemptSet bool
	Remote     string `long:"remote" optional:"true" help:"Act on a run of a trusted peer node instead (label or instance id); needs its process.runs.manage grant to this node, and the run must execute no host programs and spawn no performers there (assign then takes an agt_ id)"`
}

func processDecideCmd() *cobra.Command {
	return boa.CmdT[processDecideParams]{
		Use:   "decide",
		Short: "Record a manual verdict for the run's awaited decision node",
		Long: "Selects exactly one authored outcome edge of the awaited decision node and closes every alternative. " +
			"A compound's plan-approval gate is decided the same way, with approve readying the do stage and rework " +
			"sending the plan back for one more run; because that window reopens, its verdict must also name the exact " +
			"--attempt tclaude process show reports. A decision in a bounded loop reopens every round; --attempt pins the " +
			"verdict to one round's window. Duplicate, stale, wrong-node, and wrong-attempt input is refused. " +
			"It also finishes an open step a person performs: --verdict is the choice it is finished with, --output " +
			"fills in what it asks for, and a failing choice fails the step like a failed agent report.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *processDecideParams, cmd *cobra.Command, _ []string) {
			p.attemptSet = cmd.Flags().Changed("attempt")
			exitProcessRuntime(runProcessDecide(p, os.Stdout, os.Stderr), os.Stderr)
		},
	}.ToCobra()
}

func runProcessDecide(p *processDecideParams, stdout, stderr io.Writer) error {
	if err := requireProcessRuntime(stderr); err != nil {
		return err
	}
	node := strings.TrimSpace(p.Node)
	if node == "" {
		return fmt.Errorf("--node is required")
	}
	if p.Verdict == "" {
		return fmt.Errorf("--verdict is required")
	}
	ask, err := agent.ParseAskHuman(p.AskHuman)
	if err != nil {
		return err
	}
	outputs, err := parseProcessReportOutputs(p.Output)
	if err != nil {
		return err
	}
	request := struct {
		NodeID   string            `json:"nodeId"`
		Verdict  string            `json:"verdict"`
		Evidence string            `json:"evidence,omitempty"`
		Attempt  *int              `json:"attempt,omitempty"`
		Outputs  map[string]string `json:"outputs,omitempty"`
	}{NodeID: node, Verdict: p.Verdict, Evidence: p.Evidence, Outputs: outputs}
	if p.attemptSet || p.Attempt != 0 {
		attempt := p.Attempt
		request.Attempt = &attempt
	}
	var response struct {
		Started bool           `json:"started"`
		Run     processRunJSON `json:"run"`
	}
	path := "/v1/process/runs/" + url.PathEscape(strings.TrimSpace(p.RunID)) + "/decide"
	if err := processRequest(p.Remote, http.MethodPost, path, request, &response,
		agentwire.DaemonOpts{AskHuman: ask, RetryOutput: stderr}); err != nil {
		return err
	}
	printProcessRemoteBanner(stdout, p.Remote)
	fmt.Fprintf(stdout, "Recorded decision %q for process run %s.\n", p.Verdict, response.Run.ID)
	printProcessRun(stdout, &response.Run)
	return nil
}

type processResolveBlockedParams struct {
	RunID    string `pos:"true" help:"Process run id"`
	Node     string `long:"node" help:"Blocked node id"`
	Attempt  int    `long:"attempt" help:"Exact attempt the node is blocked at, from tclaude process show"`
	Action   string `long:"action" help:"retry, skip, or cancel"`
	Note     string `long:"note" optional:"true" help:"Note recorded with the resolution; with retry it is also handed to the step's performer with the retried attempt (an answer to the park reason, say)"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout"`
	Remote   string `long:"remote" optional:"true" help:"Act on a run of a trusted peer node instead (label or instance id); needs its process.runs.manage grant to this node, and the run must execute no host programs and spawn no performers there (assign then takes an agt_ id)"`
}

func processResolveBlockedCmd() *cobra.Command {
	return boa.CmdT[processResolveBlockedParams]{
		Use:   "resolve-blocked",
		Short: "Retry, skip, or cancel a branch parked by an exhausted retry budget",
		Long: "Resolves one blocked branch, bound to the exact node and attempt tclaude process show reports. " +
			"retry opens one fresh authored-size attempt window without reusing an attempt number; " +
			"skip settles the task through its authored route and activates downstream work; " +
			"cancel gives up on the run, which drains its in-flight programs and finishes canceled. " +
			"Duplicate, stale, wrong-node, and wrong-attempt input is refused.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *processResolveBlockedParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Action).SetAlternatives(processResolutionActions)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *processResolveBlockedParams, _ *cobra.Command, _ []string) {
			exitProcessRuntime(runProcessResolveBlocked(p, os.Stdout, os.Stderr), os.Stderr)
		},
	}.ToCobra()
}

var processResolutionActions = []string{
	string(engine.ResolveRetry), string(engine.ResolveSkip), string(engine.ResolveCancel),
}

// runProcessResolveBlocked validates in the same order the other run verbs do:
// the daemon requirement first, then this command's own arguments, so a
// malformed invocation never depends on whether agentd happens to be up.
func runProcessResolveBlocked(p *processResolveBlockedParams, stdout, stderr io.Writer) error {
	if err := requireProcessRuntime(stderr); err != nil {
		return err
	}
	node := strings.TrimSpace(p.Node)
	if node == "" {
		return fmt.Errorf("--node is required")
	}
	if p.Attempt < 1 {
		return fmt.Errorf("--attempt must be the exact attempt the node is blocked at")
	}
	action := engine.ResolutionAction(strings.TrimSpace(p.Action))
	if !slices.Contains(processResolutionActions, string(action)) {
		return fmt.Errorf("--action must be %s", strings.Join(processResolutionActions, ", "))
	}
	ask, err := agent.ParseAskHuman(p.AskHuman)
	if err != nil {
		return err
	}
	request := struct {
		NodeID  string                  `json:"nodeId"`
		Attempt int                     `json:"attempt"`
		Action  engine.ResolutionAction `json:"action"`
		Note    string                  `json:"note,omitempty"`
	}{NodeID: node, Attempt: p.Attempt, Action: action, Note: p.Note}
	var response struct {
		Started bool           `json:"started"`
		Run     processRunJSON `json:"run"`
	}
	path := "/v1/process/runs/" + url.PathEscape(strings.TrimSpace(p.RunID)) + "/resolve-blocked"
	if err := processRequest(p.Remote, http.MethodPost, path, request, &response,
		agentwire.DaemonOpts{AskHuman: ask, RetryOutput: stderr}); err != nil {
		return err
	}
	printProcessRemoteBanner(stdout, p.Remote)
	fmt.Fprintf(stdout, "Resolved blocked node %s attempt %d with %s for process run %s.\n",
		node, p.Attempt, action, response.Run.ID)
	printProcessRun(stdout, &response.Run)
	return nil
}

// runProcessShowRemote shows one run of a peer node, as that node reports it.
func runProcessShowRemote(p *processShowParams, stdout, stderr io.Writer) error {
	ask, err := agent.ParseAskHuman(p.AskHuman)
	if err != nil {
		return err
	}
	if err := requireProcessRuntime(stderr); err != nil {
		return err
	}
	runID := strings.TrimSpace(p.RunID)
	if runID == "" {
		return fmt.Errorf("run id is required")
	}
	var run processRunJSON
	if err := processRequest(p.Remote, http.MethodGet, "/v1/process/runs/"+url.PathEscape(runID), nil, &run,
		agentwire.DaemonOpts{AskHuman: ask, RetryOutput: stderr}); err != nil {
		return err
	}
	if p.JSON {
		return json.NewEncoder(stdout).Encode(struct {
			*processRunJSON
			Remote processRemoteMarker `json:"remote"`
		}{&run, processRemoteMarker{Target: proto.SafeName(p.Remote, false), Untrusted: true}})
	}
	printProcessRemoteBanner(stdout, p.Remote)
	printProcessRun(stdout, &run)
	return nil
}

func fetchProcessRun(runID string, askHuman time.Duration, stderr io.Writer) (*processRunJSON, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return nil, fmt.Errorf("run id is required")
	}
	var run processRunJSON
	if err := agentwire.DaemonRequest(http.MethodGet, "/v1/process/runs/"+url.PathEscape(runID), nil, &run,
		agentwire.DaemonOpts{AskHuman: askHuman, RetryOutput: stderr}); err != nil {
		return nil, err
	}
	return &run, nil
}

// completeAskHumanDurations mirrors the agent command completion hints. The
// flag accepts any valid duration, so these are suggestions rather than a
// strict allow-list.
func completeAskHumanDurations(_ *cobra.Command, _ []string, toComplete string) []string {
	suggestions := []string{"15s", "30s", "60s", "2m", "5m"}
	var matches []string
	for _, suggestion := range suggestions {
		if strings.HasPrefix(suggestion, toComplete) {
			matches = append(matches, suggestion)
		}
	}
	return matches
}

func parseProcessParams(values []string) (map[string]string, error) {
	params := make(map[string]string, len(values))
	for _, value := range values {
		key, param, ok := strings.Cut(value, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			return nil, fmt.Errorf("--param %q must be key=value", value)
		}
		if _, exists := params[key]; exists {
			return nil, fmt.Errorf("--param repeats key %q", key)
		}
		params[key] = param
	}
	return params, nil
}

// requireProcessRuntime is the precondition for every daemon-owned process
// command: that agentd is reachable.
func requireProcessRuntime(stderr io.Writer) error {
	if agent.RequireDaemonOrExit(stderr) != 0 {
		return errProcessDaemonAlreadyReported
	}
	return nil
}

// printProcessRun renders the run's header plus both plural outboxes. A run
// under bounded concurrency can hold several commands and several awaited
// decisions at once, and each of them is separately addressable, so each gets
// its own row rather than one line standing in for all of them.
func printProcessRun(out io.Writer, run *processRunJSON) {
	fmt.Fprintf(out, "id=%s\ntemplate=%s\nstatus=%s\naction=%s\nstateVersion=%d\nscope=%s\n",
		run.ID, run.TemplateRef, run.Status, run.Action, run.StateVersion, run.Scope)
	if run.Scope.Owner != "" {
		fmt.Fprintf(out, "owner=%s\n", run.Scope.Owner)
	}
	if run.Scope.Task != "" {
		fmt.Fprintf(out, "task=%s %s\n", run.Scope.Task, displayProcessEventField(run.Scope.TaskTitle))
	}
	if run.Paused != nil {
		fmt.Fprintf(out, "paused=%s by %s\n", run.Paused.At.Format(time.RFC3339), displayProcessEventField(run.Paused.By))
	}
	if run.NeedsReconcile {
		fmt.Fprintln(out, "needsReconcile=true")
	}
	if run.Failure != nil {
		// The step that failed the run, with nothing authored to handle it.
		fmt.Fprintf(out, "failed=%s (attempt %d): %s\n", displayProcessEventField(run.Failure.NodeID), run.Failure.Attempt,
			displayProcessEventField(run.Failure.Reason))
	}
	printProcessRunOversight(out, run)
	if len(run.Commands) > 0 {
		fmt.Fprintln(out, "commands:")
		tw := newTable(out)
		fmt.Fprintln(tw, "NODE\tSTATE\tPROFILE\tPROGRAM\tCOMMAND")
		for _, command := range run.Commands {
			program := command.Program
			switch command.Kind {
			case engine.CommandAgent:
				program = command.performerLabel()
			case engine.CommandWait:
				program = command.Wait.label()
			}
			if command.Kind == engine.CommandHuman {
				program = "a person (operator)"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", command.NodeID, command.State,
				displayProcessEventField(command.Profile), displayProcessEventField(program), command.CommandID)
		}
		_ = tw.Flush()
		for _, command := range run.Commands {
			if command.Performer != nil && command.Performer.WaitReason != "" {
				fmt.Fprintf(out, "%s waits: %s\n", command.NodeID, displayProcessEventField(command.Performer.WaitReason))
			}
			if command.Kind == engine.CommandWait || (command.Wait != nil && command.Wait.Checking) {
				fmt.Fprintf(out, "%s waits: %s\n", command.NodeID, command.Wait.status(time.Now()))
			}
		}
	}
	if len(run.Blocked) > 0 {
		fmt.Fprintln(out, "blocked:")
		tw := newTable(out)
		fmt.Fprintln(tw, "NODE\tATTEMPT\tREASON")
		for _, blocked := range run.Blocked {
			fmt.Fprintf(tw, "%s\t%d\t%s\n", blocked.NodeID, blocked.Attempt,
				displayProcessEventField(blocked.Reason))
		}
		_ = tw.Flush()
	}
	if len(run.Gates) > 0 {
		fmt.Fprintln(out, "gates:")
		tw := newTable(out)
		fmt.Fprintln(tw, "NODE\tTALLY")
		for _, gate := range run.Gates {
			fmt.Fprintf(tw, "%s\t%s\n", gate.NodeID, displayProcessEventField(gate.Summary))
		}
		_ = tw.Flush()
	}
	if len(run.AwaitingDecisions) > 0 {
		fmt.Fprintln(out, "awaitingDecisions:")
		tw := newTable(out)
		fmt.Fprintln(tw, "NODE\tKIND\tVERDICTS\tOUTPUTS")
		for _, decision := range run.AwaitingDecisions {
			kind := decision.Kind
			if kind == "" {
				kind = "decision"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", decision.NodeID, kind, strings.Join(decision.Verdicts, ", "),
				displayProcessEventField(strings.Join(decision.Outputs, ", ")))
		}
		_ = tw.Flush()
		for _, decision := range run.AwaitingDecisions {
			if text := strings.TrimSpace(decision.Ask); text != "" {
				fmt.Fprintf(out, "%s asks: %s\n", decision.NodeID, displayProcessEventField(text))
			}
			if text := strings.TrimSpace(decision.Prompt); text != "" {
				fmt.Fprintf(out, "%s instructions: %s\n", decision.NodeID, displayProcessEventField(text))
			}
		}
	}
	printProcessRunNextSteps(out, run)
}

// printProcessRunNextSteps names the exact command the operator would run next.
// With more than one candidate the selector is mandatory, so the hint carries
// it rather than suggesting an invocation that would be refused as ambiguous.
func printProcessRunNextSteps(out io.Writer, run *processRunJSON) {
	var ambiguous []string
	for _, command := range run.Commands {
		if command.State == processCommandNeedsReconcile {
			ambiguous = append(ambiguous, command.NodeID)
		}
	}
	switch {
	case len(ambiguous) == 1:
		fmt.Fprintf(out, "Next: tclaude process reissue %s; tclaude process record-outcome %s --outcome <succeeded|failed>\n",
			run.ID, run.ID)
	case len(ambiguous) > 1:
		fmt.Fprintf(out, "Next: name one of %s, for example tclaude process reissue %s --node %s\n",
			strings.Join(ambiguous, ", "), run.ID, ambiguous[0])
	}
	// A recurring approval window is part of the decision's identity, so its hint
	// carries the exact one rather than an invocation the daemon would refuse as
	// stale. An authored decision opens once, reports zero, and keeps the command
	// it has always had.
	for _, decision := range run.AwaitingDecisions {
		if decision.Kind == "task" {
			// A person's step takes its open attempt; only its outputs need naming.
			hint := ""
			for _, name := range decision.Outputs {
				hint += " --output " + name + "=<value>"
			}
			fmt.Fprintf(out, "Next: tclaude process decide %s --node %s --verdict <%s>%s\n",
				run.ID, decision.NodeID, strings.Join(decision.Verdicts, "|"), hint)
			continue
		}
		if decision.Attempt > 0 {
			fmt.Fprintf(out, "Next: tclaude process decide %s --node %s --attempt %d --verdict <verdict>\n",
				run.ID, decision.NodeID, decision.Attempt)
			continue
		}
		fmt.Fprintf(out, "Next: tclaude process decide %s --node %s --verdict <verdict>\n",
			run.ID, decision.NodeID)
	}
	// The attempt is part of the blocked identity, so the hint carries the exact
	// one rather than an invocation the daemon would refuse as stale.
	for _, command := range run.Commands {
		if command.Kind == engine.CommandWait {
			fmt.Fprintf(out, "Next (to stop waiting now): tclaude process skip-wait %s --node %s\n", run.ID, command.NodeID)
		}
	}
	for _, blocked := range run.Blocked {
		fmt.Fprintf(out, "Next: tclaude process resolve-blocked %s --node %s --attempt %d --action <%s>\n",
			run.ID, blocked.NodeID, blocked.Attempt, strings.Join(processResolutionActions, "|"))
	}
	printProcessRunOversightNextSteps(out, run)
}

func exitProcessRuntime(err error, stderr io.Writer) {
	if err == nil {
		return
	}
	if !errors.Is(err, errProcessDaemonAlreadyReported) {
		fmt.Fprintf(stderr, "Error: %v\n", err)
	}
	os.Exit(1)
}

type processRescopeParams struct {
	RunID string `pos:"true" help:"Process run id"`
	Group string `long:"group" optional:"true" help:"Re-bind to this group (name or id); also promotes an agent-scoped run to a group its agent belongs to"`
	Agent string `long:"agent" optional:"true" help:"Re-bind an orphaned run to this agent"`
	None  bool   `long:"none" optional:"true" help:"Unbind an orphaned run (scope none)"`
}

func processRescopeCmd() *cobra.Command {
	return boa.CmdT[processRescopeParams]{
		Use:   "rescope",
		Short: "Explicitly re-scope an orphaned run, or promote an agent-scoped run to a group (human only)",
		Long: "A run whose bound group or agent is gone pauses as orphaned and is never re-scoped silently. " +
			"Name exactly one of --group, --agent or --none to re-bind it. On a bound agent-scoped run, --group promotes it " +
			"to a group the agent belongs to.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *processRescopeParams, _ *cobra.Command, _ []string) {
			exitProcessRuntime(runProcessRescope(p, os.Stdout, os.Stderr), os.Stderr)
		},
	}.ToCobra()
}

type processAssignParams struct {
	RunID    string `pos:"true" help:"Process run id"`
	Node     string `long:"node" help:"Agent node whose outstanding attempt to reassign"`
	Agent    string `long:"agent" help:"New performer: agent name, agent id, or conv id"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout"`
	Remote   string `long:"remote" optional:"true" help:"Act on a run of a trusted peer node instead (label or instance id); needs its process.runs.manage grant to this node, and the run must execute no host programs and spawn no performers there (assign then takes an agt_ id)"`
}

func processAssignCmd() *cobra.Command {
	return boa.CmdT[processAssignParams]{
		Use:   "assign",
		Short: "Hand an agent node's outstanding attempt to a named performer",
		Long: "Reassigns the node's current, not yet reported agent attempt. The new performer receives the node " +
			"prompt in its inbox and is the only agent that may report it; a previous performer is told to stop. " +
			"The performer must fit the run's scope: a member of a group run, the bound agent of an agent run, " +
			"or an agent the run owner shares a group with for an unscoped run.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *processAssignParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *processAssignParams, _ *cobra.Command, _ []string) {
			exitProcessRuntime(runProcessAssign(p, os.Stdout, os.Stderr), os.Stderr)
		},
	}.ToCobra()
}

func runProcessRescope(p *processRescopeParams, stdout, stderr io.Writer) error {
	if err := requireProcessRuntime(stderr); err != nil {
		return err
	}
	request := map[string]any{}
	if group := strings.TrimSpace(p.Group); group != "" {
		request["group"] = group
	}
	if bound := strings.TrimSpace(p.Agent); bound != "" {
		request["agent"] = bound
	}
	if p.None {
		request["none"] = true
	}
	if len(request) != 1 {
		return fmt.Errorf("name exactly one of --group, --agent or --none")
	}
	var run processRunJSON
	path := "/v1/process/runs/" + url.PathEscape(strings.TrimSpace(p.RunID)) + "/rescope"
	if err := agentwire.DaemonRequest(http.MethodPost, path, request, &run,
		agentwire.DaemonOpts{RetryOutput: stderr}); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Re-scoped process run %s\n", run.ID)
	printProcessRun(stdout, &run)
	return nil
}

func runProcessAssign(p *processAssignParams, stdout, stderr io.Writer) error {
	if err := requireProcessRuntime(stderr); err != nil {
		return err
	}
	node := strings.TrimSpace(p.Node)
	if node == "" {
		return fmt.Errorf("--node is required")
	}
	if strings.TrimSpace(p.Agent) == "" {
		return fmt.Errorf("--agent is required")
	}
	ask, err := agent.ParseAskHuman(p.AskHuman)
	if err != nil {
		return err
	}
	request := struct {
		Agent string `json:"agent"`
	}{Agent: strings.TrimSpace(p.Agent)}
	var response struct {
		Attempt int            `json:"attempt"`
		AgentID string         `json:"agentId"`
		Run     processRunJSON `json:"run"`
	}
	path := "/v1/process/runs/" + url.PathEscape(strings.TrimSpace(p.RunID)) + "/nodes/" + url.PathEscape(node) + "/assign"
	if err := processRequest(p.Remote, http.MethodPost, path, request, &response,
		agentwire.DaemonOpts{AskHuman: ask, RetryOutput: stderr}); err != nil {
		return err
	}
	printProcessRemoteBanner(stdout, p.Remote)
	fmt.Fprintf(stdout, "Assigned node %s (attempt %d) of process run %s to %s.\n", node, response.Attempt, response.Run.ID, response.AgentID)
	printProcessRun(stdout, &response.Run)
	return nil
}
