package harness

import (
	"fmt"
	"sort"
	"strings"
)

// vibeOwnedFlag describes one Vibe option tclaude renders, records, or
// depends on not being moved behind its back.
type vibeOwnedFlag struct {
	axis   string
	remedy string
}

// vibeOwnedFlags is the audited pass-through set for Mistral Vibe, read from
// `vibe --help` at VibePinnedVersion. The reasoning is Copilot's (see
// ValidateLaunchExtraArgs): a pass-through arg naming an option tclaude
// renders, records or depends on produces a pane that disagrees with the
// record.
//
// Vibe parses its command line with clap: long options take `--x v` or
// `--x=v`, short options `-x v`, `-xv` or `-x=v`, boolean shorts may be
// grouped, and there is no camelCase, `--no-` negation or prefix inference.
// Keys are long names without the leading dashes.
var vibeOwnedFlags = map[string]vibeOwnedFlag{
	// Identity: which conversation, and which directory, the pane is.
	"continue":   {"which conversation the pane attaches to", vibeUseResume},
	"resume":     {"which conversation the pane attaches to", vibeUseResume},
	"session-id": {"the conversation id", vibeUseResume},
	"workdir":    {"the working directory", vibeUseDir},
	"worktree":   {"the working tree, and with it the working directory", vibeUseWorktree},

	// Headless mode and its budgets: the pane is interactive by construction.
	"prompt":             {"headless mode", vibeNoHeadless},
	"prompt-file":        {"headless mode", vibeNoHeadless},
	"output":             {"headless mode", vibeNoHeadless},
	"max-turns":          {"headless mode", vibeNoHeadless},
	"max-price":          {"headless mode", vibeNoHeadless},
	"max-tokens":         {"headless mode", vibeNoHeadless},
	"time-limit":         {"headless mode", vibeNoHeadless},
	"system-prompt-file": {"headless mode", vibeNoHeadless},

	// Metadata tclaude validates and records.
	"model":    {"the model", vibeUseModel},
	"thinking": {"the reasoning effort", vibeUseEffort},

	// Approval posture. An agent profile can also select an approval policy.
	"approval-policy": {"the approval policy", vibeNoApproval},
	"auto-approve":    {"the approval policy", vibeNoApproval},
	"yolo":            {"the approval policy", vibeNoApproval},
	"smart-approve":   {"the approval policy", vibeNoApproval},
	"agent":           {"the agent profile, which can select the approval policy", vibeNoApproval},

	// Runtime: options that print or set up and exit instead of starting the
	// TUI. (`--help`/`-h`/`--version` are routed to a direct run before a
	// launch is built; `-v` is not.)
	"version":       {"the pane's runtime (it prints a version and exits)", vibeNoRuntime},
	"setup":         {"the pane's runtime (it sets up an API key and exits)", vibeNoRuntime},
	"check-upgrade": {"the pane's runtime (it checks for an update and exits)", vibeNoRuntime},
}

// vibeShortFlags maps Vibe's single-letter aliases onto vibeOwnedFlags.
var vibeShortFlags = map[rune]string{
	'c': "continue",
	'p': "prompt",
	'v': "version",
}

// vibeValueOptions are Vibe options that are NOT audited and that take a
// value. When the value comes as the next argument it is that option's value,
// not a positional.
var vibeValueOptions = map[string]bool{
	"output-dir":     true,
	"enabled-tools":  true,
	"disabled-tools": true,
	"add-dir":        true,
}

// vibePositional is the audit entry for a bare argument. Vibe reads one
// positional as the initial prompt, which would replace the first turn
// tclaude submits, and one naming a subcommand (`mcp`, `config`, `logout`,
// `update`, `help`) runs that instead of the TUI.
var vibePositional = vibeOwnedFlag{
	axis:   "the submitted first turn (Vibe reads a positional argument as the initial prompt or a subcommand)",
	remedy: vibeUsePrompt,
}

// vibeEndOfOptions is the audit entry for a bare `--`: tclaude emits its own
// separator ahead of the first turn.
var vibeEndOfOptions = vibeOwnedFlag{
	axis:   "option parsing (tclaude emits its own -- ahead of the first turn)",
	remedy: "drop the separator; pass options directly",
}

