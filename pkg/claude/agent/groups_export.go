package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/table"
	"github.com/tofutools/tclaude/pkg/common"
)

// groups_export.go holds the `tclaude agent groups export | import |
// transfers` subcommands — the CLI face of per-group export / import.
// Each is a thin client over the daemon's /v1/groups endpoints; all the
// real work (table collection, conv-id remap, path rewriting, the import
// transaction) lives in the daemon.

// --- groups export ---

type groupsExportParams struct {
	Name   string `pos:"true" help:"Group to export"`
	Out    string `long:"out" short:"o" optional:"true" help:"Write the archive here. Default: group-<name>-<timestamp>.paf (or .zip) in the current directory. Pass '-' to stream the archive to stdout."`
	Format string `long:"format" optional:"true" alts:"paf,zip" help:"Archive format: paf (the default; a group Portable Agent Format file) or zip (the legacy group export archive, for importing into an older tclaude)"`

	AllowFlagged bool `long:"allow-flagged" help:"Export a PAF even when the credential scan flags suspected credentials; inspect before sharing."`
	// NoBoardOptions leaves the board's setup out (docs/taskboard.md).
	NoBoardOptions bool `long:"no-board-options" help:"Leave the task board's setup out: its options and custom columns (never its tasks), which the export carries by default"`
	CarriedWorkflowParams
	NoChat bool `long:"no-chat" help:"Leave the group's chat out. By default its open channels go along with their posts; its private channels, direct messages and files do not. (The group's message history is not the chat.)"`
}

