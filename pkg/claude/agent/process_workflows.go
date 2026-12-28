package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/common"
	"github.com/tofutools/tclaude/pkg/paf"
	"github.com/tofutools/tclaude/pkg/paf/legacy"
	"github.com/tofutools/tclaude/pkg/pwf"
)

// Workflow sharing (.pwf, docs/pwf.md): export a stored template with every
// template it references, inspect a file offline, and import one after
// reviewing what it would run. Importing stores templates only; it never
// starts a run.

type processTemplatesExportParams struct {
	ID               string   `pos:"true" help:"Process-template id to export."`
	Version          string   `long:"version" optional:"true" help:"Export this version (sha256:<hex> or a full ref) instead of the current one."`
	Output           string   `long:"output" short:"o" optional:"true" help:"Write the .pwf here ('-' for stdout). Default: <id>.pwf in the current directory."`
	Title            string   `long:"title" optional:"true" help:"Workflow title (default: the template's name)."`
	Summary          string   `long:"summary" optional:"true" help:"One-paragraph summary (default: the template's description)."`
	Author           string   `long:"author" optional:"true" help:"Who the workflow is from, shown to whoever reviews it (only a signature proves it)."`
	Licence          string   `long:"licence" optional:"true" help:"The licence it is shared under, for example MIT."`
	Strict           bool     `long:"strict" optional:"true" help:"Refuse to export a workflow that is not portable: paths from this machine, steps naming a specific agent, or failing validation."`
	AssigneesToRoles bool     `long:"assignees-to-roles" optional:"true" help:"Stop naming a specific agent in exported steps: they ask for the role it holds here (when it has exactly one), or for the profile they already have."`
	AssigneeRole     []string `long:"assignee-role" optional:"true" help:"Export steps naming an agent with a role instead, as <agent>=<role> (repeatable). Wins over --assignees-to-roles."`
	Performer        []string `long:"performer" optional:"true" help:"Ship an agent for a role the workflow asks for, as <role>=<agent> (repeatable). The file becomes a .paf holding both. Needs agent.bundle.export on the agent."`
	PerformerHistory bool     `long:"performer-history" help:"With --performer: include each agent's conversation, so it arrives pre-briefed. Scanned for credentials like any agent export."`
	AllowFlagged     bool     `long:"allow-flagged" help:"With --performer: export even when the scan flags suspected credentials; inspect before sharing."`
	AskHuman         string   `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (for example 30s). Capped at 300s; timeout means deny."`
}

