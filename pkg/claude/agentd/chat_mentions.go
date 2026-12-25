package agentd

import (
	"cmp"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/tofutools/tclaude/pkg/claude/agent"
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

// chatAgentName is the name that an agent has everywhere in tclaude, "" for
// none and for one that would pass for the operator.
func chatAgentName(conv string) string {
	if name := agent.CachedTitle(conv); name != agent.UnknownTitle && !agent.PassesForOperator(name) {
		return name
	}
	return ""
}

// chatParticipantName is what a participant is called now, its id when it has
// no name.
func chatParticipantName(id string) string {
	if !strings.HasPrefix(id, "agt_") {
		return id
	}
	if conv, err := db.CurrentConvForAgent(id); err == nil && conv != "" {
		if name := chatAgentName(conv); name != "" {
			return name
		}
	}
	return id
}

// chatNames resolves names in one channel, for one post: who can read the
// channel is asked once for each.
type chatNames struct {
	channel *db.ChatChannel
	roster  []chatRosterName
	reads   map[string]bool
}

type chatRosterName struct {
	chatParticipant
	folded string
}

// newChatNames resolves names in the channel. before are those that an edited
// post named: a name in it still means them, whatever they are called by now
// and wherever they went.
func newChatNames(c *db.ChatChannel, before []db.ChatMention) (*chatNames, error) {
	roster, err := chatRoster(c)
	if err != nil {
		return nil, err
	}
	n := &chatNames{channel: c, reads: map[string]bool{}}
	for _, m := range before {
		if m.Participant == db.ChatEveryone {
			continue
		}
		n.reads[m.Participant] = true
		if m.Name != "" {
			n.roster = append(n.roster, chatRosterName{chatParticipant{ID: m.Participant, Name: m.Name}, chatFold(m.Name)})
		}
	}
	kept := n.roster
	for _, p := range roster {
		folded := chatFold(p.Name)
		if p.ID == db.ChatOperator || !slices.ContainsFunc(kept, func(k chatRosterName) bool { return k.folded == folded }) {
			n.roster = append(n.roster, chatRosterName{p, folded})
		}
	}
	return n, nil
}

func (n *chatNames) canRead(id string) bool {
	can, asked := n.reads[id]
	if !asked {
		can = chatCanRead(id, n.channel)
		n.reads[id] = can
	}
	return can
}

// chatRoster lists who can be named in the channel by name: the operator, its
// stored members, and in an open one the members and owners of its group. In a
// direct one it is the two alone.
func chatRoster(c *db.ChatChannel) ([]chatParticipant, error) {
	out := []chatParticipant{}
	if c.Kind != db.ChatDirect {
		out = append(out, chatParticipant{ID: db.ChatOperator, Name: db.ChatOperator})
	}
	stored, err := db.ListChatMembers(c.ID)
	if err != nil {
		return nil, err
	}
	for _, m := range stored {
		if m.Participant != db.ChatOperator && c.Kind != db.ChatDirect {
			if in, err := chatStoredIsIn(m, c); err != nil {
				return nil, err
			} else if !in {
				continue
			}
		}
		if m.Participant != db.ChatOperator || c.Kind == db.ChatDirect {
			out = append(out, chatParticipant{ID: m.Participant, Name: chatParticipantName(m.Participant)})
		}
	}
	if c.Private || c.GroupID == 0 {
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
		if slices.ContainsFunc(stored, func(m db.ChatMember) bool { return m.Participant == id }) {
			continue
		}
		if id != "" {
			out = append(out, chatParticipant{ID: id, Name: cmp.Or(chatAgentName(conv), id)})
		}
	}
	return out, nil
}

// chatCanRead reports whether a participant can read the channel. The operator
// is no participant of a direct message between two agents, where they could
// not answer.
func chatCanRead(id string, c *db.ChatChannel) bool {
	if c.Kind == db.ChatDirect {
		if is, err := db.IsChatMember(c.ID, id); err != nil || !is {
			return false
		}
	}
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

// find finds the participant at the start of text, which is folded and follows
// an "@". The longest name wins; with several of the same name it is nobody.
func (n *chatNames) find(text string) (who chatParticipant, length int) {
	if m := chatAgentIDPattern.FindString(text); m != "" && chatNameEnds(text[len(m):]) {
		if n.canRead(m) {
			return chatParticipant{ID: m, Name: chatParticipantName(m)}, len(m)
		}
		return who, len(m)
	}
	for _, p := range n.roster {
		name := p.folded
		if len(name) < length || !strings.HasPrefix(text, name) || !chatNameEnds(text[len(name):]) {
			continue
		}
		switch {
		case len(name) > length || p.ID == db.ChatOperator:
			who, length = p.chatParticipant, len(name)
		case who.ID != db.ChatOperator && who.ID != p.ID:
			who = chatParticipant{}
		}
	}
	if who.ID != "" && !n.canRead(who.ID) {
		who = chatParticipant{}
	}
	return who, length
}

var (
	chatFencePattern = regexp.MustCompile("^ {0,3}(?:(```+)[^`]*|(~~~+).*)$")
	chatWordPattern  = regexp.MustCompile(`^[\p{L}][\p{L}\p{N}_-]*`)
)

// chatPlainText is a post without its code blocks and code spans, in which an
// "@" names nobody.
func chatPlainText(body string) string {
	var out strings.Builder
	fence := ""
	for line := range strings.Lines(body) {
		line = strings.TrimRight(line, "\r\n")
		if m := chatFencePattern.FindStringSubmatch(line); m != nil {
			mark := m[1] + m[2]
			if fence == "" {
				fence = mark
			} else if strings.HasPrefix(mark, fence) && strings.HasSuffix(strings.TrimRight(line, " \t"), mark) {
				fence = ""
			}
			out.WriteByte('\n')
			continue
		}
		if fence == "" {
			out.WriteString(line + "\n")
		}
	}
	text := out.String()
	out.Reset()
	// A code span ends with its paragraph.
	for paragraph := range strings.SplitSeq(text, "\n\n") {
		writeWithoutCodeSpans(&out, paragraph)
		out.WriteString("\n\n")
	}
	return out.String()
}

func writeWithoutCodeSpans(out *strings.Builder, text string) {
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
	out.WriteString(text)
}

// resolveChatMentions finds whom a post names. unresolved are the words after
// an "@" that name nobody here, or more than one. before is newChatNames's.
func resolveChatMentions(body string, c *db.ChatChannel, before []db.ChatMention, everyone func() bool) (named []chatParticipant, unresolved []string, err error) {
	if !strings.Contains(body, "@") {
		return nil, nil, nil
	}
	names, err := newChatNames(c, before)
	if err != nil {
		return nil, nil, err
	}
	// The operator has no mark for a channel that they are not in, so a name there
	// does not reach them. A question does.
	if _, named := names.reads[db.ChatOperator]; !named && c.Kind != db.ChatDirect {
		in, err := db.ChatPlacesOf(db.ChatOperator)
		if err != nil {
			return nil, nil, err
		}
		names.reads[db.ChatOperator] = chatAlong(c, in) == ""
	}
	everyone = sync.OnceValue(everyone)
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
		var who chatParticipant
		length := 0
		word := chatWordPattern.FindString(text)
		if !chatNameEnds(text[len(word):]) {
			word = ""
		}
		if word == db.ChatEveryone {
			// Reserved, whatever an agent is called.
			if length = len(word); everyone() {
				who = chatParticipant{ID: word, Name: word}
			}
		} else if who, length = names.find(text); length == 0 {
			length = len(word)
		}
		if length == 0 {
			continue
		}
		if who.ID == "" {
			if word := "@" + text[:length]; !slices.Contains(unresolved, word) && len(unresolved) < chatMaxUnresolved {
				unresolved = append(unresolved, word)
			}
		} else if !slices.ContainsFunc(named, func(p chatParticipant) bool { return p.ID == who.ID }) {
			named = append(named, who)
		}
		text = text[length:]
		prev = 'a'
	}
	return named, unresolved, nil
}

// resolveChatParticipant finds the one participant that ref means: a name, an
// agent id or operator, with or without the "@".
func resolveChatParticipant(ref string, c *db.ChatChannel) (chatParticipant, error) {
	name := chatFold(strings.TrimPrefix(strings.TrimSpace(ref), "@"))
	names, err := newChatNames(c, nil)
	if err != nil {
		return chatParticipant{}, err
	}
	who, length := names.find(name)
	if who.ID != "" && length == len(name) {
		return who, nil
	}
	if length == len(name) && length > 0 && !strings.HasPrefix(name, "agt_") {
		return chatParticipant{}, &chatRefError{status: http.StatusConflict, code: "ambiguous",
			message: "several agents here are called " + ref + ", or it cannot read the channel; use its agent id"}
	}
	return chatParticipant{}, &chatRefError{status: http.StatusNotFound, code: "not_found",
		message: "nobody in this channel is called " + ref}
}
