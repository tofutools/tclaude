package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/table"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/common"
)

// `tclaude agent profiles` — manage the spawn-profile library (JOH-210).
//
// A spawn profile is a named, reusable bundle of (most of) the spawn-agent
// dialog's fields — launch shape (harness/model/effort/sandbox/approval + the
// auto-review/trust-dir/remote-control toggles), identity (name/role/descr/
// initial message), and birth-time access (owner + permission overrides). The
// dashboard's spawn modal pre-fills from a profile client-side; this is the CLI
// twin of its Profiles editor, plus the source of the names you pass to
// `tclaude agent spawn --profile <name>`.
//
// Verbs: `ls`, `show`, `create`, `edit`, `rm`, `default` — the CLI twin of the dashboard's
// profile editor, mirroring `roles ls/show/create/edit/rm`. Reads (ls/show) are
// open; writes (create/edit/rm) rewrite shared spawn config and so are gated
// daemon-side on profiles.manage (effectively human-only — an agent without the
// slug gets a clean permission error). A profile carries multi-line/permission
// state, so like a role it is supplied as a JSON file (--file) rather than via
// a flag-per-field; the JSON round-trips `show --json`.
//
// profileJSON is the shared spawn-profile wire shape (agentwire.SpawnProfileJSON), so
// `show --json` round-trips exactly what the dashboard editor posts.
type profileJSON = agentwire.SpawnProfileJSON

func profilesCmd() *cobra.Command {
	return boa.CmdT[struct{}]{
		Use:   "profiles",
		Short: "Manage the spawn-profile library (reusable spawn-dialog field bundles)",
		Long: "List, inspect, create, edit and delete spawn profiles. A spawn profile is a named, reusable bundle of " +
			"the spawn-agent dialog's fields — a launch shape (harness/model/effort/sandbox/approval + toggles), " +
			"identity (name/role/descr/initial message) and birth-time access (owner + permission overrides). Pass a " +
			"profile name or alias to `tclaude agent spawn --profile <handle>` to pre-fill those fields; explicit spawn flags " +
			"override the profile, and the profile overrides the group / global / harness defaults.\n\n" +
			"The CLI twin of the dashboard's Profiles editor. Reads (ls / show) are open; writes (create / edit / rm) " +
			"are gated daemon-side on profiles.manage (effectively human-only). Mirrors `roles`.",
		ParamEnrich: common.DefaultParamEnricher(),
		SubCmds: []*cobra.Command{
			profilesLsCmd(),
			profilesShowCmd(),
			profilesDefaultCmd(),
			profilesCreateCmd(),
			profilesEditCmd(),
			profilesDisableCmd(),
			profilesEnableCmd(),
			profilesRmCmd(),
		},
	}.ToCobra()
}

// ---- global default ----

func profilesDefaultCmd() *cobra.Command {
	return boa.CmdT[struct{}]{
		Use:         "default",
		Short:       "Show, set or clear the global default spawn profile",
		Long:        "Manage the global default profile used after a group's own default. The dashboard's global profile picker edits this same server-persisted value.",
		ParamEnrich: common.DefaultParamEnricher(),
		SubCmds: []*cobra.Command{
			profilesDefaultShowCmd(),
			profilesDefaultSetCmd(),
			profilesDefaultClearCmd(),
		},
	}.ToCobra()
}

func profilesDefaultShowCmd() *cobra.Command {
	return boa.CmdT[struct{}]{
		Use:         "show",
		Short:       "Show the global default spawn profile",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(_ *struct{}, _ *cobra.Command, _ []string) {
			os.Exit(runProfilesDefaultShow(cliStdout, cliStderr))
		},
	}.ToCobra()
}

type profilesDefaultSetParams struct {
	Name     string `pos:"true" help:"Profile name (from 'tclaude agent profiles ls')."`
	AskHuman string `long:"ask-human" optional:"true" help:"When it gives more than you may give yourself, or on permission denial, ask the human via popup with this timeout (e.g. 60s). Capped at 300s; timeout means deny."`
}