func processTemplatesExportCmd() *cobra.Command {
	return boa.CmdT[processTemplatesExportParams]{
		Use:         "export",
		Short:       "Export a process as a shareable .pwf workflow file",
		Long:        "Packs the template and every stored template its subprocess steps reference into a Portable Workflow Format file, signed with this node's federation key when it has one. Requires process.templates.read.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *processTemplatesExportParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *processTemplatesExportParams, _ *cobra.Command, _ []string) {
			os.Exit(runProcessTemplatesExport(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runProcessTemplatesExport(p *processTemplatesExportParams, stdout, stderr io.Writer) int {
	id := strings.TrimSpace(p.ID)
	if id == "" {
		fmt.Fprintln(stderr, "Error: a process-template id is required")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	q := url.Values{}
	for k, v := range map[string]string{"version": p.Version, "title": p.Title, "summary": p.Summary, "author": p.Author, "licence": p.Licence} {
		if v = strings.TrimSpace(v); v != "" {
			q.Set(k, v)
		}
	}
	path := "/v1/process/templates/" + url.PathEscape(id) + "/export"
	for _, m := range p.AssigneeRole {
		from, to, ok := strings.Cut(m, "=")
		if !ok || strings.TrimSpace(from) == "" || strings.TrimSpace(to) == "" {
			fmt.Fprintf(stderr, "Error: --assignee-role %q: want <agent>=<role>\n", m)
			return rcInvalidArg
		}
		q.Add("assignee", strings.TrimSpace(from)+"="+strings.TrimSpace(to))
	}
	if p.AssigneesToRoles {
		reportAssigneeRoles(path, q, stderr)
		q.Set("assignees", "roles")
	}
	if p.Strict {
		q.Set("strict", "1")
	}
	for _, performer := range p.Performer {
		q.Add("performer", performer)
	}
	if p.PerformerHistory {
		q.Set("performer_history", "1")
	}
	if p.AllowFlagged {
		q.Set("allow_flagged", "true")
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	data, _, err := DaemonGetRaw(path)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	out := strings.TrimSpace(p.Output)
	if out == "-" {
		_, _ = stdout.Write(data)
		if archive, _, err := openWorkflowBytes(data, ""); err == nil {
			warnWorkflowProblems(stderr, archive)
			warnWorkflowPaths(stderr, archive.Paths)
		}
		return rcOK
	}
	if out == "" {
		out = id + ".pwf"
		if len(p.Performer) > 0 {
			out = id + ".paf"
		}
	}
	// A performer's conversation may travel, so the file is private like any
	// other PAF.
	mode := os.FileMode(0o644)
	if len(p.Performer) > 0 {
		mode = 0o600
	}
	if err := os.WriteFile(out, data, mode); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcIOFailure
	}
	archive, env, err := openWorkflowBytes(data, "")
	if err != nil {
		fmt.Fprintf(stderr, "Error: the daemon wrote an unreadable workflow: %v\n", err)
		return rcIOFailure
	}
	fmt.Fprintf(stdout, "Wrote %s (%d bytes, %d template(s)%s).\n", out, len(data), len(archive.Order), signedNote(archive))
	if env != nil {
		fmt.Fprintf(stdout, "It ships %d agent(s) for the workflow's roles; treat it as sensitive.\n", len(env.Manifest.Agents))
	}
	if n := len(archive.Workflow.Assignees); n > 0 {
		fmt.Fprintf(stdout, "Note: %d step(s) name a specific agent, which the importing node will not have; they fall to their profile there, or wait until reassigned.\n", n)
	}
	warnWorkflowProblems(stderr, archive)
	warnWorkflowPaths(stderr, archive.Paths)
	return rcOK
}

// openWorkflowBytes reads a .pwf or, from a .paf, the workflow key names (the
// first when key is empty). The envelope is nil for a .pwf.
func openWorkflowBytes(data []byte, key string) (*pwf.Archive, *paf.Archive, error) {
	r := bytes.NewReader(data)
	if !legacy.IsPAF(r, int64(len(data))) {
		if key != "" {
			return nil, nil, errors.New("--workflow chooses a workflow inside a .paf; this file holds one workflow")
		}
		a, err := pwf.Open(r, int64(len(data)), pwf.DefaultLimits())
		return a, nil, err
	}
	env, err := paf.Open(r, int64(len(data)), paf.Options{Purpose: paf.PurposeImport})
	if err != nil {
		return nil, nil, err
	}
	a, _, err := pwf.OpenEnvelope(env, key)
	return a, env, err
}

// reportAssigneeRoles says which role --assignees-to-roles picks for each
// agent: the role comes from this node's groups, so the author should see it.
func reportAssigneeRoles(path string, q url.Values, stderr io.Writer) {
	check := url.Values{"check": {"1"}}
	for _, k := range []string{"version", "title", "summary"} {
		if v := q.Get(k); v != "" {
			check.Set(k, v)
		}
	}
	data, _, err := DaemonGetRaw(path + "?" + check.Encode())
	if err != nil {
		return
	}
	var view struct {
		Assignees []struct {
			Name string `json:"name"`
			Role string `json:"role"`
		} `json:"assignees"`
	}
	if json.Unmarshal(data, &view) != nil {
		return
	}
	for _, a := range view.Assignees {
		if a.Role != "" && !slices.ContainsFunc(q["assignee"], func(m string) bool { return strings.HasPrefix(m, a.Name+"=") }) {
			fmt.Fprintf(stderr, "Agent %s is no longer named: its steps ask for role %s, or for the profile they already have.\n", agentwire.Shown(a.Name), agentwire.Shown(a.Role))
		}
	}
}

// warnWorkflowProblems warns that an export fails validation. The export
// still succeeds: sharing an unfinished workflow is allowed, as saving one is.
func warnWorkflowProblems(stderr io.Writer, archive *pwf.Archive) {
	if len(archive.Problems) == 0 {
		return
	}
	fmt.Fprintln(stderr, "Warning: the workflow fails validation. It was exported as it is, but it cannot run until these are fixed:")
	agentwire.RenderProblems(stderr, archive.Problems)
}

// warnWorkflowPaths warns about paths in an export. Like a validation problem
// it does not stop the export; the author decides whether to fix them.
func warnWorkflowPaths(stderr io.Writer, paths []pwf.PathFinding) {
	if len(paths) == 0 {
		return
	}
	fmt.Fprintln(stderr, "Warning: the workflow carries paths from this machine. It was exported with them; replace them with a param or a relative path before sharing:")
	agentwire.RenderPaths(stderr, paths)
}

func signedNote(a *pwf.Archive) string {
	if len(a.Signatures) == 0 {
		return ", unsigned"
	}
	return ", signed by " + a.Signatures[0].Signature.KeyID
}

type processTemplatesInspectParams struct {
	File     string `pos:"true" help:"Path to a .pwf file, or a .paf carrying a workflow ('-' reads stdin)."`
	Workflow string `long:"workflow" optional:"true" help:"Which workflow to read from a .paf that carries several (default: the first)."`
	JSON     bool   `long:"json" optional:"true" help:"Print workflow.json and the signature status as JSON."`
}

func processTemplatesInspectCmd() *cobra.Command {
	return boa.CmdT[processTemplatesInspectParams]{
		Use:         "inspect",
		Short:       "Verify and summarize a .pwf workflow file offline",
		Long:        "Checks the file's integrity, templates and signatures and prints what the workflow needs: params, roles, the commands it would run, and steps naming a specific agent. Needs no daemon and changes nothing.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *processTemplatesInspectParams, _ *cobra.Command, _ []string) {
			os.Exit(runProcessTemplatesInspect(p, os.Stdin, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func readWorkflowFile(name string, stdin io.Reader) ([]byte, error) {
	if strings.TrimSpace(name) == "-" {
		return io.ReadAll(io.LimitReader(stdin, localAgentBundleLimit()))
	}
	return os.ReadFile(name)
}

func runProcessTemplatesInspect(p *processTemplatesInspectParams, stdin io.Reader, stdout, stderr io.Writer) int {
	data, err := readWorkflowFile(p.File, stdin)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	a, env, err := openWorkflowBytes(data, strings.TrimSpace(p.Workflow))
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	if p.JSON {
		sigs := []map[string]string{}
		for _, s := range a.Signatures {
			sigs = append(sigs, map[string]string{"keyId": s.Signature.KeyID, "status": string(s.Status)})
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		problems := a.Problems
		if problems == nil {
			problems = []string{}
		}
		paths := a.Paths
		if paths == nil {
			paths = []pwf.PathFinding{}
		}
		_ = enc.Encode(map[string]any{"workflow": a.Workflow, "signatures": sigs, "problems": problems, "paths": paths})
		return rcOK
	}
	agentwire.RenderWorkflow(stdout, a.Workflow, len(a.Workflow.Templates))
	if env != nil {
		fmt.Fprintf(stdout, "In a .paf with %d agent(s) and %d workflow(s); `tclaude paf inspect` shows the agents.\n", len(env.Manifest.Agents), len(env.Manifest.Workflows))
	}
	if len(a.Problems) > 0 {
		fmt.Fprintln(stdout, "Fails validation (it imports, but cannot run until fixed):")
		agentwire.RenderProblems(stdout, a.Problems)
	}
	if len(a.Paths) > 0 {
		fmt.Fprintln(stdout, "Paths from the machine it was exported on:")
		agentwire.RenderPaths(stdout, a.Paths)
	}
	if len(a.Signatures) == 0 {
		fmt.Fprintln(stdout, "Signature: none (valid but unverified)")
	}
	for _, s := range a.Signatures {
		fmt.Fprintf(stdout, "Signature: %s by key %s (this offline check does not say whose key it is; import shows that)\n", s.Status, agentwire.Shown(s.Signature.KeyID))
	}
	return rcOK
}

type processTemplatesImportParams struct {
	File     string   `pos:"true" help:"Path to a .pwf file, or a .paf carrying a workflow ('-' reads stdin)."`
	Workflow string   `long:"workflow" optional:"true" help:"Which workflow to import from a .paf that carries several (default: the first)."`
	Yes      bool     `long:"yes" short:"y" optional:"true" help:"Import after showing the review instead of stopping at the preview."`
	Replace  bool     `long:"replace" optional:"true" help:"Make the imported versions current where this node already has the template with different content."`
	Rename   bool     `long:"rename" optional:"true" help:"Import a template whose id this node already uses with different content under a new id (<id>-2, ...) instead of replacing it; references inside the workflow follow."`
	MapRole  []string `long:"map-role" optional:"true" help:"Use a local role for one the workflow asks for, as <workflow role>=<local role> (repeatable). Rewrites the imported steps' role and fallback profile."`
	Group    string   `long:"group" optional:"true" help:"Pin the imported process to this group's saved processes."`
	AskHuman string   `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (for example 30s). Capped at 300s; timeout means deny."`
}

func processTemplatesImportCmd() *cobra.Command {
	return boa.CmdT[processTemplatesImportParams]{
		Use:         "import",
		Short:       "Review and import a .pwf workflow file",
		Long:        "Shows who signed the workflow, what it needs and every command it would run, and what importing changes here. Without --yes it stops at that review. Importing stores templates only and never starts a run; starting one later asks you to authorize its program profiles. Requires process.templates.manage.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *processTemplatesImportParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *processTemplatesImportParams, _ *cobra.Command, _ []string) {
			os.Exit(runProcessTemplatesImport(p, os.Stdin, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runProcessTemplatesImport(p *processTemplatesImportParams, stdin io.Reader, stdout, stderr io.Writer) int {
	data, err := readWorkflowFile(p.File, stdin)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	ask, err := ParseAskHuman(p.AskHuman)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	choices, err := workflowImportChoices(p)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	var view agentwire.WorkflowImportJSON
	path := "/v1/process/import"
	if len(choices) > 0 {
		path += "?" + choices.Encode()
	}
	if err := DaemonPostRawWithOptions(path, pwf.MediaType, data, nil, &view, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	agentwire.RenderImportReview(stdout, p.File, &view)
	if view.Refused != "" {
		if p.Yes {
			fmt.Fprintf(stderr, "Error: %s\n", view.Refused)
			return rcInvalidArg
		}
		fmt.Fprintf(stdout, "Refused here: %s\n", view.Refused)
		return rcOK
	}
	if !p.Yes {
		fmt.Fprintln(stdout, "Preview only; nothing was imported. Re-run with --yes to import.")
		return rcOK
	}
	if view.Updates > 0 && !p.Replace {
		fmt.Fprintf(stderr, "Error: %d template(s) already exist here with different content; re-run with --replace to make the imported versions current, or --rename to import them under new ids.\n", view.Updates)
		return rcInvalidArg
	}
	choices.Set("apply", "1")
	choices.Set("review", view.ReviewDigest)
	if p.Replace {
		choices.Set("replace", "1")
	}
	path = "/v1/process/import?" + choices.Encode()
	if err := DaemonPostRawWithOptions(path, pwf.MediaType, data, nil, &view, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintf(stdout, "Imported %q. Start it with: tclaude process run %s\n", view.Title, agentwire.Shown(view.RootID))
	if view.Pinned {
		fmt.Fprintf(stdout, "Pinned to group %s.\n", agentwire.Shown(view.Group))
	}
	return rcOK
}

// workflowImportChoices are the importer's choices as the import's query.
// The daemon applies them to the preview and the apply alike, so the review
// shows exactly what an apply stores.
func workflowImportChoices(p *processTemplatesImportParams) (url.Values, error) {
	q := url.Values{}
	for _, m := range p.MapRole {
		from, to, ok := strings.Cut(m, "=")
		if !ok || strings.TrimSpace(from) == "" || strings.TrimSpace(to) == "" {
			return nil, fmt.Errorf("--map-role %q: want <workflow role>=<local role>", m)
		}
		q.Add("map", strings.TrimSpace(from)+"="+strings.TrimSpace(to))
	}
	if p.Rename {
		q.Set("rename", "1")
	}
	if g := strings.TrimSpace(p.Group); g != "" {
		q.Set("group", g)
	}
	if key := strings.TrimSpace(p.Workflow); key != "" {
		q.Set("workflow", key)
	}
	return q, nil
}
