package agent

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/common"
	"github.com/tofutools/tclaude/pkg/common/termtext"
	"github.com/tofutools/tclaude/pkg/selfupdate"
	"golang.org/x/term"
)

type updateParams struct {
	Node     string `long:"node" optional:"true" help:"Trusted peer label or instance ID; omit for this node"`
	Version  string `long:"version" optional:"true" help:"Pin a canonical v-prefixed release version"`
	Apply    bool   `long:"apply" help:"Apply a verified update and gracefully restart agentd"`
	Rollback bool   `long:"rollback" help:"Restore the previous binaries and restart agentd"`
	Check    bool   `long:"check" help:"Check for an update (the default)"`
	DryRun   bool   `long:"dry-run" help:"Test the saved update method without installing: what --apply would run, and the local checks it passes or fails"`
	Force    bool   `long:"force" help:"With --apply: apply even when the new binary rejects agentd's current flags (the restart may then fail)"`
	NoWait   bool   `long:"no-wait" help:"Return the durable job ID without waiting"`
	Job      string `long:"job" optional:"true" help:"Read an existing durable update job by ID"`
	JSON     bool   `long:"json" help:"Output JSON"`
}

func UpdateCmd() *cobra.Command {
	cmd := boa.CmdT[updateParams]{Use: "update", Short: "Check, test (--dry-run), apply or roll back a tclaude update (operator only)", ParamEnrich: common.DefaultParamEnricher(), RunFunc: func(p *updateParams, _ *cobra.Command, _ []string) {
		interactive := term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
		os.Exit(runUpdateAsking(p, os.Stdin, interactive, cliStdout, cliStderr))
	}}.ToCobra()
	cmd.AddCommand(updateConfigCmd())
	return cmd
}
func updateAPIPath(node, tail string) string {
	if node == "" {
		return "/v1/node/update" + tail
	}
	return "/v1/federation/peer/" + url.PathEscape(node) + "/node/update" + tail
}

// runUpdate is an update command with nobody to ask.
func runUpdate(p *updateParams, stdout, stderr io.Writer) int {
	return runUpdateAsking(p, nil, false, stdout, stderr)
}

// offersInstall reports whether a finished check is followed by the question
// to install: plain `tclaude update` with somebody at the terminal, and a
// newer version out. An explicit --check only checks.
func offersInstall(p *updateParams, interactive bool, job selfupdate.Job) bool {
	return interactive && !p.JSON && !p.Check && job.Action == "check" && job.State == "succeeded" && job.UpdateAvailable != nil && *job.UpdateAvailable
}

// appliesHere reports whether the node whose update status raw is would take
// an apply: not when its method only notifies, nor when a package manager
// owns a binary and no method is chosen.
func appliesHere(raw json.RawMessage) bool {
	var status selfupdate.Status
	if json.Unmarshal(raw, &status) != nil || status.ChosenMethod == selfupdate.MethodManual {
		return false
	}
	for _, b := range status.Binaries {
		if status.ChosenMethod == "" && b.ManagedBy != "" {
			return false
		}
	}
	return true
}