const (
	vibeUseResume = "let tclaude own the conversation identity — it pins the id before the " +
		"pane starts and enrolls the agent against it; use `tclaude session new --harness vibe " +
		"-r <uuid>` to attach to a different conversation"
	vibeUseDir = "launch from the directory you want (`--dir` on `session new`); tclaude " +
		"starts the pane there and records it"
	vibeUsePrompt = "pass the first turn as the launch's initial message (`--initial-prompt` " +
		"on `session new`, `--initial-message` on `agent spawn`), which tclaude renders and records"
	vibeNoHeadless  = "a tclaude pane is interactive by construction, so drop the flag"
	vibeUseWorktree = "use tclaude's own worktree option, which creates the tree, launches the " +
		"pane inside it and records the directory it used"
	vibeUseModel   = "use tclaude's own `--model` option, which it validates and records"
	vibeUseEffort  = "use tclaude's own `--effort` option, which renders Vibe's --thinking and records it"
	vibeNoApproval = "tclaude does not model Vibe's approval policies yet, so there is no recorded " +
		"launch a pass-through approval option could agree with; set default_approval_policy " +
		"or default_agent in ~/.vibe/config.toml instead"
	vibeNoRuntime = "tclaude manages a local interactive Vibe TUI in a tmux pane; it has no " +
		"contract for a command that exits before the TUI starts"
)

// validateVibeExtraArgs is ValidateLaunchExtraArgs' Vibe arm.
func validateVibeExtraArgs(args []string) error {
	expectValue := false
	for _, arg := range args {
		token := strings.TrimSpace(arg)
		var (
			flag  string
			owned vibeOwnedFlag
			ok    bool
		)
		switch {
		case token == "--":
			flag, owned, ok = "--", vibeEndOfOptions, true
		case !strings.HasPrefix(token, "-") || token == "-":
			if expectValue {
				expectValue = false
				continue
			}
			flag, owned, ok = fmt.Sprintf("%q", arg), vibePositional, true
		default:
			flag, owned, ok = vibeOwnedArg(token)
			expectValue = !ok && vibeTakesNextValue(token)
		}
		if !ok {
			continue
		}
		return fmt.Errorf(
			"pass-through argument %s names %s, which tclaude renders, records or depends on for "+
				"this launch, so the pane would run differently from the launch that was written "+
				"down; %s (audited Vibe options: %s)",
			flag, owned.axis, owned.remedy, strings.Join(vibeOwnedFlagNames(), " "))
	}
	return nil
}

// vibeTakesNextValue reports whether an unaudited long option takes its value
// as the next argument.
func vibeTakesNextValue(token string) bool {
	name, ok := strings.CutPrefix(token, "--")
	return ok && !strings.Contains(name, "=") && vibeValueOptions[name]
}

// vibeOwnedArg reports whether one dash-led argument names an audited option.
// Every letter of a single-dash token is checked, which may over-refuse a
// value glued to a short flag but can never miss a grouped audited alias.
func vibeOwnedArg(token string) (string, vibeOwnedFlag, bool) {
	if name, ok := strings.CutPrefix(token, "--"); ok {
		if before, _, found := strings.Cut(name, "="); found {
			name = before
		}
		if owned, found := vibeOwnedFlags[name]; found {
			return "--" + name, owned, true
		}
		return "", vibeOwnedFlag{}, false
	}
	letters := strings.TrimPrefix(token, "-")
	if before, _, found := strings.Cut(letters, "="); found {
		letters = before
	}
	for _, r := range letters {
		if long, found := vibeShortFlags[r]; found {
			return "-" + string(r), vibeOwnedFlags[long], true
		}
	}
	return "", vibeOwnedFlag{}, false
}

func vibeOwnedFlagNames() []string {
	names := make([]string, 0, len(vibeOwnedFlags)+len(vibeShortFlags))
	for name := range vibeOwnedFlags {
		names = append(names, "--"+name)
	}
	for r := range vibeShortFlags {
		names = append(names, "-"+string(r))
	}
	sort.Strings(names)
	return names
}
