package agent

import (
	"fmt"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// Behind a list of posts stands what the ids in them are: a thread, a board task, a channel
// or an agent.

var chatRefPattern = regexp.MustCompile(`\b(?:po|tk|ch|agt)_[0-9a-f]{8,32}\b`)

const chatRefsMax = 100

type chatRef struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Gone string `json:"gone"`
	// A post's.
	AuthorName string `json:"author_name"`
	Author     string `json:"author"`
	Outside    bool   `json:"outside"`
	Text       string `json:"text"`
	Done       bool   `json:"done"`
	// A task's.
	Title     string     `json:"title"`
	StageName string     `json:"stage_name"`
	Blocked   string     `json:"blocked"`
	Assignee  *chatNamed `json:"assignee"`
	// A channel's or an agent's, or that of the thread that a post starts.
	Name    string `json:"name"`
	Address string `json:"address"`
	Retired bool   `json:"retired"`
}

func (r chatRef) String() string {
	switch {
	case r.Gone != "":
		return "a " + r.Kind + ", " + r.Gone
	case r.Kind == "post":
		out := "post by "
		if r.Name != "" {
			out = "thread “" + agentwire.ChatLine(r.Name) + "”, by "
		}
		out += chatOnePost(chatAuthorMarked(r.AuthorName, r.Author, r.Outside), r.Text, false, 0)
		if r.Done {
			out += "  done"
		}
		return out
	case r.Kind == "task":
		out := "task: " + agentwire.ChatLine(r.Title) + " (" + agentwire.ChatLine(r.StageName)
		if r.Blocked != "" {
			out += ", blocked"
		}
		if r.Assignee != nil && r.Assignee.Name != "" {
			out += ", " + agentwire.ChatLine(r.Assignee.Name)
		}
		return out + ")"
	case r.Kind == "channel":
		return "channel " + agentwire.ChatLine(r.Address)
	case r.Kind == "agent" && r.Retired:
		return "agent " + agentwire.ChatLine(r.Name) + ", retired"
	case r.Kind == "agent":
		return "agent " + agentwire.ChatLine(r.Name)
	}
	return ""
}

// printChatRefs prints a line for each id in the posts' texts that is something the reader
// may see. What the list shows itself is left out.
func printChatRefs(stdout io.Writer, posts []chatPost) {
	var ids []string
	for _, p := range posts {
		if p.DeletedAt != "" {
			continue
		}
		for _, id := range chatRefPattern.FindAllString(agentwire.ChatWithoutCode(p.Body), -1) {
			if len(ids) < chatRefsMax && !slices.Contains(ids, id) && !slices.ContainsFunc(posts, func(p chatPost) bool { return p.ID == id }) {
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 0 {
		return
	}
	var out struct {
		Refs map[string]chatRef `json:"refs"`
	}
	// The posts are what was asked for: without this they are as good.
	if err := DaemonGet("/v1/chat/refs?ids="+url.QueryEscape(strings.Join(ids, ",")), &out); err != nil {
		return
	}
	head := "\nNamed here:\n"
	for _, id := range ids {
		if text := out.Refs[id].String(); text != "" {
			fmt.Fprintf(stdout, "%s  %s  %s\n", head, id, text)
			head = ""
		}
	}
}
