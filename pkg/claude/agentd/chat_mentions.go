package agentd

import (
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// Names in a post (docs/chat.md): @name of an agent in the channel's group,
// @operator, @agt_… of any agent that can read the channel, and @channel for
// everybody. What cannot be resolved is told to the sender and stays text.

const chatMaxUnresolved = 10

// chatParticipant is somebody that a post can name.
type chatParticipant struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// chatParticipantName is what a participant is called now, its id when it has
// no name.
func chatParticipantName(id string) string {
	if !strings.HasPrefix(id, "agt_") {
		return id
	}
	if conv, err := db.CurrentConvForAgent(id); err == nil && conv != "" {
		if name := convDisplayTitle(conv); name != "" {
			return name
		}
	}
	return id
}

// chatRoster lists who can be named in the channel by name: the members and
// owners of its group, and the operator.
func chatRoster(c *db.ChatChannel) ([]chatParticipant, error) {
	out := []chatParticipant{{ID: db.ChatOperator, Name: db.ChatOperator}}
	if c.GroupID == 0 {
		return out, nil
	}
	members, err := db.ListAgentGroupMembers(c.GroupID)
	if err != nil {
		return nil, err
	}
	owners, err := db.ListAgentGroupOwners(c.GroupID)
	if err != nil {
		return nil, err
	}
	convs := []string{}
	for _, m := range members {
		convs = append(convs, m.ConvID)
	}
	for _, o := range owners {
		convs = append(convs, o.ConvID)
	}
	slices.Sort(convs)
	for _, conv := range slices.Compact(convs) {
		id, err := db.AgentIDForConv(conv)
		if err != nil {
			return nil, err
		}
		if name := convDisplayTitle(conv); id != "" && name != "" {
			out = append(out, chatParticipant{ID: id, Name: name})
		}
	}
	return out, nil
}

// chatCanRead reports whether a participant can read the channel.
func chatCanRead(id string, c *db.ChatChannel) bool {
	if id == db.ChatOperator {
		return true
	}
	conv, err := db.CurrentConvForAgent(id)
	if err != nil || conv == "" {
		return false
	}
	ok, err := chatReads(httpRequestAsAgent(conv), chatCaller{Conv: conv, ID: id}, c)
	return err == nil && ok
}

var chatAgentIDPattern = regexp.MustCompile(`^agt_[a-z0-9]+`)

// chatNameEnds reports whether a name can end in front of rest: "@ann-b" and
// "@ann.example" name no Ann, "@ann." does.
func chatNameEnds(rest string) bool {
	word := func(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }
	r, n := utf8.DecodeRuneInString(rest)
	if n == 0 {
		return true
	}
	if r == '-' || r == '.' || r == '/' || r == '@' {
		next, n := utf8.DecodeRuneInString(rest[n:])
		return n == 0 || !word(next)
	}
	return !word(r)
}

// chatNamed finds the participant at the start of text, which follows an "@".
// The longest name wins; with several of the same name it is nobody.
func chatNamed(text string, roster []chatParticipant, c *db.ChatChannel) (id string, length int) {
	if m := chatAgentIDPattern.FindString(text); m != "" && chatNameEnds(text[len(m):]) {
		if chatCanRead(m, c) {
			return m, len(m)
		}
		return "", len(m)
	}
	for _, p := range roster {
		name := chatFold(p.Name)
		if len(name) < length || !strings.HasPrefix(text, name) || !chatNameEnds(text[len(name):]) {
			continue
		}
		switch {
		case len(name) > length || p.ID == db.ChatOperator:
			id, length = p.ID, len(name)
		case id != db.ChatOperator && id != p.ID:
			id = ""
		}
	}
	if id != "" && !chatCanRead(id, c) {
		return "", length
	}
	return id, length
}

var (
	chatFencePattern = regexp.MustCompile("^ {0,3}(```+|~~~+)")
	chatWordPattern  = regexp.MustCompile(`^[\p{L}][\p{L}\p{N}_-]*`)
)

// chatPlainText is a post without its code blocks and code spans, in which an
// "@" names nobody.
func chatPlainText(body string) string {
	var out strings.Builder
	fence := ""
	for line := range strings.Lines(body) {
		if m := chatFencePattern.FindStringSubmatch(line); m != nil {
			if fence == "" {
				fence = m[1]
			} else if strings.HasPrefix(m[1], fence) {
				fence = ""
			}
			out.WriteByte('\n')
			continue
		}
		if fence == "" {
			out.WriteString(line)
		}
	}
	text := out.String()
	out.Reset()
	for {
		start := strings.IndexByte(text, '`')
		if start < 0 {
			break
		}
		ticks := len(text[start:]) - len(strings.TrimLeft(text[start:], "`"))
		mark := text[start : start+ticks]
		end := -1
		for from := start + ticks; ; {
			i := strings.Index(text[from:], mark)
			if i < 0 {
				break
			}
			i += from
			run := len(text[i:]) - len(strings.TrimLeft(text[i:], "`"))
			if run == ticks {
				end = i + ticks
				break
			}
			from = i + run
		}
		if end < 0 {
			out.WriteString(text[:start+ticks])
			text = text[start+ticks:]
			continue
		}
		out.WriteString(text[:start] + "`")
		text = text[end:]
	}
	return out.String() + text
}

// resolveChatMentions finds whom a post names. unresolved are the words after
// an "@" that name nobody here, or more than one.
func resolveChatMentions(body string, c *db.ChatChannel, everyone func() bool) (named, unresolved []string, err error) {
	if !strings.Contains(body, "@") {
		return nil, nil, nil
	}
	roster, err := chatRoster(c)
	if err != nil {
		return nil, nil, err
	}
	text := chatFold(chatPlainText(body))
	prev := ' '
	for len(text) > 0 {
		r, n := utf8.DecodeRuneInString(text)
		text = text[n:]
		before := prev
		prev = r
		if r != '@' || before == '_' || before == '/' || before == '.' || before == '@' || before == '`' || unicode.IsLetter(before) || unicode.IsDigit(before) {
			continue
		}
		id, length := chatNamed(text, roster, c)
		if length == 0 {
			if m := chatWordPattern.FindString(text); m != "" && chatNameEnds(text[len(m):]) {
				length = len(m)
				if m == db.ChatEveryone && everyone() {
					id = m
				}
			}
		}
		if length == 0 {
			continue
		}
		if id == "" {
			if word := "@" + text[:length]; !slices.Contains(unresolved, word) && len(unresolved) < chatMaxUnresolved {
				unresolved = append(unresolved, word)
			}
		} else if !slices.Contains(named, id) {
			named = append(named, id)
		}
		text = text[length:]
		prev = 'a'
	}
	return named, unresolved, nil
}

// resolveChatParticipant finds the one participant that ref means: a name, an
// agent id or operator, with or without the "@".
func resolveChatParticipant(ref string, c *db.ChatChannel) (string, error) {
	name := chatFold(strings.TrimPrefix(strings.TrimSpace(ref), "@"))
	roster, err := chatRoster(c)
	if err != nil {
		return "", err
	}
	id, length := chatNamed(name, roster, c)
	if id != "" && length == len(name) {
		return id, nil
	}
	if length == len(name) && length > 0 && !strings.HasPrefix(name, "agt_") {
		return "", &chatRefError{status: http.StatusConflict, code: "ambiguous",
			message: "several agents here are called " + ref + ", or it cannot read the channel; use its agent id"}
	}
	return "", &chatRefError{status: http.StatusNotFound, code: "not_found",
		message: "nobody in this channel is called " + ref}
}
