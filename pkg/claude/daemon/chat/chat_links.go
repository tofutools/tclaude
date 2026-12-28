package chat

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"unicode"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// Channels in a post (docs/chat-reference.md): #name of a channel in the same group, or the one
// channel of that name that the author can read elsewhere, #group/name, and #/name in no group. Which it
// means is found when the post is written, so that a rename does not lead astray. A
// reader is told only of those that they can read; all else stays the text that it is.

var chatLinkPattern = regexp.MustCompile(`#/?[\p{L}\p{N}]`)

// chatLinksIn finds the channels that the caller's post names. before are those of an
// edited post: such a name still means the same one.
func chatLinksIn(r *http.Request, by chatseam.Caller, body string, in *db.ChatChannel, before []db.ChatLink) ([]db.ChatLink, error) {
	if !chatLinkPattern.MatchString(body) || !chatLinkPattern.MatchString(agentwire.ChatWithoutCode(body)) {
		return nil, nil
	}
	var channels []*db.ChatChannel
	var err error
	if by.Here() {
		channels, err = chatSearchChannels(r, by)
	} else if channels, err = db.ListChatGroupChannels(in.GroupID, true); err == nil {
		// Of the group that the link leads to.
		channels, err = chatReadable(r, by, channels)
	}
	if err != nil {
		return nil, err
	}
	// The lowest rank has the name; "" is two of the same.
	type meant struct {
		id   string
		rank int
	}
	names := map[string]meant{}
	add := func(name string, c *db.ChatChannel, rank int) {
		name = agentwire.ChatFold(name)
		if had, ok := names[name]; ok && had.id != c.ID {
			if had.rank < rank {
				return
			}
			if had.rank == rank {
				names[name] = meant{"", rank}
				return
			}
		}
		names[name] = meant{c.ID, rank}
	}
	readable := map[string]bool{}
	for _, c := range channels {
		if c.Kind == db.ChatDirect || c.GroupDeleted() {
			continue
		}
		readable[c.ID] = true
		rank := 0
		if c.ReadOnly() {
			rank = 1
		}
		full := c.Name
		if c.Kind == db.ChatMain {
			full = db.ChatMainName
		}
		add(c.GroupName+"/"+full, c, rank)
		own := in.GroupID != 0 && c.GroupID == in.GroupID
		if !own {
			rank += 2
		} else if c.Kind == db.ChatMain {
			add(full, c, rank)
		}
		// "#4703" is a number of something.
		if strings.ContainsFunc(c.Name, func(r rune) bool { return !unicode.IsDigit(r) }) {
			add(c.Name, c, rank)
		}
	}
	for _, l := range before {
		if readable[l.Channel] {
			names[l.Text] = meant{id: l.Channel}
		}
	}
	var known []string
	for name := range names {
		known = append(known, name)
	}
	var out []db.ChatLink
	seen := map[string]bool{}
	for _, at := range agentwire.FindChatLinks(body, known) {
		if id := names[at.Text].id; id != "" && !seen[at.Text] {
			seen[at.Text] = true
			out = append(out, db.ChatLink{Text: at.Text, Channel: id})
		}
	}
	return out, nil
}

// chatLinkViews are the channels that each of the posts names, as far as the reader, an
// agent id or operator, can read them.
func chatLinkViews(reads func(*db.ChatChannel) (bool, error), posts []*db.ChatPost) (map[string][]agentwire.ChatLink, error) {
	links, err := db.ChatLinksOf(posts)
	if err != nil {
		return nil, err
	}
	channels := map[string]*db.ChatChannel{}
	out := map[string][]agentwire.ChatLink{}
	for post, list := range links {
		for _, l := range list {
			c, asked := channels[l.Channel]
			if !asked {
				if c, err = db.GetChatChannel(l.Channel); errors.Is(err, db.ErrChatChannelNotFound) {
					channels[l.Channel] = nil
					continue
				} else if err != nil {
					return nil, err
				}
				if can, err := reads(c); err != nil {
					return nil, err
				} else if !can {
					c = nil
				}
				channels[l.Channel] = c
			}
			if c != nil {
				out[post] = append(out[post], agentwire.ChatLink{Text: l.Text, ID: c.ID, Address: chatAddress(c), Name: c.Name, Group: c.GroupName, NoGroup: c.Ungrouped, Kind: c.Kind,
					Private: c.Private, ArchivedAt: core.Rfc3339(c.ArchivedAt)})
			}
		}
	}
	return out, nil
}

// chatReader says for chatLinkViews what the caller can read, whatever request it is.
func chatReader(by chatseam.Caller) func(*db.ChatChannel) (bool, error) {
	if by.Here() {
		return chatReaderOf(by.ID)
	}
	return func(c *db.ChatChannel) (bool, error) { return chatReads(nil, by, c) }
}

// chatReaderOf is chatReader for a participant of this machine.
func chatReaderOf(id string) func(*db.ChatChannel) (bool, error) {
	return func(c *db.ChatChannel) (bool, error) { return chatCanRead(id, c), nil }
}
