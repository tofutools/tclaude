package agent

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/common"
)

// `tclaude agent cron` — recurring scheduled jobs.
//
// v1 verbs: ls, add, rm. Edit/enable-disable/run-now are follow-up
// slices. Permissions: self.schedule (default-granted) for own jobs,
// agent.schedule for cross-agent, group-owner-of-target for the
// manager pattern.

func cronCmd() *cobra.Command {
	return boa.CmdT[struct{}]{
		Use:         "cron",
		Short:       "Manage recurring scheduled jobs (the agentd cron scheduler)",
		Long:        "List, add, and remove agent_cron_jobs. The daemon's scheduler ticks every 30s. By default a due tick is delivered only to targets that are online at fire time; --queue-when-offline opts a job into durable inbox delivery. A job may target a single conv or, via --target group:NAME, multicast to every current member of a group.",
		ParamEnrich: common.DefaultParamEnricher(),
		SubCmds: []*cobra.Command{
			cronLsCmd(),
			cronAddCmd(),
			cronEditCmd(),
			cronRmCmd(),
			cronLogsCmd(),
			cronEnableCmd(),
			cronDisableCmd(),
			cronRunNowCmd(),
		},
	}.ToCobra()
}

type cronJobJSON struct {
	ID                         int64          `json:"id"`
	Name                       string         `json:"name,omitempty"`
	OwnerAgent                 string         `json:"owner_agent,omitempty"`
	OwnerConv                  string         `json:"owner_conv"`
	OwnerPeer                  string         `json:"owner_peer,omitempty"`
	OwnerPeerAgent             string         `json:"owner_peer_agent,omitempty"`
	TargetKind                 string         `json:"target_kind"`
	TargetAgent                string         `json:"target_agent,omitempty"`
	TargetConv                 string         `json:"target_conv"`
	GroupID                    int64          `json:"group_id,omitempty"`
	GroupName                  string         `json:"group_name,omitempty"`
	TargetRole                 string         `json:"target_role,omitempty"`
	IntervalSeconds            int64          `json:"interval_seconds"`
	CronExpr                   string         `json:"cron_expr,omitempty"`
	BodyWheelID                string         `json:"body_wheel_id,omitempty"`
	BodyWheelName              string         `json:"body_wheel_name,omitempty"`
	Subject                    string         `json:"subject,omitempty"`
	Body                       string         `json:"body"`
	ActionKind                 string         `json:"action_kind"`
	SpawnProfile               string         `json:"spawn_profile,omitempty"`
	SpawnRoleRefs              []string       `json:"spawn_roles,omitempty"`
	SpawnNameTemplate          string         `json:"spawn_name_template,omitempty"`
	SpawnInstructionTemplate   string         `json:"spawn_instruction_template,omitempty"`
	SpawnConcurrencyPolicy     string         `json:"spawn_concurrency_policy,omitempty"`
	SpawnMaxLiveWorkers        int            `json:"spawn_max_live_workers,omitempty"`
	SpawnWorkerDeadlineSeconds int64          `json:"spawn_worker_deadline_seconds,omitempty"`
	Enabled                    bool           `json:"enabled"`
	RunImmediately             bool           `json:"run_immediately"`
	QueueWhenOffline           bool           `json:"queue_when_offline"`
	DisabledReason             string         `json:"disabled_reason,omitempty"`
	MadeBy                     *db.MadeByView `json:"made_by,omitempty"`
	CreatedAt                  string         `json:"created_at,omitempty"`
	LastRunAt                  string         `json:"last_run_at,omitempty"`
	LastRunStatus              string         `json:"last_run_status,omitempty"`
	Warnings                   []string       `json:"warnings,omitempty"`
}

// ---- ls ----

type cronLsParams struct {
	Remote string `long:"remote" optional:"true" help:"List a linked node's cron jobs instead: those in reach of the grants it gave this node (groups.messages.schedule, groups.members.schedule). Its answer is remote content."`
}

