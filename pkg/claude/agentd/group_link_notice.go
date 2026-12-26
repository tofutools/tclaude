package agentd

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// tellOfGroupLinks tells the operator once which links between groups opened chat channels by
// an update. While the chat is off they open nothing, and it waits. done: nothing is left to tell.
func tellOfGroupLinks() (done bool, err error) {
	if !chatEnabled() {
		return false, nil
	}
	links, err := db.GroupLinksToTell()
	if err != nil {
		return false, err
	}
	if len(links) == 0 {
		return true, db.TellGroupLinks(nil)
	}
	names := loadGroupNames()
	var body strings.Builder
	body.WriteString("These links between groups were made for messages. Since this version they also open the open chat channels of the group that they lead to: the agents can read all of them and post there. Private channels stay closed.\n\n")
	for _, l := range links {
		who := "all agents of"
		if l.Mode == db.LinkModeOwnersToMembers {
			who = "the owners of"
		}
		fmt.Fprintf(&body, "- link %d: %s **%s** in the channels of **%s**\n", l.ID, who, names[l.FromGroupID], names[l.ToGroupID])
	}
	body.WriteString("\nNothing has to be done. To take the channels out of one, click \"chat channels\" at the link (Groups, then the links), or: `tclaude agent groups link set <group> <number> --channels off`. Messages go on as before.")
	err = db.TellGroupLinks(&db.HumanMessage{FromTitle: "tclaude update", Subject: "These links now cover open channels too", Body: body.String()})
	return err == nil, err
}

// runGroupLinkNotice tries it at the start and, as the chat can be switched on later, now and then.
func runGroupLinkNotice(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		done, err := tellOfGroupLinks()
		if err != nil {
			slog.Warn("links between groups: the operator could not be told", "error", err)
		} else if done {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
