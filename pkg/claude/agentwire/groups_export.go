package agentwire

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// GroupLanding is one member's landing, as the daemon reports it.
type GroupLanding struct {
	Title         string          `json:"title"`
	SourceHarness string          `json:"source_harness"`
	Harness       string          `json:"harness"`
	Model         string          `json:"model,omitempty"`
	Rung          string          `json:"rung"`
	Warnings      []string        `json:"warnings,omitempty"`
	Posture       *landingPosture `json:"posture,omitempty"`
}

// landingPosture is how a landed member launches, as the daemon reports it.
type landingPosture struct {
	SandboxImplementation string   `json:"sandbox_implementation"`
	SandboxProfiles       []string `json:"sandbox_profiles,omitempty"`
	ResolvedBy            string   `json:"resolved_by,omitempty"`
	OpenCodeState         string   `json:"opencode_state,omitempty"`
	Refused               string   `json:"refused,omitempty"`
}

func (p *landingPosture) summary() string {
	if p == nil {
		return ""
	}
	if p.Refused != "" {
		return ", sandbox REFUSED: " + p.Refused
	}
	out := ", sandbox " + p.SandboxImplementation
	if len(p.SandboxProfiles) > 0 {
		out += " with " + strings.Join(p.SandboxProfiles, ", ")
	}
	if p.ResolvedBy != "" {
		out += " (" + p.ResolvedBy + ")"
	}
	if p.OpenCodeState != "" {
		out += ", " + p.OpenCodeState + " state"
	}
	return out
}

func (l GroupLanding) Summary() string {
	where := l.Harness
	if l.SourceHarness != "" && l.SourceHarness != l.Harness {
		where = l.SourceHarness + " -> " + l.Harness
	}
	if l.Model != "" {
		where += " (" + l.Model + ")"
	}
	return where + ", history " + l.Rung + l.Posture.summary()
}

// GroupInspection is the daemon's analysis of a group archive.
// listOrNone joins l, or says none.
func listOrNone(l []string) string {
	if len(l) == 0 {
		return "none"
	}
	return strings.Join(l, ", ")
}

type GroupInspection struct {
	Source          string `json:"source"`
	SourceGroup     string `json:"source_group"`
	FormatVersion   int    `json:"format_version"`
	SchemaVersion   int    `json:"schema_version"`
	SourceHome      string `json:"source_home"`
	SourceOS        string `json:"source_os"`
	ExportedAt      string `json:"exported_at"`
	AgentCount      int    `json:"agent_count"`
	MessageCount    int    `json:"message_count"`
	ConvCount       int    `json:"conv_count"`
	MissingConvs    int    `json:"missing_convs"`
	TargetName      string `json:"target_name"`
	TargetNameValid bool   `json:"target_name_valid"`
	TargetNameError string `json:"target_name_error"`
	GroupNameTaken  bool   `json:"group_name_taken"`
	// WriteProofDirs are where the caller has to show that it can write.
	WriteProofDirs []string `json:"write_proof_dirs,omitempty"`
	TargetDirError string   `json:"target_dir_error,omitempty"`
	ConvCollisions []struct {
		ConvID string `json:"conv_id"`
		Title  string `json:"title"`
	} `json:"conv_collisions"`
	Findings []struct {
		Kind      string   `json:"kind"`
		Count     int      `json:"count"`
		Locations []string `json:"locations"`
	} `json:"findings"`
	Signatures       []importSignature `json:"signatures,omitempty"`
	Landings         []GroupLanding    `json:"landings"`
	FileWarnings     []string          `json:"file_warnings"`
	Confirm          *importConfirm    `json:"confirm"`
	CarriedWorkflows []carriedWorkflow `json:"carried_workflows"`
	// Taskboard is the board setup the file carries (docs/taskboard.md).
	Taskboard *struct {
		Columns []struct {
			Slug  string `json:"slug"`
			Label string `json:"label"`
			State string `json:"state"`
		} `json:"columns"`
		BuiltinStates map[string]string `json:"builtin_states"`
		Set           []string          `json:"set"`
	} `json:"taskboard"`
	Chat string `json:"chat"`
}

// refused says why this node would refuse the import as asked.
func (insp *GroupInspection) refused() string {
	switch {
	case !insp.TargetNameValid:
		return "invalid group name: " + Shown(insp.TargetNameError)
	case insp.GroupNameTaken:
		return fmt.Sprintf("a group named %q already exists", insp.TargetName)
	case insp.TargetDirError != "":
		return Shown(insp.TargetDirError)
	}
	return ""
}

