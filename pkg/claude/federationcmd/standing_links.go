package federationcmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
)

// standingLink is a link between a group here and one on the machine whose trust is changed, and
// what it carries at either level, as the preview of the trust names it.
type standingLink struct {
	ID           string       `json:"id"`
	Group        string       `json:"group"`
	RemoteGroup  string       `json:"remote_group"`
	Direction    string       `json:"direction"`
	Restricted   linkCarriage `json:"restricted"`
	Unrestricted linkCarriage `json:"unrestricted"`
}

type linkCarriage struct {
	Messages bool   `json:"messages"`
	Channels bool   `json:"channels"`
	Why      string `json:"why"`
}

func (l standingLink) at(level string) linkCarriage {
	if level == "unrestricted" {
		return l.Unrestricted
	}
	return l.Restricted
}

func (l standingLink) way() string {
	if l.Direction == "in" {
		return fmt.Sprintf("its group %q into %q", l.RemoteGroup, l.Group)
	}
	return fmt.Sprintf("%q into its group %q", l.Group, l.RemoteGroup)
}

func (l standingLink) carries(level string) string {
	c := l.at(level)
	switch {
	case c.Channels && l.Direction == "in":
		return fmt.Sprintf("messages, and the open chat channels of %q", l.Group)
	case c.Channels:
		return "messages, and that group's open chat channels"
	case c.Messages:
		return "messages only"
	case c.Why == "unshared":
		// The link itself is as it is for a machine that sees every group.
		return fmt.Sprintf("nothing until you share %q with it, then %s", l.Group, l.carries("unrestricted"))
	case c.Why == "unconfirmed":
		return "nothing until that machine confirms the link"
	case c.Why == "off":
		return "nothing, its messages are turned off here"
	}
	return "nothing"
}

// printLinksAgain says, before a machine is trusted again, what its old links carry with that.
func printLinksAgain(w io.Writer, links []standingLink, level string) {
	fmt.Fprintln(w, "This machine was trusted before, and these links between groups are still there. When you trust it, they carry:")
	for _, l := range links {
		fmt.Fprintf(w, "  %s: %s\n    remove it:     tclaude agent groups link rm %s %s\n", l.way(), l.carries(level), clcommon.ShellQuoteArg(l.Group), l.ID)
		if l.Unrestricted.Channels {
			printMessagesOnly(w, l)
		}
	}
}

// canAskAboutLinks: old links take a yes. Without a terminal nobody can give it, and the command
// must not wait for it.
func canAskAboutLinks(yes, terminal bool) error {
	if yes || terminal {
		return nil
	}
	return errors.New("not trusted, nothing was changed: it has old links between groups (above), and there is no terminal here to confirm that on. Run it again with --yes to agree")
}

// printLinksKept says, once a machine is restricted, which of its links still open channels here,
// and which carry nothing any more.
func printLinksKept(w io.Writer, links []standingLink) {
	part := func(title string, take func(standingLink) bool, line func(standingLink)) {
		said := false
		for _, l := range links {
			if l.Direction != "in" || !take(l) {
				continue
			}
			if !said {
				fmt.Fprintln(w, title)
				said = true
			}
			line(l)
		}
	}
	part("These links between groups stay as they were set, and still open chat channels here to it:",
		func(l standingLink) bool { return l.Restricted.Channels },
		func(l standingLink) {
			fmt.Fprintf(w, "  %s: %s\n", l.way(), l.carries("restricted"))
			printMessagesOnly(w, l)
		})
	part("These carry nothing from now on, messages neither, until you share the group with it:",
		func(l standingLink) bool { return l.Unrestricted.Messages && !l.Restricted.Messages },
		func(l standingLink) { fmt.Fprintf(w, "  %s, then %s\n", l.way(), l.carries("unrestricted")) })
}

func printMessagesOnly(w io.Writer, l standingLink) {
	fmt.Fprintf(w, "    messages only: tclaude agent groups link set %s %s --channels off\n", clcommon.ShellQuoteArg(l.Group), l.ID)
}

// linkAgain is a link that carried nothing before a change of trust or sharing, and does again.
type linkAgain struct {
	standingLink
	Machine  string `json:"machine"`
	Messages bool   `json:"messages"`
	Channels bool   `json:"channels"`
}

// printLinksWork says after a change which old links between groups work again with it.
func printLinksWork(w io.Writer, links []linkAgain) {
	if len(links) == 0 {
		return
	}
	fmt.Fprintln(w, "Old links between groups work again with this:")
	for _, l := range links {
		l.Restricted = linkCarriage{Messages: l.Messages, Channels: l.Channels}
		fmt.Fprintf(w, "  %s: %s: %s\n    remove it:     tclaude agent groups link rm %s %s\n", l.Machine, l.way(), l.carries("restricted"), clcommon.ShellQuoteArg(l.Group), l.ID)
		if l.Channels {
			printMessagesOnly(w, l.standingLink)
		}
	}
}

// printLinksWorkIn is printLinksWork for the answer of a command that prints it as JSON.
func printLinksWorkIn(w io.Writer, answer json.RawMessage) {
	var in struct {
		Links []linkAgain `json:"links_again"`
	}
	if json.Unmarshal(answer, &in) == nil {
		printLinksWork(w, in.Links)
	}
}
