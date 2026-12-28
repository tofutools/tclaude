package agentwire

import (
	"encoding/json"
	"fmt"
	"github.com/tofutools/tclaude/pkg/pwf"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// RenderPaths lists machine-specific paths. They come from the file, so each
// goes through shown.
func RenderPaths(out io.Writer, paths []pwf.PathFinding) {
	for _, p := range paths {
		why := "may not exist elsewhere"
		if p.Kind == pwf.PathHome {
			why = "reveals a username"
		}
		fmt.Fprintf(out, "  %s: %s (%s)\n", Shown(p.Where), Shown(p.Path), why)
	}
}

// RenderProblems lists what keeps a workflow from running as carried. Every
// string comes from the file (template ids, node paths), so each goes through
// shown.
func RenderProblems(out io.Writer, problems []string) {
	for _, p := range problems {
		fmt.Fprintf(out, "  %s\n", Shown(p))
	}
}

// WorkflowImportJSON mirrors the daemon's import preview (pwfImportView).
type WorkflowImportJSON struct {
	pwf.Workflow
	RootID     string            `json:"rootId"`
	Problems   []string          `json:"problems"`
	Paths      []pwf.PathFinding `json:"paths"`
	Signatures []importSignature `json:"signatures"`
	Templates  []struct {
		Ref        string `json:"ref"`
		ID         string `json:"id"`
		ImportRef  string `json:"importRef"`
		ImportID   string `json:"importId"`
		Head       bool   `json:"head"`
		Status     string `json:"status"`
		CurrentRef string `json:"currentRef"`
	} `json:"templates"`
	RoleMap []struct {
		Name   string   `json:"name"`
		Steps  []string `json:"steps"`
		Target string   `json:"target"`
		Mapped bool     `json:"mapped"`
		Known  bool     `json:"known"`
	} `json:"roleMap"`
	Group        string `json:"group"`
	Pinned       bool   `json:"pinned"`
	Refused      string `json:"refused"`
	Updates      int    `json:"updates"`
	Applied      bool   `json:"applied"`
	ReviewDigest string `json:"reviewDigest"`
	Envelope     *struct {
		Workflow  string `json:"workflow"`
		Workflows []struct {
			Key  string `json:"key"`
			Root string `json:"root"`
		} `json:"workflows"`
		Performers []struct {
			Target   string `json:"target"`
			AgentKey string `json:"agentKey"`
			Name     string `json:"name"`
			Harness  string `json:"harness"`
			History  bool   `json:"history"`
		} `json:"performers"`
	} `json:"envelope"`
}

// renderImportChanges prints the role mapping and what importing stores
// here, renamed and rewritten templates included.
func renderImportChanges(out io.Writer, view *WorkflowImportJSON) {
	if len(view.RoleMap) > 0 {
		fmt.Fprintln(out, "Roles here:")
		for _, r := range view.RoleMap {
			line := "  " + Shown(r.Name)
			if r.Mapped {
				line += " -> " + Shown(r.Target)
			}
			if !r.Known {
				line += " (nothing here has this role or profile yet; map it with --map-role " + Shown(r.Name) + "=<local>)"
			}
			fmt.Fprintln(out, line)
		}
	}
	fmt.Fprintln(out, "Templates:")
	for _, t := range view.Templates {
		line := fmt.Sprintf("  %-10s %s", Shown(t.Status), Shown(t.Ref))
		switch {
		case t.ImportID != "" && t.ImportID != t.ID:
			line += " as " + Shown(t.ImportRef) + " (renamed)"
		case t.ImportRef != "":
			line += " as " + Shown(t.ImportRef) + " (roles mapped)"
		}
		if t.CurrentRef != "" {
			line += " (here now: " + Shown(t.CurrentRef) + "; --rename imports it under a new id instead)"
		}
		fmt.Fprintln(out, line)
	}
	if view.Group != "" {
		fmt.Fprintf(out, "Pins the process to group %s.\n", Shown(view.Group))
	}
}

// RenderImportReview prints what a person reviews before importing: who signed
// the workflow, what it needs and every command it would run, and what
// importing changes here.
func RenderImportReview(out io.Writer, file string, view *WorkflowImportJSON) {
	RenderWorkflow(out, view.Workflow, len(view.Templates))
	if len(view.Signatures) == 0 {
		fmt.Fprintln(out, "Signature: none (unverified)")
	}
	for _, s := range view.Signatures {
		fmt.Fprintf(out, "Signature: %s, key %s (%s)\n", Shown(s.Status), Shown(s.KeyID), Shown(s.Trust))
	}
	if len(view.Problems) > 0 {
		fmt.Fprintln(out, "Fails validation (it imports, but cannot run until fixed here):")
		RenderProblems(out, view.Problems)
	}
	if len(view.Paths) > 0 {
		fmt.Fprintln(out, "Paths from the machine it was exported on (steps using them may need changing here):")
		RenderPaths(out, view.Paths)
	}
	renderImportChanges(out, view)
	renderWorkflowEnvelope(out, file, view)
}

// ImportReview is a workflow import's review for an approval popup.
type ImportReview struct {
	// Summary is what a person must not miss, for the top of the popup, where
	// no cut can reach it: the signer, how many commands, what changes here.
	Summary string
	// Full is the review the CLI prints.
	Full string
	// Refused says why this node would refuse the file.
	Refused string
}

// WorkflowImportReview renders the daemon's import preview as the CLI does, so
// the human approving an import sees what the agent asking for it sees.
func WorkflowImportReview(preview []byte) (ImportReview, error) {
	var view WorkflowImportJSON
	if err := json.Unmarshal(preview, &view); err != nil {
		return ImportReview{}, err
	}
	var full, summary strings.Builder
	RenderImportReview(&full, "<file>", &view)
	summarizeSignatures(&summary, view.Signatures)
	fmt.Fprintf(&summary, "Commands it can run: %d\n", len(view.Programs))
	changes := map[string]int{}
	for _, t := range view.Templates {
		changes[t.Status]++
	}
	var counts []string
	for _, status := range slices.Sorted(maps.Keys(changes)) {
		counts = append(counts, fmt.Sprintf("%d %s", changes[status], Shown(status)))
	}
	fmt.Fprintf(&summary, "Templates: %s\n", strings.Join(counts, ", "))
	if view.Envelope != nil && len(view.Envelope.Performers) > 0 {
		fmt.Fprintf(&summary, "The file also ships %d agent(s); importing the workflow lands none of them.\n", len(view.Envelope.Performers))
	}
	if view.Group != "" {
		fmt.Fprintf(&summary, "Pins the process to group %s.\n", Shown(view.Group))
	}
	return ImportReview{Summary: summary.String(), Full: full.String(), Refused: Shown(view.Refused)}, nil
}

// renderWorkflowEnvelope says what else a .paf holds. Importing the workflow
// lands none of it, so it names the command that would.
func renderWorkflowEnvelope(out io.Writer, file string, view *WorkflowImportJSON) {
	env := view.Envelope
	if env == nil {
		return
	}
	for _, wf := range env.Workflows {
		if wf.Key != env.Workflow {
			fmt.Fprintf(out, "Also in this file: workflow %s (--workflow %s)\n", Shown(wf.Root), Shown(wf.Key))
		}
	}
	if len(env.Performers) == 0 {
		return
	}
	fmt.Fprintln(out, "Agents shipped for its roles (importing the workflow lands none of them):")
	for _, p := range env.Performers {
		briefed := "no conversation"
		if p.History {
			briefed = "with its conversation"
		}
		fmt.Fprintf(out, "  %s: %s on %s, %s\n", Shown(p.Target), Shown(p.Name), Shown(p.Harness), briefed)
		fmt.Fprintf(out, "    land it, with its own review: tclaude paf import --file %s --agent %s --role %s --group <group> --cwd <dir>\n",
			strconv.Quote(file), Shown(p.AgentKey), strconv.Quote(p.Target))
	}
}

// Shown makes a file-controlled string safe to print in a review: anything
// with control characters (which could redraw the terminal and fake what the
// review says) or format characters (bidi overrides, which make a browser show
// a command other than the one that runs) is shown quoted, escapes visible.
func Shown(v string) string {
	for _, r := range v {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return strconv.Quote(v)
		}
	}
	return v
}