func groupsExportCmd() *cobra.Command {
	return boa.CmdT[groupsExportParams]{
		Use:   "export",
		Short: "Export a whole group to a portable .paf (or legacy .zip) archive",
		Long: "Export a group — the group row, its members and owners, " +
			"permissions, enrollment, cron jobs, message history and audit " +
			"trail, its open chat channels, plus every member's conversation .jsonl — into a single " +
			"self-contained group Portable Agent Format (.paf) file. The archive is " +
			"portable across machines, users and OSes (Linux <-> macOS); import it " +
			"elsewhere with `tclaude agent groups import`, or read it with " +
			"`tclaude paf inspect|render`. --format zip writes the legacy .zip " +
			"archive instead, for importing into an older tclaude. It contains full conversation " +
			"content, so treat it as sensitive. Gated server-side on the " +
			"groups.export permission (default human-only).",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *groupsExportParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Name).SetAlternativesFunc(completeGroupNames)
			return nil
		},
		RunFunc: func(p *groupsExportParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsExport(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsExport(p *groupsExportParams, stdout, stderr io.Writer) int {
	if p.Name == "" {
		fmt.Fprintf(stderr, "Error: group name is required\n")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	format := p.Format
	if format == "" {
		format = "paf"
	}
	if format != "zip" && format != "paf" {
		fmt.Fprintf(stderr, "Error: --format must be paf or zip\n")
		return rcInvalidArg
	}
	path := "/v1/groups/" + url.PathEscape(p.Name) + "/export?format=" + format
	if p.AllowFlagged {
		path += "&allow_flagged=true"
	}
	if p.NoBoardOptions {
		path += "&board_options=false"
	}
	if p.NoChat {
		path += "&chat=false"
	}
	carried := url.Values{}
	p.addTo(carried)
	if len(carried) > 0 {
		path += "&" + carried.Encode()
	}
	archive, headers, err := DaemonGetRaw(path)
	if err != nil {
		fmt.Fprint(stderr, "Error: ")
		printBundleError(stderr, err)
		return MapDaemonErrorToRC(err)
	}

	chat := headers.Get("X-Tclaude-Export-Chat")
	// Stream to stdout when asked — lets the archive be piped.
	if p.Out == "-" {
		if chat != "" {
			fmt.Fprintf(stderr, "Chat: %s\n", chat)
		}
		if _, err := stdout.Write(archive); err != nil {
			fmt.Fprintf(stderr, "Error: writing archive to stdout: %v\n", err)
			return rcIOFailure
		}
		return rcOK
	}

	outPath := p.Out
	if outPath == "" {
		// Prefer the server-suggested filename; fall back to a local one.
		outPath = headers.Get("X-Tclaude-Export-Filename")
		if outPath == "" {
			outPath = fmt.Sprintf("group-%s-%s.%s", p.Name, time.Now().Format("20060102-150405"), format)
		}
	}
	if err := os.WriteFile(outPath, archive, 0o600); err != nil {
		fmt.Fprintf(stderr, "Error: writing %q: %v\n", outPath, err)
		return rcIOFailure
	}
	abs, _ := filepath.Abs(outPath)
	fmt.Fprintf(stdout, "Exported group %q to %s (%s)\n", p.Name, abs, humanBytes(len(archive)))
	if chat != "" {
		fmt.Fprintf(stdout, "  chat: %s\n", chat)
	}
	return rcOK
}

// --- groups import ---

type groupsImportParams struct {
	File   string `pos:"true" help:"Path to the export archive: a .zip or a group .paf"`
	Into   string `long:"into" optional:"true" help:"Target working directory the imported agents are bound to. Required for an import, not for --dry-run — on a different machine the source path will not exist, so you choose where the group lives now."`
	As     string `long:"as" optional:"true" help:"Import the group under this name instead of its exported name. Required when a group with the exported name already exists locally."`
	DryRun bool   `long:"dry-run" help:"Inspect the archive and report what would be imported — manifest summary plus group-name and conv-id collisions — WITHOUT importing anything. --into is not needed with --dry-run."`
	JSON   bool   `long:"json" help:"Output the import (or --dry-run inspection) as JSON"`

	Harness       string   `long:"harness" optional:"true" help:"Land every member on this harness instead of its own (a group .paf only; conversations translate where needed)"`
	Model         string   `long:"model" optional:"true" help:"Landing model every member is budgeted for when its conversation translates"`
	MemberHarness []string `long:"member-harness" optional:"true" help:"Land one member on a harness: member=harness, where member is its title or agent key (repeatable)"`
	MemberModel   []string `long:"member-model" optional:"true" help:"Landing model for one member: member=model (repeatable)"`

	ConfirmHistoryLoss bool `long:"confirm-history-loss" help:"Accept landings that cut 25% or more of a member's conversation to fit its landing model; the full history stays in the file and is saved beside the agent."`
	NoBoardOptions     bool `long:"no-board-options" help:"Leave the file's task board setup (options, custom columns) out; the import lands it by default"`
	ImportKeepParams
	NoChat bool `long:"no-chat" help:"Leave the file's chat out; the import lands it by default"`
}

// landingQuery encodes the landing choices as query parameters.
func (p *groupsImportParams) landingQuery() string {
	q := url.Values{}
	if p.Harness != "" {
		q.Set("harness", p.Harness)
	}
	if p.Model != "" {
		q.Set("model", p.Model)
	}
	for _, v := range p.MemberHarness {
		q.Add("member_harness", v)
	}
	if p.ConfirmHistoryLoss {
		q.Set("confirm_history_loss", "true")
	}
	for _, v := range p.MemberModel {
		q.Add("member_model", v)
	}
	if p.NoBoardOptions {
		q.Set("board_options", "false")
	}
	if p.NoChat {
		q.Set("chat", "false")
	}
	p.addTo(q)
	if len(q) == 0 {
		return ""
	}
	return "&" + q.Encode()
}

func groupsImportCmd() *cobra.Command {
	return boa.CmdT[groupsImportParams]{
		Use:   "import",
		Short: "Import a group from a .zip or .paf archive produced by `groups export`",
		Long: "Recreate a group from an export archive: the group, its agents, " +
			"enrollment, messages and every conversation .jsonl. " +
			"What the file asks for beyond a spawn here is listed by --dry-run and dropped " +
			"with a warning unless a human keeps it: --keep-defaults keeps what the " +
			"dashboard would tick, --keep names items, --keep-all takes them all, each with " +
			"the --keep-digest the dry run prints; --keep-none drops the owners too. With " +
			"none of these only owners land. A deny stays, sudo never lands, and an " +
			"unkept cron job lands disabled. A group .paf is verified first; one written by " +
			"another tool imports its group, members and their Claude Code " +
			"histories, and its members may use any harness: each lands on its " +
			"own harness, or the one --harness / --member-harness names, its " +
			"conversation translated when the formats differ. Imported agents land OFFLINE — no tmux " +
			"session is started; wake them with the usual resume tooling.\n\n" +
			"--into picks the local working directory the imported agents are " +
			"bound to (their conversation files and any embedded paths are " +
			"rewritten to it). A conv-id that already exists locally is given a " +
			"fresh id and an agent title suffixed '-i-N' so the copy is " +
			"distinguishable; non-colliding conv-ids are preserved. If the " +
			"group name is already taken, the import is refused — pass --as to " +
			"choose a different name. An agent in a sandbox can import only into a folder that is " +
			"there and that it can write to, as it can start agents only there.\n\n" +
			"--dry-run inspects the archive and prints what WOULD be imported — " +
			"the manifest summary plus the group-name and conv-id collisions — " +
			"without writing anything; the dashboard's import preview uses the " +
			"same check. Gated server-side on the groups.import permission " +
			"(default human-only).",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *groupsImportParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsImport(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsImport(p *groupsImportParams, stdout, stderr io.Writer) int {
	if p.File == "" {
		fmt.Fprintf(stderr, "Error: path to the export archive is required\n")
		return rcInvalidArg
	}
	// --into is the target directory the imported agents bind to — needed
	// for a real import, but irrelevant to --dry-run (which writes nothing).
	if !p.DryRun && strings.TrimSpace(p.Into) == "" {
		fmt.Fprintf(stderr, "Error: --into <dir> is required (the working directory for the imported agents)\n")
		return rcInvalidArg
	}
	archive, err := os.ReadFile(p.File)
	if err != nil {
		fmt.Fprintf(stderr, "Error: reading %q: %v\n", p.File, err)
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}

	if p.DryRun {
		return runGroupsImportDryRun(p, archive, stdout, stderr)
	}

	// Resolve --into to an absolute path CLI-side so the value the daemon
	// stores does not depend on the daemon's working directory.
	into, err := filepath.Abs(p.Into)
	if err != nil {
		fmt.Fprintf(stderr, "Error: resolving --into %q: %v\n", p.Into, err)
		return rcInvalidArg
	}

	path := "/v1/groups/import?into=" + url.QueryEscape(into)
	if p.As != "" {
		path += "&as=" + url.QueryEscape(p.As)
	}
	path += p.landingQuery()

	var resp struct {
		Group          string                   `json:"group"`
		GroupID        int64                    `json:"group_id"`
		TargetDir      string                   `json:"target_dir"`
		AgentCount     int                      `json:"agent_count"`
		MessageCount   int                      `json:"message_count"`
		Chat           string                   `json:"chat,omitempty"`
		ConvRemaps     map[string]string        `json:"conv_remaps"`
		Retitled       map[string]string        `json:"retitled"`
		SkippedAliases []string                 `json:"skipped_head_aliases"`
		FileWarnings   []string                 `json:"file_warnings"`
		PromptWarnings []string                 `json:"prompt_warnings"`
		Landings       []agentwire.GroupLanding `json:"landings,omitempty"`
		agentwire.ImportOutcome
	}
	if err := DaemonPostRawWithWriteProof(path, "application/zip", archive, &resp); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}

	if p.JSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(resp); err != nil {
			return rcIOFailure
		}
		return rcOK
	}

	fmt.Fprintf(stdout, "Imported group %q (id=%d) into %s\n", resp.Group, resp.GroupID, resp.TargetDir)
	fmt.Fprintf(stdout, "  %d agent(s), %d message(s)\n", resp.AgentCount, resp.MessageCount)
	if resp.Chat != "" {
		fmt.Fprintf(stdout, "  chat: %s\n", resp.Chat)
	}
	for _, l := range resp.Landings {
		fmt.Fprintf(stdout, "  %s: %s\n", l.Title, l.Summary())
	}
	if len(resp.ConvRemaps) > 0 {
		fmt.Fprintf(stdout, "  %d conv-id(s) collided locally and were remapped to fresh ids:\n", len(resp.ConvRemaps))
		for old, fresh := range resp.ConvRemaps {
			title := resp.Retitled[fresh]
			fmt.Fprintf(stdout, "    %s -> %s  (title %q)\n", agentwire.ShortID(old), agentwire.ShortID(fresh), title)
		}
	}
	for _, h := range resp.SkippedAliases {
		fmt.Fprintf(stdout, "  note: head alias %q already existed locally — left untouched\n", h)
	}
	resp.Print(stdout)
	for _, w := range resp.FileWarnings {
		fmt.Fprintf(stdout, "  warning: %s\n", w)
	}
	for _, w := range resp.PromptWarnings {
		fmt.Fprintf(stdout, "  note: %s\n", w)
	}
	return rcOK
}

// runGroupsImportDryRun drives `groups import --dry-run`: it POSTs the
// archive to the inspect endpoint, which analyses it WITHOUT importing
// anything, and prints the manifest summary plus the group-name and
// conv-id collisions the human would hit. The dashboard's import preview
// calls the very same endpoint.
func runGroupsImportDryRun(p *groupsImportParams, archive []byte, stdout, stderr io.Writer) int {
	path := "/v1/groups/import/inspect?as=" + url.QueryEscape(p.As) + p.landingQuery()
	if p.Into != "" {
		if into, err := filepath.Abs(p.Into); err == nil {
			path += "&into=" + url.QueryEscape(into)
		}
	}
	var insp agentwire.GroupInspection
	if err := DaemonPostRaw(path, "application/zip", archive, &insp); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}

	if p.JSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(insp); err != nil {
			return rcIOFailure
		}
		return rcOK
	}

	fmt.Fprintf(stdout, "Dry run — nothing was imported.\n\n")
	agentwire.RenderGroupInspection(stdout, &insp)
	return rcOK
}

// --- groups transfers ---

type groupsTransfersParams struct {
	Limit int  `long:"limit" short:"n" optional:"true" help:"Max entries to show (default 50; 0 = all)"`
	JSON  bool `long:"json" help:"Output JSON"`
}

func groupsTransfersCmd() *cobra.Command {
	return boa.CmdT[groupsTransfersParams]{
		Use:   "transfers",
		Short: "Show the group export / import audit log",
		Long: "List recorded group exports and imports — when, which group, " +
			"the source machine an import came from, the resulting group and " +
			"target directory, and how many conv-ids had to be remapped. " +
			"Read-only; open to any caller.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *groupsTransfersParams, _ *cobra.Command, _ []string) {
			os.Exit(runGroupsTransfers(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runGroupsTransfers(p *groupsTransfersParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	limit := p.Limit
	if limit == 0 && !p.JSON {
		limit = 50
	}
	path := "/v1/groups/transfers"
	if limit > 0 {
		path += "?limit=" + strconv.Itoa(limit)
	}
	var entries []struct {
		ID            int64  `json:"id"`
		Kind          string `json:"kind"`
		At            string `json:"at"`
		FormatVersion int    `json:"format_version"`
		SourceGroup   string `json:"source_group"`
		SourceOS      string `json:"source_os"`
		ResultGroup   string `json:"result_group"`
		TargetDir     string `json:"target_dir"`
		ConvRemaps    string `json:"conv_remaps"`
		AgentCount    int    `json:"agent_count"`
		MessageCount  int    `json:"message_count"`
	}
	if err := DaemonGet(path, &entries); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if p.JSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(entries); err != nil {
			return rcIOFailure
		}
		return rcOK
	}
	if len(entries) == 0 {
		fmt.Fprintln(stdout, "(no exports or imports recorded)")
		return rcOK
	}
	tbl := table.New(
		table.Column{Header: "WHEN", Width: 19},
		table.Column{Header: "KIND", Width: 6},
		table.Column{Header: "GROUP", MinWidth: 8, Weight: 0.8, Truncate: true},
		table.Column{Header: "AGENTS", Width: 6, Align: table.AlignRight},
		table.Column{Header: "DETAIL", MinWidth: 10, Weight: 1.4, Truncate: true},
	)
	tbl.SetTerminalWidth(table.GetTerminalWidth())
	for _, e := range entries {
		when := e.At
		if t, err := time.Parse(time.RFC3339, e.At); err == nil {
			when = t.Local().Format("2006-01-02 15:04:05")
		}
		group := e.SourceGroup
		detail := ""
		if e.Kind == "import" {
			if e.ResultGroup != "" && e.ResultGroup != e.SourceGroup {
				group = e.SourceGroup + " -> " + e.ResultGroup
			} else {
				group = e.ResultGroup
			}
			detail = "into " + e.TargetDir
			if n := countRemaps(e.ConvRemaps); n > 0 {
				detail += fmt.Sprintf("  (%d conv-id(s) remapped)", n)
			}
		}
		tbl.AddRow(table.Row{Cells: []string{
			when, e.Kind, group, strconv.Itoa(e.AgentCount), detail,
		}})
	}
	fmt.Fprintln(stdout, tbl.Render())
	return rcOK
}

// countRemaps reports how many conv-id remaps a transfer-log row's
// conv_remaps JSON object holds.
func countRemaps(remapJSON string) int {
	if remapJSON == "" || remapJSON == "{}" {
		return 0
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(remapJSON), &m); err != nil {
		return 0
	}
	return len(m)
}

// humanBytes renders a byte count compactly for CLI output.
func humanBytes(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
