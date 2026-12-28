package agent

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/common"
)

// `tclaude agent resources` — a group's resources (its drawing boards, the process
// templates pinned to it, its live pages) and their locks. Listing needs
// groups.resources.read in the group, which membership confers; locking and
// unlocking need groups.resources.lock in every group the resource belongs
// to, which only the operator grants.

func resourcesCmd() *cobra.Command {
	return boa.CmdT[struct{}]{
		Use:   "resources",
		Short: "List a group's resources, lock or unlock them, and delete them",
		Long: "A group's resources are its drawing boards, the process templates pinned to it and its live pages. " +
			"Its members read and change them by default (groups.resources.read / groups.resources.write, conferred by membership).\n\n" +
			"A locked resource stays readable, but no agent may change it, except one holding groups.resources.lock for it. " +
			"`lock` and `unlock` need groups.resources.lock in every group the resource belongs to; the operator grants it, " +
			"and also locks and unlocks from the dashboard.\n\n" +
			"A closed page stays in its group's Resources until someone deletes it. `rm` deletes a page or drawing board " +
			"as the dashboard's trash icon does (groups.resources.write; a locked one also needs groups.resources.lock). " +
			"Deleting is optional: keep what the operator may want to revisit.",
		ParamEnrich: common.DefaultParamEnricher(),
		SubCmds:     []*cobra.Command{resourcesLsCmd(), resourcesLockCmd(true), resourcesLockCmd(false), resourcesRmCmd()},
	}.ToCobra()
}

type resourcesLsParams struct {
	Group    string `pos:"true" help:"The group whose resources to list"`
	JSON     bool   `long:"json" help:"Print the daemon's JSON"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s'). Capped at 300s. Timeout = deny."`
}