func shownAll(vs []string) string {
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = Shown(v)
	}
	return strings.Join(out, ", ")
}

// RenderWorkflow prints the review a person needs before trusting a
// workflow: what it is, its inputs, the roles it asks for, every command it
// would run, and the steps that are not portable. Every string comes from
// the file, so each goes through shown.
func RenderWorkflow(out io.Writer, wf pwf.Workflow, templates int) {
	fmt.Fprintf(out, "Workflow: %s\n", Shown(wf.Title))
	if wf.Summary != "" {
		fmt.Fprintf(out, "  %s\n", Shown(wf.Summary))
	}
	if wf.Author != "" {
		fmt.Fprintf(out, "Author: %s (as the file says)\n", Shown(wf.Author))
	}
	if wf.Licence != "" {
		fmt.Fprintf(out, "Licence: %s\n", Shown(wf.Licence))
	}
	fmt.Fprintf(out, "Root: %s (%d template(s))\n", Shown(wf.Root), templates)
	if len(wf.Params) > 0 {
		fmt.Fprintln(out, "Inputs:")
		for _, p := range wf.Params {
			req := ""
			if p.Required {
				req = ", required"
			}
			fmt.Fprintf(out, "  %s (%s%s)\n", Shown(p.Name), Shown(p.Type), req)
		}
	}
	if len(wf.Roles) > 0 {
		fmt.Fprintln(out, "Agent roles:")
		for _, r := range wf.Roles {
			fmt.Fprintf(out, "  %s: %s\n", Shown(r.Name), shownAll(r.Steps))
		}
	}
	if len(wf.Humans) > 0 {
		fmt.Fprintf(out, "Asks you: %s\n", shownAll(wf.Humans))
	}
	if len(wf.Programs) == 0 {
		fmt.Fprintln(out, "Commands: none")
	} else {
		fmt.Fprintln(out, "Commands it would run (each needs its profile authorized when a run starts):")
		for _, p := range wf.Programs {
			args := make([]string, len(p.Args))
			for i, a := range p.Args {
				args[i] = Shown(a)
			}
			fmt.Fprintf(out, "  %s [%s]: %s\n", Shown(p.Step), Shown(p.Profile), strings.TrimSpace(Shown(p.Run)+" "+strings.Join(args, " ")))
		}
	}
	for _, a := range wf.Assignees {
		fmt.Fprintf(out, "Not portable: %s name agent %s\n", shownAll(a.Steps), strconv.Quote(a.Name))
	}
}
