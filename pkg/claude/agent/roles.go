package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/common"
)

// `tclaude agent roles` — the role library (JOH-240).
//
// A role is a named, reusable bundle of defaults a template roster agent can
// reference: a canonical role-brief (folded into the agent's startup context),
// and a default permission set. The CLI twin of the dashboard's
// Roles editor — a thin client over the daemon's /v1/roles endpoints.
//
// Verbs: ls, show, create, edit, rm. Writes are gated daemon-side on
// roles.manage (effectively human-only); reads (ls / show) are open.

// roleJSON mirrors the daemon's wire shape (see agentd/roles.go). create /
// edit accept this JSON via --file; show --json emits it.
type roleJSON struct {
	Name        string               `json:"name"`
	Descr       string               `json:"descr,omitempty"`
	Brief       string               `json:"brief,omitempty"`
	Permissions []db.PermissionGrant `json:"permissions"`
	CreatedAt   string               `json:"created_at,omitempty"`
	UpdatedAt   string               `json:"updated_at,omitempty"`
}

func rolesCmd() *cobra.Command {
	return boa.CmdT[struct{}]{
		Use:   "roles",
		Short: "Manage the role library (named, reusable agent-role defaults)",
		Long: "List, inspect, create, edit and delete roles. A role is a named bundle of defaults a template roster " +
			"agent can reference: a canonical role-brief (prepended to that agent's startup context) and a default permission set. " +
			"Launch shape is configured independently through spawn profiles. The " +
			"CLI twin of the dashboard's Roles editor.",
		ParamEnrich: common.DefaultParamEnricher(),
		SubCmds: []*cobra.Command{
			rolesLsCmd(),
			rolesShowCmd(),
			rolesCreateCmd(),
			rolesEditCmd(),
			rolesRmCmd(),
		},
	}.ToCobra()
}

// ---- ls ----

