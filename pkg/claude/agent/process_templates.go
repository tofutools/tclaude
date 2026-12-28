package agent

import (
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
	"github.com/tofutools/tclaude/pkg/claude/process/model"
	"github.com/tofutools/tclaude/pkg/common"
)

// `tclaude agent process-templates` is the socket-authenticated authoring
// client for the same process-template REST handlers used by the dashboard.
// It intentionally has no run/instantiate/delete verb: authoring content must
// never execute it as a side effect.
func processTemplatesCmd() *cobra.Command {
	return boa.CmdT[struct{}]{
		Use:         "process-templates",
		Short:       "Author process templates through agentd",
		Long:        "List, show, validate, and CAS-save process-template YAML through agentd, and share processes as .pwf workflow files (export, inspect, import). Reads and export require process.templates.read; save and import require process.templates.manage. Saving or importing never executes or instantiates a process.",
		ParamEnrich: common.DefaultParamEnricher(),
		SubCmds: []*cobra.Command{
			processTemplatesLsCmd(),
			processTemplatesShowCmd(),
			processTemplatesValidateCmd(),
			processTemplatesSaveCmd(),
			processTemplatesExportCmd(),
			processTemplatesInspectCmd(),
			processTemplatesImportCmd(),
		},
	}.ToCobra()
}

// processTemplateVersionJSON and processTemplateListJSON mirror the shared
// GET /v1/process/templates response field for field. The table rendering below
// reads only a few of them, but `ls --json` re-serializes these values as the
// listing contract, so a field dropped here is a field silently withheld from
// machine consumers. Keep them in step with processTemplateVersionView and
// processTemplateListView in pkg/claude/daemon/processes/process_templates.go.
// Attribution is genuinely optional: legacy and hand-written versions carry no
// actor or authoredAt, so consumers must not require them.
type processTemplateVersionJSON struct {
	Ref          string     `json:"ref"`
	SemanticHash string     `json:"semanticHash"`
	SourceHash   string     `json:"sourceHash"`
	StoredAt     time.Time  `json:"storedAt"`
	Actor        string     `json:"actor,omitempty"`
	AuthoredAt   *time.Time `json:"authoredAt,omitempty"`
}

type processTemplateListJSON struct {
	ID            string                       `json:"id"`
	Name          string                       `json:"name,omitempty"`
	Description   string                       `json:"description,omitempty"`
	VersionCount  int                          `json:"versionCount"`
	LatestVersion processTemplateVersionJSON   `json:"latestVersion"`
	Versions      []processTemplateVersionJSON `json:"versions"`
	// Listed is false for a template saved to a group but not published.
	Listed bool `json:"listed"`
}

type processTemplateShowJSON struct {
	Source       string `json:"source"`
	SourceHash   string `json:"sourceHash"`
	SemanticHash string `json:"semanticHash"`
	CurrentRef   string `json:"currentRef"`
}

type processTemplateDiagJSON struct {
	Scope    string `json:"scope"`
	TargetID string `json:"targetId,omitempty"`
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Message  string `json:"message"`
}

type processTemplateValidateJSON struct {
	SourceHash   string                    `json:"sourceHash"`
	SemanticHash string                    `json:"semanticHash"`
	Diagnostics  []processTemplateDiagJSON `json:"diagnostics"`
}

type processTemplateSourceRequest struct {
	Source     string `json:"source"`
	SourceHash string `json:"sourceHash,omitempty"`
}

type processTemplatesLsParams struct {
	JSON     bool   `long:"json" help:"Output the whole listing as JSON instead of the human table."`
	Library  bool   `long:"library" help:"List only templates published to the library, leaving out group drafts."`
	All      bool   `long:"all" help:"Include group drafts (the default now; kept for existing scripts)."`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (for example 30s). Capped at 300s; timeout means deny."`
}

