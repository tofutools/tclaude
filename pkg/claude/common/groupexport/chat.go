package groupexport

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Chat is what a group's file has of its chat: the open channels with their posts.
// Private channels, direct messages and the bytes of files never are in it. An older
// reader ignores it.
type Chat struct {
	Channels []ChatChannel `json:"channels"`
	// Agents gives the conversation, as elsewhere in the file, of the group's agents
	// that the posts name by their agent id. Everybody else in the posts is from
	// outside the file.
	Agents  map[string]string `json:"agents,omitempty"`
	LeftOut ChatLeftOut       `json:"left_out"`
}

// ChatLeftOut counts what the export left out.
type ChatLeftOut struct {
	PrivateChannels int `json:"private_channels,omitempty"`
	Files           int `json:"files,omitempty"`
	// Unreadable: an agent exported it, and only what it can read is here.
	Unreadable bool `json:"unreadable,omitempty"`
}

// ChatChannel is an open channel. The group's main one has no name.
type ChatChannel struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	Descr     string `json:"descr,omitempty"`
	CreatedBy string `json:"created_by,omitempty"`
	// Admins is null in a file from before channels had any: then it is who made it.
	Admins     []string `json:"admins"`
	CreatedAt  string   `json:"created_at"`
	ArchivedAt string   `json:"archived_at,omitempty"`
	// Posts are in the order they were written, answers included.
	Posts []ChatPost `json:"posts"`
}

// ChatPost is a post. A deleted one stays as a marker without text.
type ChatPost struct {
	ID string `json:"id"`
	// Root is the first post of the thread that an answer is in.
	Root       string `json:"root,omitempty"`
	Author     string `json:"author"`
	AuthorName string `json:"author_name,omitempty"`
	// Title is the subject of an answer by `agent reply --subject`.
	Title   string          `json:"title,omitempty"`
	Body    string          `json:"body"`
	Source  string          `json:"source,omitempty"`
	Asks    string          `json:"asks,omitempty"`
	Choices json.RawMessage `json:"choices,omitempty"`
	Pick    json.RawMessage `json:"pick,omitempty"`
	Waking  string          `json:"waking,omitempty"`
	// InReplyTo is the post of its thread that it answers.
	InReplyTo string     `json:"in_reply_to,omitempty"`
	Ended     *ChatEnded `json:"ended,omitempty"`
	// Ends: the post ended a question, and is no answer to another one.
	Ends     bool          `json:"ends,omitempty"`
	Mentions []ChatMention `json:"mentions,omitempty"`
	// Links are the channels that the text names, only those that are in the file.
	Links []ChatLink `json:"links,omitempty"`
	// Files are those that it had, which are not in the file.
	Files     []ChatFile `json:"files,omitempty"`
	CreatedAt string     `json:"created_at"`
	EditedAt  string     `json:"edited_at,omitempty"`
	DeletedAt string     `json:"deleted_at,omitempty"`
	// DoneBy and DoneAt are set when the thread that it starts is done.
	DoneBy string `json:"done_by,omitempty"`
	DoneAt string `json:"done_at,omitempty"`
	// StartedFor is the agent that the post is a task for, and StartFailed why it could not be
	// started.
	StartedFor  *ChatMention `json:"started_for,omitempty"`
	StartFailed string       `json:"start_failed,omitempty"`
	// ThreadName is what the thread that it starts is called.
	ThreadName string `json:"thread_name,omitempty"`
	// Copied is on a post that was copied into its thread from another one.
	Copied *ChatCopied `json:"copied,omitempty"`

	Reactions []ChatReaction `json:"reactions,omitempty"`
}

// ChatCopied says whose words a copied post has. Copy is the same for all that were copied at once,
// which are Of, and N counts them from 1.
type ChatCopied struct {
	Copy int64 `json:"copy"`
	N    int   `json:"n"`
	Of   int   `json:"of"`
	// Post is the original, only when it is in the file.
	Post       string `json:"post,omitempty"`
	Author     string `json:"author"`
	AuthorName string `json:"author_name,omitempty"`
	At         string `json:"at"`
}

// ChatReaction is one emoji by one participant.
type ChatReaction struct {
	Emoji string `json:"emoji"`
	ID    string `json:"id"`
	Name  string `json:"name,omitempty"`
	At    string `json:"at"`
}

type ChatMention struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// ChatLink is a channel, by its id in the file, and what the text calls it.
type ChatLink struct {
	Text    string `json:"text"`
	Channel string `json:"channel"`
}

type ChatFile struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
}

// Holds says what it has: "3 open channels, 412 posts".
func (c *Chat) Holds() string {
	posts := 0
	for _, ch := range c.Channels {
		for _, p := range ch.Posts {
			if p.DeletedAt == "" {
				posts++
			}
		}
	}
	return Count(len(c.Channels), "open channel") + ", " + Count(posts, "post")
}

// Summary is Holds with what was left out.
func (c *Chat) Summary() string {
	var out []string
	if c.LeftOut.Unreadable {
		out = append(out, "private channels and any that the agent cannot read")
	} else if n := c.LeftOut.PrivateChannels; n > 0 {
		out = append(out, Count(n, "private channel"))
	}
	if n := c.LeftOut.Files; n > 0 {
		out = append(out, Count(n, "file"))
	}
	return c.Holds() + "; left out: " + strings.Join(append(out, "direct messages"), ", ")
}

// Count writes a number with its noun.
func Count(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", n, noun)
}

// ChatEnded says that a question was ended without an answer.
type ChatEnded struct {
	By  string `json:"by"`
	Why string `json:"why,omitempty"`
	At  string `json:"at,omitempty"`
	// Explains: whoever ended it says in the thread what to do instead.
	Explains bool `json:"explains,omitempty"`
}
