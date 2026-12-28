package chat

import (
	"log/slog"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// settleChatUntold finds the questions that nobody will answer, as their machine did not take them
// or the link that opened the channel is gone. The thread says so, and an agent that asked is told
// once, as it may wait for the answer. It looks at what is stored, so that the thread says it after a
// stop too.
func settleChatUntold(now time.Time) {
	if !core.ChatMachinesOn() {
		return
	}
	open, err := db.ListChatAskedThere(now.Add(-core.FedMailTTL))
	if err != nil {
		slog.Warn("chat: the questions to linked machines could not be read", "error", err)
		return
	}
	for _, q := range open {
		if err := settleChatAskedThere(q); err != nil {
			slog.Warn("chat: whether a question reaches a linked machine could not be kept", "post", q.Question, "to", q.Participant, "error", err)
		}
	}
}

func settleChatAskedThere(q db.ChatAskedThere) error {
	c, err := db.GetChatChannel(q.Channel)
	if err != nil {
		return err
	}
	reaches, err := chatReachesThere(q.Participant, c, q.Thread)
	if err != nil {
		return err
	}
	why := ""
	switch {
	case !reaches:
		why = db.ChatUntoldClosed
	case q.Refused:
		// It may only have been held back here, while the channel was not open to them.
		again, err := db.SendChatNoticeAgain(q, time.Now())
		if err != nil {
			return err
		} else if !again {
			why = db.ChatUntoldRefused
		}
	}
	if why == q.Untold {
		return nil
	}
	changed, err := db.SetChatUntold(q, why)
	if err != nil || !changed || why == "" || q.Untold != "" {
		return err // told of it before
	}
	if by, err := chatseam.AgentHereByID(q.Asker); err != nil || !by.Agent() || !chatCanRead(q.Asker, c) {
		return err
	}
	who, what := core.NoticeName(core.ChatParticipantName(q.Participant), 2*core.NoticeNameMax), " was not told of your question "
	if why == db.ChatUntoldClosed {
		what = " can't read the channel any more, and will not answer your question "
	}
	chatTell(q.Asker, "No answer will come", who+what+q.Question+" in "+chatAddress(c)+", thread "+q.Thread+".\n\n"+
		"- Ask somebody else: `tclaude agent message "+c.ID+" --thread "+q.Thread+" --ask <name> \"…\"`\n"+
		"- Or end it: `tclaude agent chat withdraw "+q.Question+"`")
	return nil
}
