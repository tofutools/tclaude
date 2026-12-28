package agent

import (
	"errors"
	"fmt"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"io"
	"slices"
	"strconv"
	"strings"
)

type chatChoices struct {
	Options []struct {
		Label string `json:"label"`
		Descr string `json:"description,omitempty"`
	} `json:"options"`
	Multi     bool   `json:"multi"`
	Recommend int    `json:"recommend,omitempty"`
	Asked     string `json:"asked"`
	CanPick   bool   `json:"can_pick"`
	Picked    []int  `json:"picked,omitempty"`
	PickedBy  string `json:"picked_by,omitempty"`
	Answer    string `json:"answer,omitempty"`
}

type chatPick struct {
	Question string   `json:"question"`
	Options  []int    `json:"options"`
	Labels   []string `json:"labels"`
	Was      []string `json:"was,omitempty"`
	Words    string   `json:"words"`
}

// printChoices lists the options under their question.
func printChoices(stdout io.Writer, p chatPost) {
	c := p.Choices
	if c == nil {
		return
	}
	for i, o := range c.Options {
		mark := " "
		if slices.Contains(c.Picked, i+1) {
			mark = "*"
		}
		line := fmt.Sprintf("  %s %d. %s", mark, i+1, agentwire.ChatLine(o.Label))
		if o.Descr != "" {
			line += ": " + agentwire.ChatLine(o.Descr)
		}
		if c.Recommend == i+1 {
			line += " (recommended)"
		}
		fmt.Fprintln(stdout, line)
	}
	if c.Answer != "" {
		fmt.Fprintf(stdout, "    * picked in %s\n", c.Answer)
	} else if c.CanPick {
		thread := p.Thread
		if thread == "" {
			thread = p.ID
		}
		fmt.Fprintf(stdout, "    Pick with: tclaude agent message %s --thread %s --pick 1. Or answer in words. To pick none: tclaude agent chat withdraw %s\n", p.ChannelID, thread, p.ID)
	}
}

// addChoices puts the options that the message gives, or picks, into the post.
func (p *messageParams) addChoices(payload map[string]any) error {
	if len(p.Option) == 0 && (p.Multi || p.Recommend != 0) {
		return errors.New("--multi and --recommend go with --option")
	}
	if len(p.Option) > 0 {
		if p.Ask == "" {
			return errors.New("--option goes with --ask: say who picks")
		}
		options, err := parseQuestionOptions(p.Option, "")
		if err != nil {
			return err
		}
		payload["options"], payload["multi"], payload["recommend"] = options, p.Multi, p.Recommend
	}
	if p.Pick == "" {
		return nil
	}
	if p.Thread == "" {
		return errors.New("--pick goes with --thread: the thread of the question")
	}
	var picked []int
	for word := range strings.SplitSeq(p.Pick, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(word))
		if err != nil {
			return fmt.Errorf("--pick takes the number of an option, as in --pick 2, not %q", p.Pick)
		}
		picked = append(picked, n)
	}
	payload["pick"] = picked
	return nil
}