func resourcesLsCmd() *cobra.Command {
	return boa.CmdT[resourcesLsParams]{
		Use:         "ls",
		Short:       "List a group's processes, drawing boards and pages, with their locks",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *resourcesLsParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *resourcesLsParams, _ *cobra.Command, _ []string) {
			os.Exit(runResourcesLs(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

type groupResourcesResp struct {
	Group     string `json:"group"`
	Processes []struct {
		TemplateID   string `json:"templateId"`
		Name         string `json:"name"`
		AgentsLocked bool   `json:"agentsLocked"`
		// CanLock is whether this caller may lock the template: in every
		// group it is pinned to, which the group's own CanLock does not say.
		CanLock bool `json:"canLock"`
	} `json:"processes"`
	DrawingBoards []struct {
		ID           string `json:"id"`
		Title        string `json:"title"`
		AgentsLocked bool   `json:"agentsLocked"`
	} `json:"drawingBoards"`
	Pages []struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		Owner        string `json:"owner"`
		State        string `json:"state"`
		AgentsLocked bool   `json:"agentsLocked"`
	} `json:"pages"`
	CanLock bool `json:"canLock"`
}

func runResourcesLs(p *resourcesLsParams, stdout, stderr io.Writer) int {
	ask, err := ParseAskHuman(p.AskHuman)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	var resp groupResourcesResp
	path := "/v1/groups/" + url.PathEscape(strings.TrimSpace(p.Group)) + "/resources"
	if err := agentwire.DaemonRequest(http.MethodGet, path, nil, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		return drawingBoardErr(stderr, err)
	}
	if p.JSON {
		return writeDrawingBoardJSON(stdout, resp)
	}
	printGroupResources(stdout, resp)
	return rcOK
}

// printGroupResources is resources ls's table and its lock hint.
func printGroupResources(stdout io.Writer, resp groupResourcesResp) {
	lock := func(locked bool) string {
		if locked {
			return "locked"
		}
		return "-"
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "KIND\tID\tNAME\tLOCKED")
	for _, r := range resp.Processes {
		fmt.Fprintf(tw, "process\t%s\t%s\t%s\n", r.TemplateID, r.Name, lock(r.AgentsLocked))
	}
	for _, r := range resp.DrawingBoards {
		fmt.Fprintf(tw, "drawing_board\t%s\t%s\t%s\n", r.ID, r.Title, lock(r.AgentsLocked))
	}
	for _, r := range resp.Pages {
		name := r.Owner + "/" + r.Name
		if r.State != "" && r.State != "open" {
			name += " (" + r.State + ")"
		}
		fmt.Fprintf(tw, "page\t%s\t%s\t%s\n", r.ID, name, lock(r.AgentsLocked))
	}
	_ = tw.Flush()
	if len(resp.Processes)+len(resp.DrawingBoards)+len(resp.Pages) == 0 {
		fmt.Fprintf(stdout, "Group %s has no resources.\n", resp.Group)
	}
	if resp.CanLock {
		fmt.Fprintln(stdout, "You hold groups.resources.lock here: `tclaude agent resources lock|unlock <kind> <id>`.")
		var elsewhere []string
		for _, r := range resp.Processes {
			if !r.CanLock {
				elsewhere = append(elsewhere, r.TemplateID)
			}
		}
		if len(elsewhere) > 0 {
			fmt.Fprintf(stdout, "Not process %s: also pinned to a group where you do not hold it.\n", strings.Join(elsewhere, ", "))
		}
	}
}

type resourcesLockParams struct {
	Kind     string `pos:"true" help:"process, drawing_board, page, or wheel (a wheel only for the operator)"`
	ID       string `pos:"true" help:"The template id, drawing board id or page id (as resources ls lists it), or the wheel id (as wheels ls lists it)"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s'). Capped at 300s. Timeout = deny."`
}

func resourcesLockCmd(lock bool) *cobra.Command {
	use, short := "lock", "Lock a resource against agent changes (needs groups.resources.lock)"
	if !lock {
		use, short = "unlock", "Unlock a resource (needs groups.resources.lock)"
	}
	return boa.CmdT[resourcesLockParams]{
		Use:   use,
		Short: short,
		Long: short + ".\n\nOnly the operator locks and unlocks a wheel, whatever an agent was granted: the entries of a locked " +
			"wheel go out as the operator's own words when their schedules and triggers draw from it.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *resourcesLockParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Kind).SetAlternatives([]string{"process", "drawing_board", "wheel", "page"})
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *resourcesLockParams, _ *cobra.Command, _ []string) {
			os.Exit(runResourcesLock(p, lock, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runResourcesLock(p *resourcesLockParams, lock bool, stdout, stderr io.Writer) int {
	ask, err := ParseAskHuman(p.AskHuman)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	kind := strings.TrimSpace(p.Kind)
	switch kind {
	case "process", "drawing_board", "wheel", "page":
	default:
		fmt.Fprintln(stderr, "Error: kind must be process, drawing_board, wheel or page")
		return rcInvalidArg
	}
	body := map[string]any{"kind": kind, "id": strings.TrimSpace(p.ID), "locked": lock}
	if err := agentwire.DaemonRequest(http.MethodPost, "/v1/resource-locks", body, nil, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		return drawingBoardErr(stderr, err)
	}
	if lock {
		fmt.Fprintf(stdout, "Locked %s %s: agents can still read it, but only holders of groups.resources.lock may change it.\n", strings.ReplaceAll(kind, "_", " "), p.ID)
	} else {
		fmt.Fprintf(stdout, "Unlocked %s %s.\n", strings.ReplaceAll(kind, "_", " "), p.ID)
	}
	return rcOK
}

type resourcesRmParams struct {
	Group    string `pos:"true" help:"The group the resource belongs to"`
	ID       string `pos:"true" help:"The page id or drawing board id, as resources ls lists it"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s'). Capped at 300s. Timeout = deny."`
}

func resourcesRmCmd() *cobra.Command {
	return boa.CmdT[resourcesRmParams]{
		Use:   "rm",
		Short: "Delete a group's page or drawing board (needs groups.resources.write)",
		Long: "Deletes a page (closing it first when it is open) or a drawing board of the group, as the dashboard's trash icon does. " +
			"It cannot be undone: a deleted page can no longer be reopened, and a drawing board's contents are gone. " +
			"Needs groups.resources.write in the group, which membership confers; a locked resource also needs groups.resources.lock, and another agent's open page also needs groups.pages.manage (deleting closes it). " +
			"Another agent's page is deleted with its shower told; delete your own with `tclaude agent page rm`. " +
			"Process templates are unpinned or deleted with `tclaude agent process-templates`.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *resourcesRmParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *resourcesRmParams, _ *cobra.Command, _ []string) {
			os.Exit(runResourcesRm(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runResourcesRm(p *resourcesRmParams, stdout, stderr io.Writer) int {
	ask, err := ParseAskHuman(p.AskHuman)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	group, id := strings.TrimSpace(p.Group), strings.TrimSpace(p.ID)
	var resp struct {
		Kind string `json:"kind"`
	}
	path := "/v1/groups/" + url.PathEscape(group) + "/resources/" + url.PathEscape(id)
	if err := agentwire.DaemonRequest(http.MethodDelete, path, nil, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		return drawingBoardErr(stderr, err)
	}
	fmt.Fprintf(stdout, "Deleted %s %s from group %s.\n", strings.ReplaceAll(resp.Kind, "_", " "), id, group)
	return rcOK
}