func profilesDefaultSetCmd() *cobra.Command {
	return boa.CmdT[profilesDefaultSetParams]{
		Use:         "set",
		Short:       "Set the global default spawn profile",
		Long:        "Set the profile whose fields fill spawn parameters left blank by explicit flags, an explicit --profile and the target group's default profile. Gated on profiles.manage.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *profilesDefaultSetParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			boa.GetParamT(ctx, &p.Name).SetAlternativesFunc(completeSpawnProfileNames)
			return nil
		},
		RunFunc: func(p *profilesDefaultSetParams, _ *cobra.Command, _ []string) {
			os.Exit(runProfilesDefaultSet(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func profilesDefaultClearCmd() *cobra.Command {
	return boa.CmdT[struct{}]{
		Use:         "clear",
		Short:       "Clear the global default spawn profile",
		Long:        "Clear the global spawn-profile fallback. Gated on profiles.manage.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(_ *struct{}, _ *cobra.Command, _ []string) {
			os.Exit(runProfilesDefaultClear(cliStdout, cliStderr))
		},
	}.ToCobra()
}

type profilesDefaultResponse struct {
	Name string `json:"name"`
}

func runProfilesDefaultShow(stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var resp profilesDefaultResponse
	if err := agentwire.DaemonRequest(http.MethodGet, "/v1/spawn-profile-default", nil, &resp, agentwire.DaemonOpts{}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if resp.Name == "" {
		fmt.Fprintln(stdout, "(no global default spawn profile)")
	} else {
		fmt.Fprintln(stdout, resp.Name)
	}
	return rcOK
}

func runProfilesDefaultSet(p *profilesDefaultSetParams, stdout, stderr io.Writer) int {
	ask, err := ParseAskHuman(p.AskHuman)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		fmt.Fprintln(stderr, "Error: a profile name is required")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var resp profilesDefaultResponse
	if err := agentwire.DaemonRequest(http.MethodPut, "/v1/spawn-profile-default", map[string]string{"name": name}, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintf(stdout, "Global default profile set to %s\n", resp.Name)
	return rcOK
}

func runProfilesDefaultClear(stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	if err := agentwire.DaemonRequest(http.MethodDelete, "/v1/spawn-profile-default", nil, nil, agentwire.DaemonOpts{}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintln(stdout, "Global default profile cleared")
	return rcOK
}

// ---- ls ----

type profilesLsParams struct {
	JSON bool `long:"json" help:"Emit the complete profile list as JSON instead of a table."`
}

func profilesLsCmd() *cobra.Command {
	return boa.CmdT[profilesLsParams]{
		Use:         "ls",
		Short:       "List spawn profiles in the library",
		Long:        "Returns every spawn profile with its aliases, launch shape (harness/model/effort), and one-line description. With --json, emits the complete profiles as a JSON array.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *profilesLsParams, _ *cobra.Command, _ []string) {
			os.Exit(runProfilesLs(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runProfilesLs(p *profilesLsParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var profiles []profileJSON
	if err := agentwire.DaemonRequest(http.MethodGet, "/v1/spawn-profiles", nil, &profiles, agentwire.DaemonOpts{}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	sort.Slice(profiles, func(i, j int) bool { return profiles[i].Name < profiles[j].Name })
	if p.JSON {
		if profiles == nil {
			profiles = []profileJSON{}
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(profiles); err != nil {
			fmt.Fprintf(stderr, "Error: encoding profile JSON: %v\n", err)
			return rcIOFailure
		}
		return rcOK
	}
	if len(profiles) == 0 {
		fmt.Fprintln(stdout, "(no spawn profiles)")
		return rcOK
	}
	nameWidth := 16
	for _, p := range profiles {
		if width := table.StringWidth(p.Name); width > nameWidth {
			nameWidth = width
		}
	}
	fmt.Fprintf(stdout, "%s  %-22s  %-8s  %-12s  %-7s  %-36s  %s\n", table.PadRight("NAME", nameWidth), "ALIASES", "HARNESS", "MODEL", "EFFORT", "STATUS", "DESCR")
	fmt.Fprintln(stdout, strings.Repeat("─", 144+nameWidth-16))
	for _, p := range profiles {
		status := "enabled"
		if profileDisabledValue(&p) {
			status = "🚫 disabled: " + profileOneLine(p.DisabledReason)
		} else if p.OperatorOnly {
			status = "👤 operator only"
		}
		fmt.Fprintf(stdout, "%s  %-22s  %-8s  %-12s  %-7s  %-36s  %s\n",
			table.PadRight(p.Name, nameWidth), agentwire.Truncate(dash(strings.Join(p.Aliases, ", ")), 22), agentwire.Truncate(dash(p.Harness), 8), agentwire.Truncate(dash(p.Model), 12),
			agentwire.Truncate(dash(p.Effort), 7), agentwire.Truncate(status, 36), agentwire.Truncate(p.Descr, 30))
	}
	return rcOK
}

// dash renders "—" for an unset (blank) field in the ls table.
func dash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}

// ---- show ----

type profilesShowParams struct {
	Name string `pos:"true" help:"Profile name (from 'tclaude agent profiles ls')."`
	JSON bool   `long:"json" optional:"true" help:"Emit the raw profile JSON instead of the human-readable view (the same shape the dashboard editor posts)."`
}

func profilesShowCmd() *cobra.Command {
	return boa.CmdT[profilesShowParams]{
		Use:         "show",
		Short:       "Show one spawn profile in detail",
		Long:        "Prints a spawn profile's launch shape, identity defaults and birth-time access. With --json, emits the raw wire JSON.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *profilesShowParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Name).SetAlternativesFunc(completeSpawnProfileNames)
			return nil
		},
		RunFunc: func(p *profilesShowParams, _ *cobra.Command, _ []string) {
			os.Exit(runProfilesShow(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runProfilesShow(p *profilesShowParams, stdout, stderr io.Writer) int {
	name := strings.TrimSpace(p.Name)
	if name == "" {
		fmt.Fprintln(stderr, "Error: a profile name is required")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	prof, rc := fetchSpawnProfile(name, stderr)
	if rc != rcOK {
		return rc
	}
	if p.JSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(prof); err != nil {
			fmt.Fprintf(stderr, "Error: encoding profile JSON: %v\n", err)
			return rcIOFailure
		}
		return rcOK
	}
	printProfileHuman(stdout, *prof)
	return rcOK
}

// fetchSpawnProfile GETs one spawn profile by name (reads are open on the
// daemon). Returns a clear error on a missing profile so `spawn --profile foo`
// and `profiles show foo` fail fast with the same message. Assumes the caller
// already ran RequireDaemonOrExit.
func fetchSpawnProfile(name string, stderr io.Writer) (*profileJSON, int) {
	var prof profileJSON
	if err := agentwire.DaemonRequest(http.MethodGet, "/v1/spawn-profiles/"+url.PathEscape(name), nil, &prof, agentwire.DaemonOpts{}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return nil, MapDaemonErrorToRC(err)
	}
	return &prof, rcOK
}

// ---- create / edit ----

type profilesCreateParams struct {
	File     string `long:"file" short:"f" help:"Path to a profile JSON file ('-' reads stdin). The JSON shape matches 'profiles show <name> --json'."`
	AskHuman string `long:"ask-human" optional:"true" help:"When it gives more than you may give yourself, or on permission denial, ask the human via popup with this timeout (e.g. 60s). Capped at 300s; timeout means deny."`
}

func profilesCreateCmd() *cobra.Command {
	return boa.CmdT[profilesCreateParams]{
		Use:   "create --file <path>",
		Short: "Create a spawn profile from a JSON file",
		Long: "Reads a spawn-profile definition as JSON from --file (or --file - for stdin) and creates it. The JSON " +
			"shape is what 'profiles show <name> --json' emits: {name, aliases, harness, model, effort, sandbox, approval, " +
			"agent_name, role, descr, initial_message, startup_context, is_owner, permission_overrides, …}. A profile carries multi-line " +
			"and permission state, so it is supplied as a file rather than via flags. Gated on profiles.manage.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *profilesCreateParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *profilesCreateParams, _ *cobra.Command, _ []string) {
			os.Exit(runProfilesCreate(p, os.Stdin, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runProfilesCreate(p *profilesCreateParams, stdin io.Reader, stdout, stderr io.Writer) int {
	ask, err := ParseAskHuman(p.AskHuman)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	prof, rc := loadLibraryJSONFile[profileJSON]("profile", p.File, stdin, stderr)
	if rc != rcOK {
		return rc
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	prof.DisabledReason = canonicalProfileDisabledReason(prof.DisabledReason)
	var resp struct {
		ID                       int64        `json:"id"`
		Name                     string       `json:"name"`
		SupportsExplicitDisabled bool         `json:"supports_explicit_disabled"`
		Profile                  *profileJSON `json:"profile"`
	}
	if err := agentwire.DaemonRequest(http.MethodPost, "/v1/spawn-profiles", prof, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if rc := verifySubmittedDisabledState(prof, resp.Profile, resp.SupportsExplicitDisabled, stderr); rc != rcOK {
		return rc
	}
	fmt.Fprintf(stdout, "Created profile %q (#%d)\n", resp.Name, resp.ID)
	return rcOK
}

type profilesEditParams struct {
	Name     string `pos:"true" help:"Name of the profile to replace (from 'tclaude agent profiles ls')."`
	File     string `long:"file" short:"f" help:"Path to a profile JSON file ('-' reads stdin) holding the FULL new state."`
	AskHuman string `long:"ask-human" optional:"true" help:"When it gives more than you may give yourself, or on permission denial, ask the human via popup with this timeout (e.g. 60s). Capped at 300s; timeout means deny."`
}

func profilesEditCmd() *cobra.Command {
	return boa.CmdT[profilesEditParams]{
		Use:   "edit --file <path>",
		Short: "Replace a spawn profile from a JSON file",
		Long: "Replaces the named profile wholesale with the JSON in --file (or --file - for stdin) — a full replace, " +
			"not a field merge, so post the profile's complete desired state. The body's `name` may differ from <name> " +
			"to rename the profile. Typical loop: 'profiles show X --json > x.json', edit x.json, 'profiles edit X " +
			"--file x.json'. Gated on profiles.manage.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *profilesEditParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			boa.GetParamT(ctx, &p.Name).SetAlternativesFunc(completeSpawnProfileNames)
			return nil
		},
		RunFunc: func(p *profilesEditParams, _ *cobra.Command, _ []string) {
			os.Exit(runProfilesEdit(p, os.Stdin, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runProfilesEdit(p *profilesEditParams, stdin io.Reader, stdout, stderr io.Writer) int {
	ask, err := ParseAskHuman(p.AskHuman)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		fmt.Fprintln(stderr, "Error: a profile name is required")
		return rcInvalidArg
	}
	prof, rc := loadLibraryJSONFile[profileJSON]("profile", p.File, stdin, stderr)
	if rc != rcOK {
		return rc
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	prof.DisabledReason = canonicalProfileDisabledReason(prof.DisabledReason)
	var resp struct {
		ID                       int64        `json:"id"`
		Name                     string       `json:"name"`
		SupportsExplicitDisabled bool         `json:"supports_explicit_disabled"`
		Profile                  *profileJSON `json:"profile"`
	}
	if err := agentwire.DaemonRequest(http.MethodPatch, "/v1/spawn-profiles/"+url.PathEscape(name), prof, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if rc := verifySubmittedDisabledState(prof, resp.Profile, resp.SupportsExplicitDisabled, stderr); rc != rcOK {
		return rc
	}
	printLibraryUpdated(stdout, "profile", name, resp.Name)
	return rcOK
}

// ---- disable / enable ----

type profilesDisableParams struct {
	Name   string `pos:"true" help:"Profile name or alias to disable."`
	Reason string `long:"reason" optional:"true" help:"Why this profile is disabled. Shown by listings and spawn errors."`
}

func profilesDisableCmd() *cobra.Command {
	return boa.CmdT[profilesDisableParams]{
		Use:         "disable [--reason <text>]",
		Short:       "Disable a spawn profile without deleting it",
		Long:        "Keeps the profile listed, editable, exportable and referenced, but makes every spawn that would use it fail with the stored reason. Omit --reason to reuse the profile's remembered reason. Gated on profiles.manage.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *profilesDisableParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Name).SetAlternativesFunc(completeSpawnProfileNames)
			return nil
		},
		RunFunc: func(p *profilesDisableParams, _ *cobra.Command, _ []string) {
			os.Exit(runProfilesDisable(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

type profilesEnableParams struct {
	Name string `pos:"true" help:"Profile name or alias to re-enable."`
}

func profilesEnableCmd() *cobra.Command {
	return boa.CmdT[profilesEnableParams]{
		Use:         "enable",
		Short:       "Re-enable a disabled spawn profile",
		Long:        "Clears the disabled switch so existing references can spawn with the profile again. The reason is retained for a future disable. Gated on profiles.manage.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *profilesEnableParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Name).SetAlternativesFunc(completeSpawnProfileNames)
			return nil
		},
		RunFunc: func(p *profilesEnableParams, _ *cobra.Command, _ []string) {
			os.Exit(runProfilesEnable(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runProfilesDisable(p *profilesDisableParams, stdout, stderr io.Writer) int {
	name := strings.TrimSpace(p.Name)
	reason := canonicalProfileDisabledReason(p.Reason)
	if name == "" {
		fmt.Fprintln(stderr, "Error: a profile name is required")
		return rcInvalidArg
	}
	prof, rc := updateProfileDisabledState(name, true, reason, stderr)
	if rc != rcOK {
		return rc
	}
	fmt.Fprintf(stdout, "Disabled profile %q: %s\n", prof.Name, prof.DisabledReason)
	return rcOK
}

func runProfilesEnable(p *profilesEnableParams, stdout, stderr io.Writer) int {
	name := strings.TrimSpace(p.Name)
	if name == "" {
		fmt.Fprintln(stderr, "Error: a profile name is required")
		return rcInvalidArg
	}
	prof, rc := updateProfileDisabledState(name, false, "", stderr)
	if rc != rcOK {
		return rc
	}
	fmt.Fprintf(stdout, "Enabled profile %q\n", prof.Name)
	return rcOK
}

func updateProfileDisabledState(name string, disabled bool, reason string, stderr io.Writer) (*profileJSON, int) {
	reason = canonicalProfileDisabledReason(reason)
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return nil, rc
	}
	prof, rc := fetchSpawnProfile(name, stderr)
	if rc != rcOK {
		return nil, rc
	}
	prof.Disabled = profileDisabledPointer(disabled)
	if reason != "" {
		prof.DisabledReason = reason
	}
	if disabled && prof.DisabledReason == "" {
		fmt.Fprintln(stderr, "Error: --reason is required because this profile has no remembered disable reason")
		return nil, rcInvalidArg
	}
	var resp struct {
		ID                       int64        `json:"id"`
		Name                     string       `json:"name"`
		SupportsExplicitDisabled bool         `json:"supports_explicit_disabled"`
		Profile                  *profileJSON `json:"profile"`
	}
	if err := agentwire.DaemonRequest(http.MethodPatch, "/v1/spawn-profiles/"+url.PathEscape(name), prof, &resp, agentwire.DaemonOpts{}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return nil, MapDaemonErrorToRC(err)
	}
	if !resp.SupportsExplicitDisabled {
		fmt.Fprintln(stderr, "Error: the running tclaude agentd does not support explicit spawn-profile disabled state; restart it with the updated tclaude binary")
		return nil, rcIOFailure
	}
	if rc := verifySubmittedDisabledState(prof, resp.Profile, true, stderr); rc != rcOK {
		return nil, rc
	}
	return resp.Profile, rcOK
}

func canonicalProfileDisabledReason(reason string) string {
	reason = strings.ReplaceAll(reason, "\r\n", "\n")
	reason = strings.ReplaceAll(reason, "\r", "\n")
	return strings.TrimSpace(reason)
}

func profileDisabledPointer(disabled bool) *bool {
	return &disabled
}

func profileDisabledValue(profile *profileJSON) bool {
	if profile == nil {
		return false
	}
	if profile.Disabled != nil {
		return *profile.Disabled
	}
	// Compatibility with pre-v122 daemon responses and profile JSON files.
	return profile.DisabledReason != ""
}

func verifySubmittedDisabledState(requested, persisted *profileJSON, explicitDisabled bool, stderr io.Writer) int {
	needsExplicitState := requested.Disabled != nil || requested.DisabledReason != ""
	if !needsExplicitState {
		return rcOK
	}
	if !explicitDisabled || persisted == nil || persisted.Disabled == nil {
		fmt.Fprintln(stderr, "Error: the running tclaude agentd does not support explicit spawn-profile disabled state; restart it with the updated tclaude binary")
		return rcIOFailure
	}
	if *persisted.Disabled != profileDisabledValue(requested) || persisted.DisabledReason != requested.DisabledReason {
		fmt.Fprintln(stderr, "Error: the running tclaude agentd did not persist the requested spawn-profile state")
		return rcIOFailure
	}
	return rcOK
}

// ---- rm ----

type profilesRmParams struct {
	Name string `pos:"true" help:"Profile name to delete (from 'tclaude agent profiles ls')."`
}

func profilesRmCmd() *cobra.Command {
	return boa.CmdT[profilesRmParams]{
		Use:   "rm",
		Short: "Delete a spawn profile",
		Long: "Removes a spawn profile from the library. A group or the dashboard that names it as a default falls back " +
			"to blank spawn fields until re-pointed; agents already spawned are untouched. Gated on profiles.manage.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *profilesRmParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Name).SetAlternativesFunc(completeSpawnProfileNames)
			return nil
		},
		RunFunc: func(p *profilesRmParams, _ *cobra.Command, _ []string) {
			os.Exit(runProfilesRm(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runProfilesRm(p *profilesRmParams, stdout, stderr io.Writer) int {
	name := strings.TrimSpace(p.Name)
	if name == "" {
		fmt.Fprintln(stderr, "Error: a profile name is required")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	if err := agentwire.DaemonRequest(http.MethodDelete, "/v1/spawn-profiles/"+url.PathEscape(name), nil, nil, agentwire.DaemonOpts{}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintf(stdout, "Deleted profile %q\n", name)
	return rcOK
}

// printProfileHuman renders a spawn profile's human-readable detail view — the
// terminal-operator twin of the dashboard's profile-inspect panel. Pure (writer
// in) so it is unit-tested without a daemon. Only set fields are shown.
func printProfileHuman(w io.Writer, p profileJSON) {
	fmt.Fprintf(w, "Profile: %s\n", p.Name)
	if profileDisabledValue(&p) {
		fmt.Fprintln(w, "  status:  🚫 disabled")
		fmt.Fprintf(w, "  reason:  %s\n", p.DisabledReason)
	} else {
		if p.OperatorOnly {
			fmt.Fprintln(w, "  status:  👤 operator only")
		} else if p.DisabledReason != "" {
			fmt.Fprintln(w, "  status:  enabled")
		}
		if p.DisabledReason != "" {
			fmt.Fprintf(w, "  last disable reason: %s\n", p.DisabledReason)
		}
	}
	if len(p.Aliases) > 0 {
		fmt.Fprintf(w, "  aliases: %s\n", strings.Join(p.Aliases, ", "))
	}
	if p.Descr != "" {
		fmt.Fprintf(w, "  descr:   %s\n", p.Descr)
	}
	if p.StartupContext != "" {
		fmt.Fprintf(w, "  startup context: %d chars\n", len(p.StartupContext))
	}

	// Launch fields in a stable order.
	launch := []string{}
	for _, kv := range []struct{ k, v string }{
		{"harness", p.Harness}, {"model", p.Model}, {"effort", p.Effort},
		{"sandbox", p.Sandbox}, {"tools", p.ToolGovernance}, {"ask_user_question_timeout", p.AskUserQuestionTimeout},
		{"approval", p.Approval}, {"auto_compact_window", harness.FormatAutoCompactWindow(p.AutoCompactWindow)},
		{"sandbox_impl", p.SandboxImplementation},
	} {
		if kv.v != "" {
			launch = append(launch, kv.k+"="+kv.v)
		}
	}
	launch = append(launch, boolFlags([]struct {
		k string
		v *bool
	}{
		{"auto_review", p.AutoReview}, {"trust_dir", p.TrustDir}, {"remote_control", p.RemoteControl},
		{"auto_memory", p.AutoMemory},
		{"peer_messaging", p.PeerMessaging},
		{"ssh_workaround", p.SSHWorkaround},
	})...)
	// Spelled as the drive it picks rather than as an on/off toggle: "copilot_api
	// off" would read as a broken feature instead of the send-keys path.
	if p.CopilotAPI != nil {
		drive := "send-keys"
		if *p.CopilotAPI {
			drive = "api"
		}
		launch = append(launch, "copilot_drive="+drive)
	}
	if p.CodexAppServer != nil {
		drive := "send-keys"
		if *p.CodexAppServer {
			drive = "app-server"
		}
		launch = append(launch, "codex_drive="+drive)
	}
	if p.FastMode != nil {
		mode := "off"
		if *p.FastMode {
			mode = "on"
		}
		launch = append(launch, "fast_mode="+mode)
	}
	if len(launch) > 0 {
		fmt.Fprintf(w, "  launch:  %s\n", strings.Join(launch, " · "))
	}

	// Identity defaults.
	ident := []string{}
	if p.AgentName != "" {
		ident = append(ident, "name="+p.AgentName)
	}
	if p.Role != "" {
		ident = append(ident, "role="+p.Role)
	}
	roleRefs := p.RoleRefs
	if len(roleRefs) == 0 && p.RoleRef != "" {
		roleRefs = []string{p.RoleRef}
	}
	if len(roleRefs) > 0 {
		ident = append(ident, "roles="+strings.Join(roleRefs, ","))
	}
	if len(p.PromptRefs) > 0 {
		ident = append(ident, "prompts="+strings.Join(p.PromptRefs, ","))
	}
	if len(ident) > 0 {
		fmt.Fprintf(w, "  agent:   %s\n", strings.Join(ident, " · "))
	}

	// Dialog toggles.
	toggles := boolFlags([]struct {
		k string
		v *bool
	}{
		{"auto_focus", p.AutoFocus}, {"sync_worktree", p.SyncWorktree}, {"fetch_latest_worktree", p.FetchLatestWorktree},
		{"include_group_context", p.IncludeGroupDefaultContext},
	})
	if len(toggles) > 0 {
		fmt.Fprintf(w, "  toggles: %s\n", strings.Join(toggles, " · "))
	}

	// Birth-time access. IsOwner is tri-state: render yes/no for any set value
	// (an explicit false is a real, saved value distinct from unset) so the human
	// view matches --json and the boolFlags toggles above.
	if p.IsOwner != nil {
		state := "no"
		if *p.IsOwner {
			state = "yes"
		}
		fmt.Fprintf(w, "  owner:   %s\n", state)
	}
	if len(p.PermissionOverrides) > 0 {
		keys := make([]string, 0, len(p.PermissionOverrides))
		for k := range p.PermissionOverrides {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, k+"="+p.PermissionOverrides[k].Display())
		}
		fmt.Fprintf(w, "  perms:   %s\n", strings.Join(parts, ", "))
	}
	if trims := harness.FormatContextFeatures(p.ContextFeatures); trims != "" {
		fmt.Fprintf(w, "  context: %s\n", trims)
	}

	if msg := strings.TrimSpace(p.InitialMessage); msg != "" {
		fmt.Fprintln(w, "  initial message:")
		for _, line := range strings.Split(p.InitialMessage, "\n") {
			fmt.Fprintf(w, "    %s\n", line)
		}
	}
}

func profileOneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// boolFlags renders a set of tri-state toggles as "k=on"/"k=off", skipping
// unset (nil) ones — for the profile detail view.
func boolFlags(flags []struct {
	k string
	v *bool
}) []string {
	out := []string{}
	for _, f := range flags {
		if f.v == nil {
			continue
		}
		state := "off"
		if *f.v {
			state = "on"
		}
		out = append(out, f.k+"="+state)
	}
	return out
}