// RenderGroupInspection prints what a person reviews before importing a group.
func RenderGroupInspection(out io.Writer, insp *GroupInspection) {
	fmt.Fprintf(out, "Archive contents:\n")
	if insp.Source == "paf" {
		fmt.Fprintf(out, "  archive:        group PAF\n")
	}
	fmt.Fprintf(out, "  source group:   %s\n", Shown(insp.SourceGroup))
	fmt.Fprintf(out, "  agents:         %d\n", insp.AgentCount)
	fmt.Fprintf(out, "  messages:       %d\n", insp.MessageCount)
	if insp.Chat != "" {
		fmt.Fprintf(out, "  chat:           %s (leave it out with --no-chat)\n", Shown(insp.Chat))
	}
	fmt.Fprintf(out, "  conversations:  %d", insp.ConvCount)
	if insp.MissingConvs > 0 {
		fmt.Fprintf(out, " (%d with no .jsonl content)", insp.MissingConvs)
	}
	fmt.Fprintln(out)
	if insp.SourceOS != "" || insp.SourceHome != "" {
		fmt.Fprintf(out, "  source machine: %s, home %s\n", Shown(insp.SourceOS), Shown(insp.SourceHome))
	}
	if insp.ExportedAt != "" {
		fmt.Fprintf(out, "  exported at:    %s\n", Shown(insp.ExportedAt))
	}
	fmt.Fprintf(out, "  format version: %d\n", insp.FormatVersion)
	if len(insp.Signatures) == 0 {
		fmt.Fprintln(out, "  signature:      none (unverified)")
	}
	for _, sig := range insp.Signatures {
		fmt.Fprintf(out, "  signature:      %s, key %s (%s)\n", Shown(sig.Status), Shown(sig.KeyID), Shown(sig.Trust))
	}
	for _, w := range insp.CarriedWorkflows {
		fmt.Fprintf(out, "  also carries:   workflow %s, not imported here; review it with process-templates import --workflow %s\n", Shown(w.Root), Shown(w.Key))
	}
	if tb := insp.Taskboard; tb != nil {
		var cols []string
		for _, c := range tb.Columns {
			col := Shown(c.Label)
			if c.State != "" {
				col += " (" + Shown(c.State) + ")"
			}
			cols = append(cols, col)
		}
		opts := "none"
		if len(tb.Set) > 0 {
			opts = shownAll(tb.Set)
		}
		fmt.Fprintf(out, "  board setup:    columns %s; options %s (leave it out with --no-board-options)\n",
			listOrNone(cols), opts)
	}

	if len(insp.Findings) > 0 {
		fmt.Fprintf(out, "\nCredential scan (this node):\n")
		for _, f := range insp.Findings {
			fmt.Fprintf(out, "  %s: %d occurrence(s); first locations: %s\n", Shown(f.Kind), f.Count, shownAll(f.Locations))
		}
	}
	insp.Confirm.print(out)
	warnings := insp.FileWarnings
	if insp.Confirm != nil && insp.Confirm.CanKeep && len(insp.Confirm.Items) > 0 {
		warnings = insp.Confirm.Warnings
	}
	for _, w := range warnings {
		fmt.Fprintf(out, "\nWarning: %s\n", Shown(w))
	}
	if len(insp.Landings) > 0 {
		fmt.Fprintf(out, "\nMembers land:\n")
		for _, l := range insp.Landings {
			fmt.Fprintf(out, "  %s: %s\n", Shown(l.Title), Shown(l.Summary()))
			for _, w := range l.Warnings {
				fmt.Fprintf(out, "    warning: %s\n", Shown(w))
			}
		}
	}

	fmt.Fprintf(out, "\nWould import as: %s\n", Shown(insp.TargetName))
	switch {
	case !insp.TargetNameValid:
		fmt.Fprintf(out, "  REFUSED: invalid group name — %s\n", Shown(insp.TargetNameError))
	case insp.GroupNameTaken:
		fmt.Fprintf(out, "  REFUSED: a group named %q already exists — pass --as to import under a free name\n", insp.TargetName)
	default:
		fmt.Fprintf(out, "  OK: the name is free\n")
	}
	if insp.TargetDirError != "" {
		fmt.Fprintf(out, "  REFUSED: %s\n", Shown(insp.TargetDirError))
	}
	if len(insp.WriteProofDirs) > 0 {
		fmt.Fprintf(out, "  First the agent has to show that it can write in %s\n", shownAll(insp.WriteProofDirs))
	}

	if len(insp.ConvCollisions) > 0 {
		fmt.Fprintf(out, "\n%d conv-id(s) already exist locally — each would be imported as a fresh copy (-i-N):\n",
			len(insp.ConvCollisions))
		for _, c := range insp.ConvCollisions {
			fmt.Fprintf(out, "  %s  (%s)\n", Shown(ShortID(c.ConvID)), Shown(c.Title))
		}
	} else {
		fmt.Fprintf(out, "\nNo conv-id collisions — every conversation id would be preserved.\n")
	}
}

// GroupImportReview renders the daemon's group import preview as the CLI does,
// for an approval popup.
func GroupImportReview(preview []byte) (ImportReview, error) {
	var insp GroupInspection
	if err := json.Unmarshal(preview, &insp); err != nil {
		return ImportReview{}, err
	}
	var full, summary strings.Builder
	RenderGroupInspection(&full, &insp)
	fmt.Fprintf(&summary, "Group: %s, landing as %s\n", clipped(insp.SourceGroup), clipped(insp.TargetName))
	fmt.Fprintf(&summary, "Holds: %d agent(s), %d conversation(s), %d message(s)\n", insp.AgentCount, insp.ConvCount, insp.MessageCount)
	if insp.Chat != "" {
		fmt.Fprintf(&summary, "Chat: %s\n", clipped(insp.Chat))
	}
	summarizeSignatures(&summary, insp.Signatures)
	summarizeFindings(&summary, len(insp.Findings), func(i int) (string, int) { return insp.Findings[i].Kind, insp.Findings[i].Count })
	summarizeConfirm(&summary, insp.Confirm)
	summarizeWorkflows(&summary, insp.CarriedWorkflows)
	return ImportReview{Summary: summary.String(), Full: full.String(), Refused: insp.refused()}, nil
}
