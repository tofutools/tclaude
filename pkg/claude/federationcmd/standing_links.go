package federationcmd

import (
	"errors"
	"fmt"
	"io"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
)

// standingLink is a link between a group here and one on the machine whose trust is changed, as
// the preview of the trust names it.
type standingLink struct {
	ID          string `json:"id"`
	Group       string `json:"group"`
	RemoteGroup string `json:"remote_group"`
	Direction   string `json:"direction"`
	Messages    bool   `json:"messages"`
	Channels    *bool  `json:"channels"`
}

func (l standingLink) opensChannels() bool { return l.Channels != nil && *l.Channels }

func (l standingLink) way() string {
	if l.Direction == "in" {
		return fmt.Sprintf("its group %q into %q", l.RemoteGroup, l.Group)
	}
	return fmt.Sprintf("%q into its group %q", l.Group, l.RemoteGroup)
}

func (l standingLink) carries() string {
	switch {
	case l.opensChannels() && l.Direction == "in":
		return fmt.Sprintf("messages, and the open chat channels of %q", l.Group)
	case l.opensChannels():
		return "messages, and that group's open chat channels"
	case l.Messages:
		return "messages only"
	}
	return "no messages"
}

// printLinksAgain says, before a machine is trusted again, which of its old links are live with it.
func printLinksAgain(w io.Writer, links []standingLink) {
	fmt.Fprintln(w, "This machine was trusted before. These links between groups are live again when you trust it:")
	for _, l := range links {
		fmt.Fprintf(w, "  %s: %s\n    remove it:     tclaude agent groups link rm %s %s\n", l.way(), l.carries(), clcommon.ShellQuoteArg(l.Group), l.ID)
		if l.opensChannels() {
			printMessagesOnly(w, l)
		}
	}
}

// canAskAboutLinks: links that are live again take a yes. Without a terminal nobody can give it,
// and the command must not wait for it.
func canAskAboutLinks(yes, terminal bool) error {
	if yes || terminal {
		return nil
	}
	return errors.New("not trusted, nothing was changed: the links above are live again with it, and there is no terminal here to confirm that on. Run it again with --yes to agree")
}

// printLinksKept says, once a machine is restricted, which of its links still open channels here.
func printLinksKept(w io.Writer, links []standingLink) {
	said := false
	for _, l := range links {
		if l.Direction != "in" || !l.opensChannels() {
			continue
		}
		if !said {
			fmt.Fprintln(w, "Its links between groups stay as they were set. These still open chat channels here to it:")
			said = true
		}
		fmt.Fprintf(w, "  %s: %s\n", l.way(), l.carries())
		printMessagesOnly(w, l)
	}
}

func printMessagesOnly(w io.Writer, l standingLink) {
	fmt.Fprintf(w, "    messages only: tclaude agent groups link set %s %s --channels off\n", clcommon.ShellQuoteArg(l.Group), l.ID)
}