func runUpdateAsking(p *updateParams, stdin io.Reader, interactive bool, stdout, stderr io.Writer) int {
	if p.Force && !p.Apply {
		fmt.Fprintln(stderr, "Error: --force needs --apply")
		return rcInvalidArg
	}
	if (p.Apply && p.Rollback) || (p.Check && (p.Apply || p.Rollback)) || p.Job != "" && (p.Apply || p.Rollback || p.Check || p.Version != "") || p.DryRun && (p.Apply || p.Rollback || p.Check || p.Job != "" || p.Version != "" || p.NoWait) {
		fmt.Fprintln(stderr, "Error: choose only one update action")
		return rcInvalidArg
	}
	req := selfupdate.Request{Action: "check", Version: p.Version}
	if p.Apply {
		req.Action = "apply"
	}
	if p.Rollback {
		req.Action = "rollback"
	}
	req.Force = p.Force
	if err := req.Validate(); err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return rcInvalidArg
	}
	if p.Job != "" && (len(p.Job) != 32 || strings.Trim(p.Job, "0123456789abcdef") != "") {
		fmt.Fprintln(stderr, "Error: invalid update job ID")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != 0 {
		return rc
	}
	var raw json.RawMessage
	request := func(method, path string, in any) error {
		return agentwire.DaemonRequest(method, path, in, &raw, agentwire.DaemonOpts{Timeout: 20 * time.Second, NoRetry: true, RetryOutput: stderr})
	}
	fail := func(err error) int {
		var de *agentwire.DaemonError
		if errors.As(err, &de) && json.Valid(de.Raw) {
			fmt.Fprintln(stderr, string(de.Raw))
		} else {
			fmt.Fprintln(stderr, "Error:", err)
		}
		return MapDaemonErrorToRC(err)
	}
	if p.DryRun {
		if err := request(http.MethodGet, updateAPIPath(p.Node, "/preflight"), nil); err != nil {
			return fail(err)
		}
		return printUpdatePlan(p, raw, stdout, stderr)
	}
	if p.Job != "" {
		if err := request(http.MethodGet, updateAPIPath(p.Node, "/jobs/"+url.PathEscape(p.Job)), nil); err != nil {
			return fail(err)
		}
		return printUpdateResult(p, raw, stdout, stderr)
	}
	if err := request(http.MethodPost, updateAPIPath(p.Node, ""), req); err != nil {
		return fail(err)
	}
	var job selfupdate.Job
	if err := json.Unmarshal(raw, &job); err != nil {
		return fail(err)
	}
	warned := map[string]bool{}
	warn := func() {
		for _, warning := range job.Warnings {
			if !warned[warning] {
				warned[warning] = true
				fmt.Fprintln(stderr, "Warning:", termtext.Cell(warning))
			}
		}
	}
	warn()
	if p.NoWait {
		return printUpdateResult(p, raw, stdout, stderr)
	}
	deadline := time.Now().Add(20 * time.Minute)
	phase := ""
	unreachableSince := time.Time{}
	target := false
	for time.Now().Before(deadline) {
		if job.Phase != phase {
			fmt.Fprintf(stderr, "Update %s: %s\n", job.ID, termtext.Cell(job.Phase))
			phase = job.Phase
		}
		if !target && req.Action == "apply" && job.Version != "" && job.State == "running" {
			target = true
			fmt.Fprintf(stderr, "Installed: %s; updating to: %s\n", termtext.Cell(orUnknown(job.CurrentVersion)), termtext.Cell(job.Version))
		}
		warn()
		if job.State == "succeeded" || job.State == "failed" {
			rc := printUpdateResult(p, raw, stdout, stderr)
			if rc != 0 || !offersInstall(p, interactive, job) {
				return rc
			}
			if err := request(http.MethodGet, updateAPIPath(p.Node, ""), nil); err != nil || !appliesHere(raw) {
				return rc
			}
			fmt.Fprintf(stdout, "Install %s now? [y/N]: ", termtext.Cell(job.Version))
			answer, _ := bufio.NewReader(stdin).ReadString('\n')
			if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
				return rc
			}
			// The same as typing the command that the check names.
			install := *p
			install.Apply = true
			return runUpdate(&install, stdout, stderr)
		}
		time.Sleep(time.Second)
		if err := request(http.MethodGet, updateAPIPath(p.Node, "/jobs/"+job.ID), nil); err != nil {
			// Updates intentionally disconnect the daemon. Keep the job ID so the
			// operator can resume inspection even if reconnection takes too long.
			if req.Action == "check" {
				return fail(err)
			}
			var de *agentwire.DaemonError
			if errors.As(err, &de) && de.Status >= 400 && de.Status < 500 {
				return fail(err)
			}
			if unreachableSince.IsZero() {
				unreachableSince = time.Now()
			}
			if time.Since(unreachableSince) > 90*time.Second {
				fmt.Fprintf(stderr, "Update connection lost; inspect later with --job %s\n", job.ID)
				return fail(err)
			}
			continue
		}
		unreachableSince = time.Time{}
		if err := json.Unmarshal(raw, &job); err != nil {
			return fail(err)
		}
	}
	fmt.Fprintf(stderr, "Update still running; inspect with --job %s\n", job.ID)
	return rcIOFailure
}
func printUpdateResult(p *updateParams, raw json.RawMessage, stdout, stderr io.Writer) int {
	var job selfupdate.Job
	if err := json.Unmarshal(raw, &job); err != nil {
		fmt.Fprintln(stderr, err)
		return rcIOFailure
	}
	if p.JSON {
		if err := json.NewEncoder(stdout).Encode(raw); err != nil {
			return rcIOFailure
		}
	} else {
		fmt.Fprintf(stdout, "%s %s: %s (%s)\n", termtext.Cell(job.Action), termtext.Cell(job.Version), termtext.Cell(job.State), termtext.Cell(job.ID))
		if job.Action == "check" && job.State == "succeeded" {
			available := "unknown"
			if job.UpdateAvailable != nil {
				available = fmt.Sprint(*job.UpdateAvailable)
			}
			fmt.Fprintf(stdout, "Current: %s; selected: %s; update available: %s\n", termtext.Cell(job.CurrentVersion), termtext.Cell(job.Version), available)
			if job.UpdateAvailable == nil || *job.UpdateAvailable {
				fmt.Fprintln(stdout, "This only checked; nothing was installed. To install it: "+applyCommand(p))
			}
		}
		if job.Action == "apply" && job.State == "succeeded" && job.InstalledVersion != "" {
			fmt.Fprintln(stdout, termtext.Cell(installedLine(job)))
		}
		if len(job.Commits) > 0 {
			fmt.Fprintf(stdout, "New commits (%d):\n", len(job.Commits))
			for _, c := range job.Commits {
				fmt.Fprintf(stdout, "  %s\n", termtext.Cell(c))
			}
		}
		printLaunchCheck(stdout, job.Launch)
		if job.Error != "" {
			fmt.Fprintln(stderr, termtext.Cell(job.Error))
		}
	}
	if job.State == "failed" {
		return rcIOFailure
	}
	return 0
}

