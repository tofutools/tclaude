package chat

import (
	"cmp"
	"log/slog"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// decideChatNow is decideChat at the daemon's start. If it fails, the chat stays off until the next one.
func decideChatNow() {
	if err := decideChat(); err != nil {
		slog.Warn("chat: not decided whether it is on, so it stays off until the daemon starts again", "error", err)
	}
}

// decideChat settles features.chat where it says nothing: on, but off where the chat was on once,
// as switching it off took the key away until now. From then on it always says what holds.
//
// Coming on by itself, it opens nothing to the machines that are linked already, and that is
// done before it is on. One message tells of it, but not on a new installation.
func decideChat() error {
	cfg, err := config.Load()
	if err != nil || cfg.ChatDecided() {
		return err
	}
	used, err := db.ChatWasUsed()
	if err != nil {
		return err
	}
	shut := false
	if !used {
		if shut, err = db.ShutChatToMachines(); err != nil {
			return err
		}
	}
	decided := false
	if _, err := config.Update(func(cfg *config.Config, loadErr error) error {
		if loadErr != nil {
			return loadErr
		}
		if decided = !cfg.ChatDecided(); decided {
			cfg.Features = cmp.Or(cfg.Features, &config.FeaturesConfig{})
			cfg.Features.Chat = new(!used)
		}
		return nil
	}); err != nil {
		return err
	}
	slog.Info("chat: decided", "on", !used, "decided_here", decided)
	if used || !decided {
		return nil
	}
	if old, err := db.AnyAgents(); err != nil || !old {
		return err
	}
	body := "The chat is on since this version: channels, threads and direct messages for you and your agents, in the Chat tab. Agents that are running go on as they are.\n\n" +
		"- The task that you start an agent with becomes a thread in its group's channel, and the agent reads and answers it there. To leave that out for a group: \"Chat threads for tasks\" in its settings.\n" +
		"- To switch it off: Config > Chat.\n" +
		"- So that your agents know how to use it, press the button at \"Agents' skill\" there, or run `tclaude setup --install-chat-skills`."
	if shut {
		body += "\n- The machines that you have linked see nothing of it. To open it to one, use \"chat channels\" at a link between groups, or `tclaude federation human-chat <machine> on` for what waits for you."
	}
	// Stored only: no popup and no push.
	_, err = db.InsertHumanMessage(&db.HumanMessage{FromTitle: "tclaude update", Subject: "The chat is on now", Body: body})
	return err
}