func cronLsCmd() *cobra.Command {
	return boa.CmdT[cronLsParams]{
		Use:         "ls",
		Short:       "List scheduled cron jobs visible to this caller",
		Long:        "Returns all jobs the caller can see: humans see everything, agents see jobs they own, jobs targeting them, and jobs targeting any conv in a group they own.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *cronLsParams, _ *cobra.Command, _ []string) {
			os.Exit(runCronLs(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runCronLs(p *cronLsParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var resp struct {
		Jobs []cronJobJSON `json:"jobs"`
	}
	if err := remoteRequest(p.Remote, http.MethodGet, "/v1/cron", nil, &resp); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	printRemoteScheduleBanner(stdout, p.Remote, "cron jobs")
	if len(resp.Jobs) == 0 {
		fmt.Fprintln(stdout, "(no scheduled cron jobs)")
		return rcOK
	}
	fmt.Fprintf(stdout, "%-4s  %-14s  %-8s  %-9s  %-9s  %-8s  %-16s  %-15s  %s\n",
		"ID", "SCHEDULE", "ACTION", "ENABLED", "IMMEDIATE", "OFFLINE", "TARGET", "LAST", "NAME / BODY")
	fmt.Fprintln(stdout, strings.Repeat("─", 112))
	for _, j := range resp.Jobs {
		interval := cronScheduleLabel(j)
		enabled := "yes"
		if !j.Enabled {
			enabled = "no"
		}
		immediate := "no"
		if j.RunImmediately {
			immediate = "yes"
		}
		offline := "discard"
		if j.QueueWhenOffline {
			offline = "queue"
		}
		last := j.LastRunStatus
		if j.LastRunAt != "" && last == "" {
			last = "?"
		}
		if last == "" {
			last = "(never)"
		}
		desc := j.Name
		if desc == "" {
			desc = truncate(j.Body, 40)
		}
		action := j.ActionKind
		if action == "" {
			action = "message"
		}
		fmt.Fprintf(stdout, "%-4d  %-14s  %-8s  %-9s  %-9s  %-8s  %-16s  %-15s  %s\n",
			j.ID, interval, action, enabled, immediate, offline, cronTargetLabel(j), last, desc)
	}
	return rcOK
}

// cronScheduleLabel renders a job's schedule for the ls SCHEDULE column:
// the cron expression verbatim for an expression job, else the interval
// as a Go duration ("10m0s").
func cronScheduleLabel(j cronJobJSON) string {
	if j.CronExpr != "" {
		return j.CronExpr
	}
	return (time.Duration(j.IntervalSeconds) * time.Second).String()
}

// cronTargetLabel renders a job's target for the ls TARGET column:
// "group:<name>" (falling back to "group:#<id>") for a group-target
// job, else the target actor's short stable agent_id (falling back to
// the conv-id prefix for a target that isn't an enrolled agent).
func cronTargetLabel(j cronJobJSON) string {
	if j.TargetKind == "group" {
		label := "group:" + j.GroupName
		if j.GroupName == "" {
			label = "group:#" + strconv.FormatInt(j.GroupID, 10)
		}
		// A role filter (JOH-244) narrows the fan-out to matching members.
		if j.TargetRole != "" {
			label += " (role: " + j.TargetRole + ")"
		}
		return label
	}
	return shortAgentID(j.TargetAgent, j.TargetConv)
}

// ---- add ----

type cronAddParams struct {
	Action            string   `long:"action" optional:"true" help:"Action per tick: message (default) or spawn."`
	Target            string   `long:"target" optional:"true" help:"Selector for the conv that receives the cron message, or group:NAME to multicast to every member of a group. Defaults to self when omitted."`
	Interval          string   `long:"interval" optional:"true" help:"Recurrence interval as a Go duration (e.g. 10m, 1h, 30s). Minimum 30s (the scheduler tick). Mutually exclusive with --cron."`
	Cron              string   `long:"cron" optional:"true" help:"Recurrence as a cron expression (e.g. '*/5 * * * *', '@daily', 'CRON_TZ=UTC 0 9 * * 1'). Evaluated in the daemon's local timezone unless CRON_TZ is given. Mutually exclusive with --interval."`
	Body              string   `long:"body" optional:"true" help:"Message body the cron job sends each tick. Required unless --file is given."`
	File              string   `long:"file" short:"f" optional:"true" help:"Read the message body from this file instead of --body ('-' reads stdin). Sidesteps shell quoting — best for long, multi-line, or backtick-containing bodies. Mutually exclusive with --body."`
	Subject           string   `long:"subject" optional:"true" help:"Optional subject. Auto-prefixed with [cron:<name>] when delivered."`
	Wheel             string   `long:"wheel" optional:"true" help:"Send a message drawn from this wheel of context (name or whl_ id) each tick instead of fixed text; each recipient gets its own draw. --body / --file then become an optional prefix. You need read access to the wheel."`
	Name              string   `long:"name" optional:"true" help:"Short label for the job (used in dashboard + log lines)."`
	Role              string   `long:"role" optional:"true" help:"For a group:NAME target only: deliver only to members whose role matches (resolved at fire time). 'all' or empty = whole group."`
	RunImmediately    bool     `long:"run-immediately" optional:"true" help:"Fire the new job once immediately, then continue on its normal cadence. Omitted jobs wait until the first scheduled due time."`
	QueueWhenOffline  bool     `long:"queue-when-offline" optional:"true" help:"Persist scheduled messages while a target is offline. By default offline ticks are discarded so stale cron nudges do not accumulate."`
	SpawnProfile      string   `long:"spawn-profile" optional:"true" help:"Spawn profile for --action spawn."`
	SpawnRoles        []string `long:"spawn-role" optional:"true" help:"Role reference for the worker; repeat for multiple roles."`
	SpawnNameTemplate string   `long:"name-template" optional:"true" help:"Worker name template. {{fire_time}} expands to the scheduled firing time."`
	Instruction       string   `long:"instruction" optional:"true" help:"Worker instruction template for --action spawn. Use --file for multiline instructions."`
	Concurrency       string   `long:"concurrency" optional:"true" help:"Spawn overlap policy: Forbid (default), Replace, or Allow."`
	MaxLiveWorkers    int      `long:"max-live-workers" optional:"true" help:"Maximum concurrent workers for Allow (default 1)."`
	WorkerDeadline    string   `long:"worker-deadline" optional:"true" help:"Optional worker deadline as a Go duration (for example 2h)."`
	Remote            string   `long:"remote" optional:"true" help:"Schedule it on a linked node instead, under the grants it gave this node (groups.messages.schedule for --target group:NAME, groups.members.schedule for an agent id there). The job is your node's there: it sends messages only, never spawns, and stops firing if the grants are taken back."`
	AskHuman          string   `long:"ask-human" optional:"true" help:"When agents could not be started by it as things are, or on permission denial, ask the human via popup with this timeout (e.g. 60s). Capped at 300s; timeout means deny."`
}

func cronAddCmd() *cobra.Command {
	return boa.CmdT[cronAddParams]{
		Use:         "add",
		Short:       "Schedule a new recurring cron job",
		Long:        "Creates a job that fires on a schedule and delivers a message body to --target. The schedule is either --interval (a fixed Go duration, e.g. 10m) or --cron (a cron expression, e.g. '*/5 * * * *' or '@daily'; evaluated in the daemon's local timezone unless prefixed with CRON_TZ=<zone>) — exactly one of the two. New jobs wait for their first scheduled due time by default; pass --run-immediately for exactly one immediate first fire followed by the normal cadence. Offline ticks are discarded by default; pass --queue-when-offline only when scheduled messages should accumulate until the target returns. Defaults to self-targeted when --target is omitted. Give the body inline with --body, or with --file <path> (or --file - to read stdin) — the file form sidesteps shell quoting, including backticks the shell would otherwise eat from an inline string. Pass --target group:NAME to multicast each tick to every current member of a group (membership and liveness are resolved at fire time).",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *cronAddParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Target).SetAlternativesFunc(completeConvSelectors)
			return nil
		},
		RunFunc: func(p *cronAddParams, _ *cobra.Command, _ []string) {
			os.Exit(runCronAdd(p, os.Stdin, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runCronAdd(p *cronAddParams, stdin io.Reader, stdout, stderr io.Writer) int {
	interval := strings.TrimSpace(p.Interval)
	cronExpr := strings.TrimSpace(p.Cron)
	if interval == "" && cronExpr == "" {
		fmt.Fprintln(stderr, "Error: a schedule is required — pass --interval 10m or --cron '*/5 * * * *'")
		return rcInvalidArg
	}
	if interval != "" && cronExpr != "" {
		fmt.Fprintln(stderr, "Error: --interval and --cron are mutually exclusive — pick one schedule mode")
		return rcInvalidArg
	}
	action := strings.ToLower(strings.TrimSpace(p.Action))
	if action == "" {
		action = "message"
	}
	if action != "message" && action != "spawn" {
		fmt.Fprintln(stderr, "Error: --action must be message or spawn")
		return rcInvalidArg
	}
	inlinePayload := p.Body
	payloadFlag := "--body"
	if action == "spawn" {
		inlinePayload = p.Instruction
		payloadFlag = "--instruction"
	}
	jobBody, rc := resolveBodyInput(inlinePayload, p.File, payloadFlag, stdin, stderr)
	if rc != rcOK {
		return rc
	}
	wheel := strings.TrimSpace(p.Wheel)
	if wheel != "" && action != "message" {
		fmt.Fprintln(stderr, "Error: --wheel is only for --action message")
		return rcInvalidArg
	}
	if strings.TrimSpace(jobBody) == "" && wheel == "" {
		fmt.Fprintf(stderr, "Error: a %s is required — pass %s or --file\n", map[bool]string{true: "worker instruction", false: "message body"}[action == "spawn"], payloadFlag)
		return rcInvalidArg
	}
	if action == "spawn" && strings.TrimSpace(p.SpawnProfile) == "" {
		fmt.Fprintln(stderr, "Error: --spawn-profile is required for --action spawn")
		return rcInvalidArg
	}
	var deadlineSeconds int64
	if strings.TrimSpace(p.WorkerDeadline) != "" {
		d, err := time.ParseDuration(p.WorkerDeadline)
		if err != nil || d < time.Second || d > time.Duration(db.TriggerMaxDelaySeconds)*time.Second {
			fmt.Fprintln(stderr, "Error: --worker-deadline must be between 1s and 8760h")
			return rcInvalidArg
		}
		deadlineSeconds = int64(d.Seconds())
	}
	target := strings.TrimSpace(p.Target)
	remote := strings.TrimSpace(p.Remote)
	if remote != "" && action != "message" {
		fmt.Fprintln(stderr, "Error: a job on a linked node sends messages only; it never spawns there")
		return rcInvalidArg
	}
	if remote != "" && target == "" {
		fmt.Fprintln(stderr, "Error: --remote needs --target group:NAME or an agent id on that node")
		return rcInvalidArg
	}
	if target == "" {
		// Self-targeted default — use the daemon-resolved canonical
		// dot selector so the daemon picks our caller conv.
		target = "."
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	body := map[string]any{
		"target":             target,
		"body":               jobBody,
		"run_immediately":    p.RunImmediately,
		"queue_when_offline": p.QueueWhenOffline,
		"action_kind":        action,
	}
	if action == "spawn" {
		body["body"] = ""
		body["spawn_profile"] = strings.TrimSpace(p.SpawnProfile)
		body["spawn_roles"] = p.SpawnRoles
		body["spawn_name_template"] = p.SpawnNameTemplate
		body["spawn_instruction_template"] = jobBody
		body["spawn_concurrency_policy"] = p.Concurrency
		body["spawn_max_live_workers"] = p.MaxLiveWorkers
		body["spawn_worker_deadline_seconds"] = deadlineSeconds
	}
	if cronExpr != "" {
		body["cron_expr"] = cronExpr
	} else {
		body["interval"] = interval
	}
	if wheel != "" {
		if remote != "" {
			fmt.Fprintln(stderr, "Error: --wheel is not supported with --remote")
			return rcInvalidArg
		}
		wheelID, err := resolveWheelSelector(wheel)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return MapDaemonErrorToRC(err)
		}
		body["body_wheel_id"] = wheelID
	}
	if p.Subject != "" {
		body["subject"] = p.Subject
	}
	if p.Name != "" {
		body["name"] = p.Name
	}
	if role := strings.TrimSpace(p.Role); role != "" {
		body["role"] = role
	}
	var resp cronJobJSON
	if err := remoteRequestOpts(remote, http.MethodPost, "/v1/cron", body, &resp, DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	printRemoteScheduleBanner(stdout, remote, "cron job")
	if resp.CronExpr != "" {
		fmt.Fprintf(stdout, "Scheduled job #%d on cron %q → %s\n",
			resp.ID, resp.CronExpr, cronTargetLabel(resp))
	} else {
		fmt.Fprintf(stdout, "Scheduled job #%d every %s → %s\n",
			resp.ID, (time.Duration(resp.IntervalSeconds) * time.Second).String(), cronTargetLabel(resp))
	}
	if resp.RunImmediately {
		fmt.Fprintln(stdout, "  Immediate first run requested; later runs follow the schedule above.")
	} else {
		fmt.Fprintln(stdout, "  First run waits until the schedule is due.")
	}
	if resp.ActionKind == "spawn" {
		fmt.Fprintf(stdout, "  Spawn profile %q; concurrency %s (max live %d).\n", resp.SpawnProfile, resp.SpawnConcurrencyPolicy, resp.SpawnMaxLiveWorkers)
		if resp.SpawnWorkerDeadlineSeconds > 0 {
			fmt.Fprintf(stdout, "  Worker deadline: %s.\n", time.Duration(resp.SpawnWorkerDeadlineSeconds)*time.Second)
		}
	} else if resp.QueueWhenOffline {
		fmt.Fprintln(stdout, "  Offline delivery is durable; ticks queue until the target returns.")
	} else {
		fmt.Fprintln(stdout, "  Offline ticks are discarded (pass --queue-when-offline to retain them).")
	}
	printCronWarnings(stdout, resp.Warnings)
	switch {
	case resp.TargetKind == "group":
		fmt.Fprintln(stdout, "  Group multicast — each tick fans out to every current member of the group (resolved at fire time).")
	case resp.GroupID > 0:
		fmt.Fprintf(stdout, "  Routed via group %d (will use agent_messages + flush nudge).\n", resp.GroupID)
	default:
		if resp.QueueWhenOffline {
			fmt.Fprintln(stdout, "  Solo target — scheduler will queue direct inbox mail and deliver when the target is ready.")
		} else {
			fmt.Fprintln(stdout, "  Solo target — each tick is delivered via direct inbox mail only while the target is online.")
		}
	}
	return rcOK
}

func printCronWarnings(stdout io.Writer, warnings []string) {
	for _, warning := range warnings {
		fmt.Fprintf(stdout, "  Warning: %s\n", warning)
	}
}

// ---- rm ----

// CronJobAuth says who may change an existing cron job (rm, enable, disable,
// run-now), as the daemon enforces it in authCronJob. A conv-target job is
// gated like scheduling on that conv; a group-target job on the group's
// groups.messages.schedule.
func CronJobAuth() string {
	return "Auth for a job targeting one conv: self.schedule when that conv is the caller " +
		"(any generation of the same agent). Otherwise, as for any cross-agent verb: " + CrossAgentAuth("schedule") +
		" Auth for a group:NAME job: groups.messages.schedule for that group (group ownership confers it); " +
		"if the group no longer exists, an unscoped groups.messages.schedule grant. The operator always passes."
}

type cronRmParams struct {
	ID     string `pos:"true" help:"Cron job ID (from 'tclaude agent cron ls')."`
	Remote string `long:"remote" optional:"true" help:"Act on a linked node instead, through its peer view under the grants it gave this node: the job is your node's there, sends messages only, and only you (or your operator) change, fire or delete it."`
}

func cronRmCmd() *cobra.Command {
	return boa.CmdT[cronRmParams]{
		Use:         "rm",
		Short:       "Delete a scheduled cron job",
		Long:        "Removes a job by ID. " + CronJobAuth(),
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *cronRmParams, _ *cobra.Command, _ []string) {
			os.Exit(runCronRm(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runCronRm(p *cronRmParams, stdout, stderr io.Writer) int {
	id, err := strconv.ParseInt(strings.TrimSpace(p.ID), 10, 64)
	if err != nil {
		fmt.Fprintf(stderr, "Error: id must be an integer; got %q\n", p.ID)
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	path := "/v1/cron/" + strconv.FormatInt(id, 10)
	if err := remoteRequest(p.Remote, http.MethodDelete, path, nil, nil); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintf(stdout, "Deleted cron job #%d%s\n", id, remoteSuffix(p.Remote))
	return rcOK
}

// ---- enable / disable / run-now ----

type cronIDOnlyParams struct {
	ID     string `pos:"true" help:"Cron job ID (from 'tclaude agent cron ls')."`
	Remote string `long:"remote" optional:"true" help:"Act on a linked node instead, through its peer view under the grants it gave this node: the job is your node's there, sends messages only, and only you (or your operator) change, fire or delete it."`
}

type cronEnableParams struct {
	cronIDOnlyParams
	AskHuman string `long:"ask-human" optional:"true" help:"When agents could not be started by it as things are, or on permission denial, ask the human via popup with this timeout (e.g. 60s). Capped at 300s; timeout means deny."`
}

func cronEnableCmd() *cobra.Command {
	return boa.CmdT[cronEnableParams]{
		Use:         "enable",
		Short:       "Re-enable a previously disabled cron job",
		Long:        "Flips enabled=true. Does NOT touch last_run_at, so re-enabling a paused job doesn't fire immediately if it ran recently. " + CronJobAuth(),
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *cronEnableParams, _ *cobra.Command, _ []string) {
			ask, rc := parseAskHumanFlag(p.AskHuman, cliStdout, cliStderr)
			if rc != rcOK {
				os.Exit(rc)
			}
			os.Exit(runCronSetEnabled(p.ID, p.Remote, true, ask, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func cronDisableCmd() *cobra.Command {
	return boa.CmdT[cronIDOnlyParams]{
		Use:         "disable",
		Short:       "Pause a cron job without deleting it",
		Long:        "Flips enabled=false. The row stays — `cron enable` reactivates it. Use to silence a noisy job temporarily. " + CronJobAuth(),
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *cronIDOnlyParams, _ *cobra.Command, _ []string) {
			os.Exit(runCronEnable(p, false, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func cronRunNowCmd() *cobra.Command {
	return boa.CmdT[cronIDOnlyParams]{
		Use:         "run-now",
		Short:       "Fire a cron job immediately (without waiting for the next tick)",
		Long:        "Manually triggers one fire. Useful for testing a freshly-added job or for a one-off nudge between regular runs. Updates last_run_at + appends a row to the run history. " + CronJobAuth(),
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *cronIDOnlyParams, _ *cobra.Command, _ []string) {
			os.Exit(runCronRunNow(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runCronEnable(p *cronIDOnlyParams, enabled bool, stdout, stderr io.Writer) int {
	return runCronSetEnabled(p.ID, p.Remote, enabled, 0, stdout, stderr)
}

func runCronSetEnabled(rawID, remote string, enabled bool, ask time.Duration, stdout, stderr io.Writer) int {
	id, err := strconv.ParseInt(strings.TrimSpace(rawID), 10, 64)
	if err != nil {
		fmt.Fprintf(stderr, "Error: id must be an integer; got %q\n", rawID)
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	verb := "enable"
	if !enabled {
		verb = "disable"
	}
	path := "/v1/cron/" + strconv.FormatInt(id, 10) + "/" + verb
	var resp struct {
		Warnings []string `json:"warnings"`
	}
	if err := remoteRequestOpts(remote, http.MethodPost, path, nil, &resp, DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	defer printCronWarnings(stdout, resp.Warnings)
	on := remoteSuffix(remote)
	if enabled {
		fmt.Fprintf(stdout, "Enabled cron job #%d%s\n", id, on)
	} else {
		fmt.Fprintf(stdout, "Disabled cron job #%d%s\n", id, on)
	}
	return rcOK
}

func runCronRunNow(p *cronIDOnlyParams, stdout, stderr io.Writer) int {
	id, err := strconv.ParseInt(strings.TrimSpace(p.ID), 10, 64)
	if err != nil {
		fmt.Fprintf(stderr, "Error: id must be an integer; got %q\n", p.ID)
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	path := "/v1/cron/" + strconv.FormatInt(id, 10) + "/run-now"
	var resp struct {
		Status string `json:"status"`
	}
	if err := remoteRequest(p.Remote, http.MethodPost, path, nil, &resp); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintf(stdout, "Fired cron job #%d%s (status: %s)\n", id, remoteSuffix(p.Remote), resp.Status)
	return rcOK
}

// ---- logs ----

type cronLogsParams struct {
	ID     string `pos:"true" help:"Cron job ID (from 'tclaude agent cron ls')."`
	Limit  int    `long:"limit" optional:"true" help:"Max number of runs to return (default 25, max 1000)."`
	Remote string `long:"remote" optional:"true" help:"Read a linked node's cron job instead, under the grants it gave this node (its runs come without error text). Its answer is remote content."`
}

func cronLogsCmd() *cobra.Command {
	return boa.CmdT[cronLogsParams]{
		Use:         "logs",
		Short:       "Show recent execution history for a cron job",
		Long:        "Returns the most-recent fires for a job (newest first), one row per scheduler tick that picked it up. Visibility: caller must be owner, target, or owner of a group containing the target.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *cronLogsParams, _ *cobra.Command, _ []string) {
			os.Exit(runCronLogs(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runCronLogs(p *cronLogsParams, stdout, stderr io.Writer) int {
	id, err := strconv.ParseInt(strings.TrimSpace(p.ID), 10, 64)
	if err != nil {
		fmt.Fprintf(stderr, "Error: id must be an integer; got %q\n", p.ID)
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	path := "/v1/cron/" + strconv.FormatInt(id, 10) + "/logs"
	if p.Limit > 0 {
		path += "?limit=" + strconv.Itoa(p.Limit)
	}
	var resp struct {
		Runs []struct {
			ID          int64  `json:"id"`
			JobID       int64  `json:"job_id"`
			FiredAt     string `json:"fired_at"`
			Status      string `json:"status"`
			ErrorMsg    string `json:"error_msg"`
			WorkerID    int64  `json:"worker_id"`
			WorkerAgent string `json:"worker_agent"`
			Draws       []struct {
				EntryID   int64  `json:"entry_id"`
				EntryText string `json:"entry_text"`
				Recipient string `json:"recipient"`
			} `json:"draws"`
		} `json:"runs"`
	}
	if err := remoteRequest(p.Remote, http.MethodGet, path, nil, &resp); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	printRemoteScheduleBanner(stdout, p.Remote, "cron job runs")
	if len(resp.Runs) == 0 {
		fmt.Fprintln(stdout, "(no runs yet)")
		return rcOK
	}
	fmt.Fprintf(stdout, "%-20s  %-20s  %-14s  %s\n", "FIRED", "STATUS", "WORKER", "ERROR")
	fmt.Fprintln(stdout, strings.Repeat("─", 60))
	for _, run := range resp.Runs {
		fired := run.FiredAt
		if t, err := time.Parse(time.RFC3339, run.FiredAt); err == nil {
			fired = t.Local().Format("2006-01-02 15:04:05")
		}
		worker := shortAgentID(run.WorkerAgent, "")
		if worker == "" {
			worker = "-"
		}
		fmt.Fprintf(stdout, "%-20s  %-20s  %-14s  %s\n", fired, run.Status, worker, run.ErrorMsg)
		for _, d := range run.Draws {
			to := shortAgentID(d.Recipient, "")
			if to == "" {
				to = "-"
			}
			fmt.Fprintf(stdout, "    drew #%d for %s: %s\n", d.EntryID, to, truncate(strings.ReplaceAll(d.EntryText, "\n", " "), 60))
		}
	}
	return rcOK
}

// truncate shortens s to at most n bytes, ending in "..." when it cuts. It
// cuts on a rune boundary, so a multi-byte character at the cut is dropped
// whole rather than split into invalid UTF-8.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n <= 3 {
		return s[:runeBoundary(s, n)]
	}
	return s[:runeBoundary(s, n-3)] + "..."
}

// runeBoundary is the largest index at most i that starts a rune in s.
func runeBoundary(s string, i int) int {
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return i
}