func rolesLsCmd() *cobra.Command {
	return boa.CmdT[struct{}]{
		Use:         "ls",
		Short:       "List roles in the library",
		Long:        "Returns every role with its permission count and one-line description.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(_ *struct{}, _ *cobra.Command, _ []string) {
			os.Exit(runRolesLs(cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runRolesLs(stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var roles []roleJSON
	if err := agentwire.DaemonRequest(http.MethodGet, "/v1/roles", nil, &roles, agentwire.DaemonOpts{}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if len(roles) == 0 {
		fmt.Fprintln(stdout, "(no roles)")
		return rcOK
	}
	nameWidth := 16
	for _, role := range roles {
		nameWidth = max(nameWidth, utf8.RuneCountInString(role.Name))
	}
	fmt.Fprintf(stdout, "%-*s  %-7s  %s\n", nameWidth, "NAME", "PERMS", "DESCR")
	fmt.Fprintln(stdout, strings.Repeat("─", 80))
	for _, rl := range roles {
		fmt.Fprintf(stdout, "%-*s  %-7d  %s\n",
			nameWidth, rl.Name, len(rl.Permissions), agentwire.Truncate(rl.Descr, 40))
	}
	return rcOK
}

// ---- show ----

type rolesShowParams struct {
	Name string `pos:"true" help:"Role name (from 'tclaude agent roles ls')."`
	JSON bool   `long:"json" optional:"true" help:"Emit the raw role JSON instead of the human-readable view. The JSON round-trips: edit it and feed it back via 'roles edit <name> --file -'."`
}

func rolesShowCmd() *cobra.Command {
	return boa.CmdT[rolesShowParams]{
		Use:         "show",
		Short:       "Show one role in detail",
		Long:        "Prints a role's brief and default permissions. With --json, emits the raw wire JSON — the same shape 'create' / 'edit' accept via --file.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *rolesShowParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Name).SetAlternativesFunc(completeRoleNames)
			return nil
		},
		RunFunc: func(p *rolesShowParams, _ *cobra.Command, _ []string) {
			os.Exit(runRolesShow(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runRolesShow(p *rolesShowParams, stdout, stderr io.Writer) int {
	name := strings.TrimSpace(p.Name)
	if name == "" {
		fmt.Fprintln(stderr, "Error: a role name is required")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var rl roleJSON
	if err := agentwire.DaemonRequest(http.MethodGet, "/v1/roles/"+url.PathEscape(name), nil, &rl, agentwire.DaemonOpts{}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if p.JSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rl); err != nil {
			fmt.Fprintf(stderr, "Error: encoding role JSON: %v\n", err)
			return rcIOFailure
		}
		return rcOK
	}
	printRoleHuman(stdout, rl)
	return rcOK
}

// printRoleHuman renders a role's human-readable detail view — name, descr,
// permission slugs and brief. This is the transparency floor for a
// terminal-driven operator: the same behavior/access preset the dashboard
// role-inspect panel surfaces.
// Pure (writer in) so it is unit-tested without a daemon.
func printRoleHuman(w io.Writer, rl roleJSON) {
	fmt.Fprintf(w, "Role: %s\n", rl.Name)
	if rl.Descr != "" {
		fmt.Fprintf(w, "  descr:   %s\n", rl.Descr)
	}
	if len(rl.Permissions) > 0 {
		fmt.Fprintf(w, "  perms:   %s\n", strings.Join(permissionGrantDisplays(rl.Permissions), ", "))
	}
	if brief := strings.TrimSpace(rl.Brief); brief != "" {
		fmt.Fprintln(w, "  brief:")
		for _, line := range strings.Split(rl.Brief, "\n") {
			fmt.Fprintf(w, "    %s\n", line)
		}
	}
}

// ---- create / edit ----

type rolesCreateParams struct {
	File     string `long:"file" short:"f" help:"Path to a role JSON file ('-' reads stdin). The JSON shape matches 'roles show <name> --json'."`
	AskHuman string `long:"ask-human" optional:"true" help:"When it gives more than you may give yourself, or on permission denial, ask the human via popup with this timeout (e.g. 60s). Capped at 300s; timeout means deny."`
}

func rolesCreateCmd() *cobra.Command {
	return boa.CmdT[rolesCreateParams]{
		Use:   "create --file <path>",
		Short: "Create a role from a JSON file",
		Long: "Reads a role definition as JSON from --file (or --file - for stdin) and creates it. The JSON shape is " +
			"what 'roles show <name> --json' emits: {name, descr, brief, permissions}. A role carries a multi-line brief, so it is supplied as a file rather " +
			"than via flags.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *rolesCreateParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *rolesCreateParams, _ *cobra.Command, _ []string) {
			os.Exit(runRolesCreate(p, os.Stdin, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runRolesCreate(p *rolesCreateParams, stdin io.Reader, stdout, stderr io.Writer) int {
	ask, err := ParseAskHuman(p.AskHuman)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	rl, rc := loadLibraryJSONFile[roleJSON]("role", p.File, stdin, stderr)
	if rc != rcOK {
		return rc
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var resp struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	if err := agentwire.DaemonRequest(http.MethodPost, "/v1/roles", rl, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintf(stdout, "Created role %q (#%d)\n", resp.Name, resp.ID)
	return rcOK
}

type rolesEditParams struct {
	Name     string `pos:"true" help:"Name of the role to replace (from 'tclaude agent roles ls')."`
	File     string `long:"file" short:"f" help:"Path to a role JSON file ('-' reads stdin) holding the FULL new state."`
	AskHuman string `long:"ask-human" optional:"true" help:"When it gives more than you may give yourself, or on permission denial, ask the human via popup with this timeout (e.g. 60s). Capped at 300s; timeout means deny."`
}

func rolesEditCmd() *cobra.Command {
	return boa.CmdT[rolesEditParams]{
		Use:   "edit --file <path>",
		Short: "Replace a role from a JSON file",
		Long: "Replaces the named role wholesale with the JSON in --file (or --file - for stdin) — a full replace, not " +
			"a field merge, so post the role's complete desired state. The body's `name` may differ from <name> to " +
			"rename the role. Typical loop: 'roles show X --json > x.json', edit x.json, 'roles edit X --file x.json'.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *rolesEditParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			boa.GetParamT(ctx, &p.Name).SetAlternativesFunc(completeRoleNames)
			return nil
		},
		RunFunc: func(p *rolesEditParams, _ *cobra.Command, _ []string) {
			os.Exit(runRolesEdit(p, os.Stdin, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runRolesEdit(p *rolesEditParams, stdin io.Reader, stdout, stderr io.Writer) int {
	ask, err := ParseAskHuman(p.AskHuman)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		fmt.Fprintln(stderr, "Error: a role name is required")
		return rcInvalidArg
	}
	rl, rc := loadLibraryJSONFile[roleJSON]("role", p.File, stdin, stderr)
	if rc != rcOK {
		return rc
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var resp struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	if err := agentwire.DaemonRequest(http.MethodPatch, "/v1/roles/"+url.PathEscape(name), rl, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	printLibraryUpdated(stdout, "role", name, resp.Name)
	return rcOK
}

// ---- rm ----

type rolesRmParams struct {
	Name string `pos:"true" help:"Role name to delete (from 'tclaude agent roles ls')."`
}

func rolesRmCmd() *cobra.Command {
	return boa.CmdT[rolesRmParams]{
		Use:   "rm",
		Short: "Delete a role",
		Long: "Removes a role from the library. Roles resolve at deploy time, so a delete is REFUSED while any template " +
			"still references the role — the error lists the referencing templates; edit them to drop or repoint the " +
			"reference first. A deleted canonical seed role reappears the next time the daemon opens the database (seeds " +
			"self-heal).",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *rolesRmParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Name).SetAlternativesFunc(completeRoleNames)
			return nil
		},
		RunFunc: func(p *rolesRmParams, _ *cobra.Command, _ []string) {
			os.Exit(runRolesRm(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runRolesRm(p *rolesRmParams, stdout, stderr io.Writer) int {
	name := strings.TrimSpace(p.Name)
	if name == "" {
		fmt.Fprintln(stderr, "Error: a role name is required")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	if err := agentwire.DaemonRequest(http.MethodDelete, "/v1/roles/"+url.PathEscape(name), nil, nil, agentwire.DaemonOpts{}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintf(stdout, "Deleted role %q\n", name)
	return rcOK
}

// permissionGrantDisplays renders a blueprint's default-grant list for a CLI
// summary. A scoped grant shows its narrowing inline — a reader must never be
// told an agent will be granted a slug without being told where.
func permissionGrantDisplays(grants []db.PermissionGrant) []string {
	out := make([]string, 0, len(grants))
	for _, grant := range grants {
		out = append(out, grant.Display())
	}
	return out
}
