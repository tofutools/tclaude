package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
)

// chatCrossed is what others wrote in the thread since the sender last read it.
type chatCrossed struct {
	Count  int        `json:"count"`
	Posts  []chatPost `json:"posts"`
	Thread string     `json:"thread"`
}

// crossedWord is what the daemon is to do then.
func crossedWord(force bool) string {
	if force {
		return "show"
	}
	return "hold"
}

// crossedUnknown: the running daemon is older than this command, and takes a post only without it.
func crossedUnknown(err error) bool {
	var de *agentwire.DaemonError
	return errors.As(err, &de) && de.Status == http.StatusBadRequest && strings.Contains(de.Msg, `unknown field "crossed"`)
}

func (c *chatCrossed) print(stdout io.Writer) {
	for _, p := range c.Posts {
		printChatPost(stdout, p)
	}
	if left := c.Count - len(c.Posts); left > 0 {
		where := "history"
		if c.Thread != "" {
			where = "thread " + chatArg(c.Thread)
		}
		fmt.Fprintf(stdout, "(%d older ones: tclaude agent chat %s)\n", left, where)
	}
}

func (c *chatCrossed) newPosts() string {
	where := "this conversation"
	if c.Thread != "" {
		where = "this thread"
	}
	if c.Count == 1 {
		return "1 new post in " + where
	}
	return fmt.Sprintf("%d new posts in %s", c.Count, where)
}

// printAfter says what is new after a post that was sent.
func (c *chatCrossed) printAfter(stdout io.Writer) {
	if c == nil || c.Count == 0 {
		return
	}
	fmt.Fprintf(stdout, "It is sent. There was %s that you had not read:\n", c.newPosts())
	c.print(stdout)
}

// chatHeldBack prints why a post was not sent, if that is what err says. The first and the last
// line both say so, as the output is often cut.
func chatHeldBack(err error, asJSON bool, stdout io.Writer) (rc int, held bool) {
	var de *agentwire.DaemonError
	if !errors.As(err, &de) || de.Code != "crossed" {
		return rcOK, false
	}
	var out struct {
		Crossed *chatCrossed `json:"crossed"`
	}
	if json.Unmarshal(de.Raw, &out) != nil || out.Crossed == nil {
		return rcOK, false
	}
	if asJSON {
		_ = printKnowledgeJSON(stdout, de.Raw)
		return rcIOFailure, true
	}
	fmt.Fprintf(stdout, "NOT SENT: %s since you last read it.\n", out.Crossed.newPosts())
	out.Crossed.print(stdout)
	fmt.Fprintln(stdout, "NOT SENT. If your answer still holds, send it again and it goes through (--force sends at once).")
	return rcIOFailure, true
}