// applyCommand is the command that installs what a check found.
func applyCommand(p *updateParams) string {
	cmd := "tclaude update --apply"
	if p.Node != "" {
		cmd += " --node " + clcommon.ShellQuoteArg(p.Node)
	}
	if p.Version != "" {
		cmd += " --version " + p.Version
	}
	return termtext.Cell(cmd)
}

// installedLine says what was installed before an apply and what is now.
func installedLine(job selfupdate.Job) string {
	if job.InstalledVersion != job.CurrentVersion {
		return fmt.Sprintf("Installed: %s, before %s", job.InstalledVersion, orUnknown(job.CurrentVersion))
	}
	line := "Installed: still " + job.InstalledVersion
	if job.Version != "" && job.Version != job.InstalledVersion {
		line += ", not " + job.Version
	}
	return line
}

func orUnknown(version string) string {
	if version == "" {
		return "unknown"
	}
	return version
}

// printLaunchCheck reports whether the update kept agentd's flags and
// environment: the new binary's pre-flight check and, after the restart, the
// comparison with what ran before.
func printLaunchCheck(w io.Writer, c *selfupdate.LaunchCheck) {
	if c == nil {
		return
	}
	if c.ArgsCheck != "" {
		line := "Flag check of the new binary: " + strings.ReplaceAll(c.ArgsCheck, "_", " ")
		if c.ArgsCheckDetail != "" {
			line += " (" + c.ArgsCheckDetail + ")"
		}
		fmt.Fprintln(w, termtext.Cell(line))
	}
	switch c.State {
	case "recorded":
		fmt.Fprintf(w, "Flags and environment: snapshot of %d flag/argument(s) and %d environment key(s); compared after the restart\n", max(len(c.Argv)-1, 0), c.EnvKeys)
	case "identical":
		fmt.Fprintln(w, "Flags and environment: kept ✓")
	case "differs":
		fmt.Fprintf(w, "Flags and environment: %d difference(s) after the restart:\n", len(c.Differences))
		for _, d := range c.Differences {
			fmt.Fprintf(w, "  %s\n", termtext.Cell(d.String()))
		}
	case "unavailable":
		fmt.Fprintln(w, "Flags and environment: not compared (the snapshot could not be read)")
	case "not_restarted":
		fmt.Fprintln(w, "Flags and environment: not compared (agentd was not restarted)")
	}
}

// printUpdatePlan prints a dry run (GET …/preflight); it exits non-zero when
// a check failed, so a script can gate on it.
func printUpdatePlan(p *updateParams, raw json.RawMessage, stdout, stderr io.Writer) int {
	var plan selfupdate.Plan
	if err := json.Unmarshal(raw, &plan); err != nil {
		fmt.Fprintln(stderr, err)
		return rcIOFailure
	}
	if p.JSON {
		if err := json.NewEncoder(stdout).Encode(raw); err != nil {
			return rcIOFailure
		}
	} else {
		method := plan.Method
		if method == "" {
			method = "none chosen"
		}
		verdict := "ready"
		if !plan.Ready {
			verdict = "would fail"
		}
		latest := plan.LatestVersion
		if latest == "" {
			latest = "not checked (run tclaude update --check)"
		}
		fmt.Fprintf(stdout, "Update method %s: %s (dry run; nothing was installed)\n", termtext.Cell(method), verdict)
		fmt.Fprintf(stdout, "Current: %s; latest release: %s\n", termtext.Cell(plan.CurrentVersion), termtext.Cell(latest))
		marks := map[string]string{"ok": "ok  ", "warn": "warn", "fail": "FAIL"}
		fmt.Fprintln(stdout, "Checks:")
		for _, c := range plan.Checks {
			fmt.Fprintf(stdout, "  [%s] %s: %s\n", marks[c.State], termtext.Cell(c.Name), termtext.Cell(c.Detail))
		}
		fmt.Fprintln(stdout, "Would run:")
		for i, step := range plan.Steps {
			fmt.Fprintf(stdout, "  %d. %s\n", i+1, termtext.Cell(step))
		}
		if len(plan.NotChecked) > 0 {
			fmt.Fprintln(stdout, "Not checked:")
			for _, n := range plan.NotChecked {
				fmt.Fprintf(stdout, "  - %s\n", termtext.Cell(n))
			}
		}
	}
	if !plan.Ready {
		return rcIOFailure
	}
	return 0
}