func processTemplatesLsCmd() *cobra.Command {
	return boa.CmdT[processTemplatesLsParams]{
		Use:         "ls",
		Short:       "List stored process templates",
		Long:        "Lists the stored process templates: the library and the drafts saved to a group but not published (marked draft, and \"listed\": false in --json), as a human table or as one JSON object with --json. --library leaves the drafts out. The listing is bounded, so --json emits the complete collection in one document; there is no streaming variant.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *processTemplatesLsParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *processTemplatesLsParams, _ *cobra.Command, _ []string) {
			os.Exit(runProcessTemplatesLs(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runProcessTemplatesLs(p *processTemplatesLsParams, stdout, stderr io.Writer) int {
	ask, err := ParseAskHuman(p.AskHuman)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var response struct {
		Templates []processTemplateListJSON `json:"templates"`
	}
	// Group drafts are listed by default: an agent asked to work on the draft
	// the operator has open must find it here, as the dashboard shows it.
	path := "/v1/process/templates?all=1"
	if p.Library && !p.All {
		path = "/v1/process/templates"
	}
	if err := agentwire.DaemonRequest(http.MethodGet, path, nil, &response, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if p.JSON {
		// The daemon always emits both collection keys, but keep an empty one as
		// "[]" rather than "null" so consumers can iterate them unconditionally.
		if response.Templates == nil {
			response.Templates = []processTemplateListJSON{}
		}
		for i := range response.Templates {
			if response.Templates[i].Versions == nil {
				response.Templates[i].Versions = []processTemplateVersionJSON{}
			}
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(response); err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return rcIOFailure
		}
		return rcOK
	}
	if len(response.Templates) == 0 {
		fmt.Fprintln(stdout, "No process templates.")
		return rcOK
	}
	for _, tmpl := range response.Templates {
		label := tmpl.Name
		if label == "" {
			label = "(unnamed)"
		}
		fmt.Fprintf(stdout, "%s\t%s\tversions=%d\tref=%s", tmpl.ID, label, tmpl.VersionCount, tmpl.LatestVersion.Ref)
		if tmpl.LatestVersion.Actor != "" {
			fmt.Fprintf(stdout, "\tactor=%s", tmpl.LatestVersion.Actor)
		}
		if !tmpl.Listed {
			fmt.Fprint(stdout, "\tdraft (saved to a group, not in the library)")
		}
		fmt.Fprintln(stdout)
		if tmpl.Description != "" {
			fmt.Fprintf(stdout, "  %s\n", tmpl.Description)
		}
	}
	return rcOK
}

type processTemplatesShowParams struct {
	ID       string `pos:"true" help:"Process-template id to show."`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (for example 30s). Capped at 300s; timeout means deny."`
}

func processTemplatesShowCmd() *cobra.Command {
	return boa.CmdT[processTemplatesShowParams]{
		Use:         "show",
		Short:       "Emit canonical YAML with CAS metadata",
		Long:        "Writes valid process-template YAML. The leading YAML comments carry currentRef, sourceHash, and semanticHash for the validate then CAS-save workflow.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *processTemplatesShowParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *processTemplatesShowParams, _ *cobra.Command, _ []string) {
			os.Exit(runProcessTemplatesShow(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runProcessTemplatesShow(p *processTemplatesShowParams, stdout, stderr io.Writer) int {
	id := strings.TrimSpace(p.ID)
	if id == "" {
		fmt.Fprintln(stderr, "Error: a process-template id is required")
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
	var response processTemplateShowJSON
	if err := agentwire.DaemonRequest(http.MethodGet, "/v1/process/templates/"+url.PathEscape(id), nil, &response, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	// Metadata is emitted as comments so redirecting stdout produces a valid,
	// directly editable YAML file rather than a mixed prose/document stream.
	fmt.Fprintf(stdout, "# tclaude currentRef: %s\n", response.CurrentRef)
	fmt.Fprintf(stdout, "# tclaude sourceHash: %s\n", response.SourceHash)
	fmt.Fprintf(stdout, "# tclaude semanticHash: %s\n", response.SemanticHash)
	fmt.Fprint(stdout, response.Source)
	if response.Source != "" && !strings.HasSuffix(response.Source, "\n") {
		fmt.Fprintln(stdout)
	}
	return rcOK
}

type processTemplatesValidateParams struct {
	File     string `long:"file" short:"f" help:"Path to process-template YAML ('-' reads stdin)."`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (for example 30s). Capped at 300s; timeout means deny."`
}

func processTemplatesValidateCmd() *cobra.Command {
	return boa.CmdT[processTemplatesValidateParams]{
		Use:         "validate --file <path>",
		Short:       "Validate process-template YAML through agentd",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *processTemplatesValidateParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *processTemplatesValidateParams, _ *cobra.Command, _ []string) {
			os.Exit(runProcessTemplatesValidate(p, os.Stdin, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runProcessTemplatesValidate(p *processTemplatesValidateParams, stdin io.Reader, stdout, stderr io.Writer) int {
	source, rc := loadProcessTemplateYAML(p.File, stdin, stderr)
	if rc != rcOK {
		return rc
	}
	ask, err := ParseAskHuman(p.AskHuman)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var response processTemplateValidateJSON
	if err := agentwire.DaemonRequest(http.MethodPost, "/v1/process/validate", processTemplateSourceRequest{Source: source}, &response, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	hasErrors := renderProcessTemplateDiagnostics(response.Diagnostics, stdout)
	fmt.Fprintf(stdout, "sourceHash=%s\nsemanticHash=%s\n", response.SourceHash, response.SemanticHash)
	if hasErrors {
		return rcInvalidArg
	}
	fmt.Fprintln(stdout, "Valid process template.")
	return rcOK
}

type processTemplatesSaveParams struct {
	File             string `long:"file" short:"f" help:"Path to process-template YAML ('-' reads stdin)."`
	ExpectSourceHash string `long:"expect-source-hash" optional:"true" help:"sourceHash from the latest show. Omit only when creating a new id."`
	AskHuman         string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (for example 30s). Capped at 300s; timeout means deny."`
}

func processTemplatesSaveCmd() *cobra.Command {
	return boa.CmdT[processTemplatesSaveParams]{
		Use:         "save --file <path> [--expect-source-hash <hash>]",
		Short:       "CAS-save process-template YAML",
		Long:        "Creates a new template when --expect-source-hash is omitted and the id does not exist. For edits, pass the sourceHash emitted by show; a stale hash is refused with re-show and merge guidance. An unfinished template with graph or semantic validation errors still saves as a work-in-progress draft (it cannot run until fixed); unknown fields, duplicate keys, and size-limit errors are refused because saving would drop them. Saving has no execution side effects.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *processTemplatesSaveParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *processTemplatesSaveParams, _ *cobra.Command, _ []string) {
			os.Exit(runProcessTemplatesSave(p, os.Stdin, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runProcessTemplatesSave(p *processTemplatesSaveParams, stdin io.Reader, stdout, stderr io.Writer) int {
	source, rc := loadProcessTemplateYAML(p.File, stdin, stderr)
	if rc != rcOK {
		return rc
	}
	parsed, err := model.Parse([]byte(source))
	if err != nil {
		fmt.Fprintf(stderr, "Error: --file is not parseable process-template YAML: %v\n", err)
		return rcInvalidArg
	}
	if renderLocalGraphCardinalityDiagnostics(parsed.Diagnostics, stderr) {
		return rcInvalidArg
	}
	if parsed.Template == nil {
		fmt.Fprintln(stderr, "Error: --file could not be decoded as a process template")
		return rcInvalidArg
	}
	id := strings.TrimSpace(parsed.Template.ID)
	if id == "" {
		fmt.Fprintln(stderr, "Error: process-template YAML must declare id")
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
	request := processTemplateSourceRequest{Source: source, SourceHash: strings.TrimSpace(p.ExpectSourceHash)}
	var response struct {
		Ref          string                    `json:"ref"`
		SemanticHash string                    `json:"semanticHash"`
		SourceHash   string                    `json:"sourceHash"`
		Actor        string                    `json:"actor"`
		Diagnostics  []processTemplateDiagJSON `json:"diagnostics"`
	}
	err = agentwire.DaemonRequest(http.MethodPost, "/v1/process/templates/"+url.PathEscape(id), request, &response, agentwire.DaemonOpts{AskHuman: ask})
	if err != nil {
		if renderProcessTemplateConflict(err, id, stderr) {
			return rcIOFailure
		}
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	hasErrors := renderProcessTemplateDiagnostics(response.Diagnostics, stdout)
	fmt.Fprintf(stdout, "Saved process template %q.\nref=%s\nsourceHash=%s\nsemanticHash=%s\nactor=%s\n",
		id, response.Ref, response.SourceHash, response.SemanticHash, response.Actor)
	if hasErrors {
		fmt.Fprintln(stdout, "Saved as a work-in-progress draft: it has validation errors and cannot run until they are fixed.")
	}
	return rcOK
}

func renderLocalGraphCardinalityDiagnostics(diagnostics model.Diagnostics, out io.Writer) bool {
	found := false
	for _, diagnostic := range diagnostics {
		switch diagnostic.Code {
		case model.DiagnosticCodeNormalizedNodeLimit, model.DiagnosticCodeNormalizedEdgeLimit,
			model.DiagnosticCodeGraphAliasLimit, model.DiagnosticCodeInvalidGraphKey,
			model.DiagnosticCodeInvalidGraphShape, model.DiagnosticCodeDiagnosticBudget:
			fmt.Fprintf(out, "%s %s [template] %s\n", strings.ToUpper(string(diagnostic.Severity)), diagnostic.Code, diagnostic.Message)
			found = true
		}
	}
	return found
}

func renderProcessTemplateConflict(err error, id string, stderr io.Writer) bool {
	var daemonErr *agentwire.DaemonError
	if !errors.As(err, &daemonErr) || daemonErr.Status != http.StatusConflict || daemonErr.Code != "process_template_conflict" {
		return false
	}
	var conflict struct {
		Error             string `json:"error"`
		Code              string `json:"code"`
		CurrentSourceHash string `json:"currentSourceHash"`
		CurrentRef        string `json:"currentRef"`
	}
	_ = json.Unmarshal(daemonErr.Raw, &conflict)
	fmt.Fprintf(stderr, "Error: %s (code=%s)\ncurrentRef=%s\ncurrentSourceHash=%s\n",
		conflict.Error, daemonErr.Code, conflict.CurrentRef, conflict.CurrentSourceHash)
	fmt.Fprintf(stderr, "Re-run 'tclaude agent process-templates show %s', merge your edit into that YAML, validate it, then save with --expect-source-hash %s. Never blind-overwrite a conflict.\n",
		id, conflict.CurrentSourceHash)
	return true
}

func renderProcessTemplateDiagnostics(diagnostics []processTemplateDiagJSON, out io.Writer) bool {
	hasErrors := false
	for _, diagnostic := range diagnostics {
		target := diagnostic.Scope
		if diagnostic.TargetID != "" {
			target += ":" + diagnostic.TargetID
		}
		fmt.Fprintf(out, "%s %s [%s] %s\n", strings.ToUpper(diagnostic.Severity), diagnostic.Code, target, diagnostic.Message)
		hasErrors = hasErrors || diagnostic.Severity == string(model.SeverityError)
	}
	return hasErrors
}

func loadProcessTemplateYAML(file string, stdin io.Reader, stderr io.Writer) (string, int) {
	if strings.TrimSpace(file) == "" {
		fmt.Fprintln(stderr, "Error: --file is required (path to process-template YAML, or - to read stdin)")
		return "", rcInvalidArg
	}
	var (
		data []byte
		err  error
	)
	if file == "-" {
		data, err = io.ReadAll(stdin)
	} else {
		data, err = os.ReadFile(file)
	}
	if err != nil {
		fmt.Fprintf(stderr, "Error: read process-template YAML: %v\n", err)
		return "", rcIOFailure
	}
	if len(data) > model.MaxProcessTemplateSourceBytes {
		fmt.Fprintln(stderr, "Error: process-template YAML exceeds the 4 MiB limit")
		return "", rcInvalidArg
	}
	return string(data), rcOK
}
