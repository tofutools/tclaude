package agentd

import (
	"cmp"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// Names in a post (docs/chat-reference.md): @name of an agent in the channel's group,
// @operator, @agt_… of any agent that can read the channel, and @channel for
// everybody. What cannot be resolved is told to the sender and stays text.

const chatMaxUnresolved = 10

// chatParticipant is somebody that a post can name.
type chatParticipant struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Written is how a post has the operator's name, when that is not Name.
	Written string `json:"written,omitempty"`
}

// chatAgentName is the name that an agent has everywhere in tclaude, "" for
// none and for one that would pass for the operator.
func chatAgentName(conv string) string {
	if name := agentwire.CachedTitle(conv); name != agentwire.UnknownTitle && !agentwire.PassesForOperator(name) {
		return name
	}
	return ""
}

// chatParticipantName is what a participant is called now, its id when it has
// no name.
func chatParticipantName(id string) string {
	switch id {
	case db.ChatSteward:
		return "Steward"
	case db.ChatOperator:
		return operatorCalled()
	}
	if e, ok := db.ParseChatElsewhere(id); ok {
		name, err := db.ChatNameElsewhere(id)
		if err != nil {
			slog.Warn("chat: the name of an agent on another machine could not be read", "participant", id, "error", err)
		}
		if name == "" {
			// Named here, and never wrote.
			name = chatNameInCatalog(e)
		}
		return agentwire.ElsewhereName(e, name)
	}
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
	// before are those of newChatNames: what an edited post says goes on meaning them.
	before []chatRosterName
	// operator are the names of the operator, folded. They are never another's: an agent whose
	// name begins with one is named by its id.
	operator []string
	// whole: a name is all of the text that find gets, not its beginning.
	whole bool
	// only: who is not in reads cannot be named.
	only bool
	// elsewhere are chatNamesElsewhere's, nil when nobody there can be named at all.
	elsewhere []chatRosterName
}

type chatRosterName struct {
	chatParticipant
	folded string
}

// newChatNames resolves names of the text, which is folded, in the channel. before are those that an edited
// post named: a name in it still means them, whatever they are called by now
// and wherever they went. linked are chatLinkedNames's: a name that somebody in the channel
// has is theirs.
func newChatNames(text string, c *db.ChatChannel, before []db.ChatMention, linked []chatParticipant) (*chatNames, error) {
	roster, err := chatRoster(c)
	if err != nil {
		return nil, err
	}
	n := &chatNames{channel: c, reads: map[string]bool{}, operator: chatOperatorNames()}
	for _, p := range linked {
		n.reads[p.ID] = true
	}
	for _, m := range before {
		if m.Participant == db.ChatEveryone {
			continue
		}
		n.reads[m.Participant] = true
		if m.Name != "" {
			n.before = append(n.before, chatRosterName{chatParticipant{ID: m.Participant, Name: m.Name}, chatFold(m.Name)})
		}
	}
	n.roster = slices.Clone(n.before)
	kept := n.roster
	for _, p := range roster {
		folded := chatFold(p.Name)
		if p.ID == db.ChatOperator || !slices.ContainsFunc(kept, func(k chatRosterName) bool { return k.folded == folded }) {
			n.roster = append(n.roster, chatRosterName{p, folded})
		}
	}
	kept = n.roster
	for _, p := range linked {
		folded := chatFold(p.Name)
		if !slices.ContainsFunc(kept, func(k chatRosterName) bool { return k.folded == folded }) {
			n.roster = append(n.roster, chatRosterName{p, folded})
		}
	}
	// "@steward" is whoever is in the channel as that, unless somebody here has the name.
	if c.Kind != db.ChatDirect && !slices.ContainsFunc(n.roster, func(k chatRosterName) bool { return k.folded == db.ChatSteward }) {
		if id, err := db.ChatStewardIn(c.ID); err != nil {
			return nil, err
		} else if id != "" {
			n.roster = append(n.roster, chatRosterName{chatParticipant{ID: id, Name: db.ChatSteward}, db.ChatSteward})
		}
	}
	// So is the Steward's short name, for who can be named by the whole one.
	steward, err := chatStewardShort(text)
	if err != nil {
		return nil, err
	}
	n.addShort(steward)
	return n, nil
}

// addShort lets a name mean the Steward too, if its whole one can be used. A name that somebody
// has, or that an edited post had for somebody, is theirs.
func (n *chatNames) addShort(short chatRosterName) {
	if short.ID != "" && slices.ContainsFunc(n.roster, func(k chatRosterName) bool { return k.ID == short.ID }) &&
		!slices.ContainsFunc(n.roster, func(k chatRosterName) bool { return k.folded == short.folded }) {
		n.roster = append(n.roster, short)
	}
}

// chatStewardSuffix is what a Steward's agent has behind its name, which only tells it from the
// Stewards before it (stewardName in dashboard/js/chat-tab-model.js).
var chatStewardSuffix = regexp.MustCompile(`(?i)-[0-9a-f]{8}$`)

// chatStewardShort is the agent that has the Steward's seat now, by its name without that suffix,
// if the text, which is folded, has that name behind an "@". It is without an id when it has not,
// and when any agent is really called so, or by a name that begins with it: that one is meant.
func chatStewardShort(text string) (chatRosterName, error) {
	id, err := db.ActiveStewardAgent()
	if err != nil || id == "" {
		return chatRosterName{}, err
	}
	conv, err := db.CurrentConvForAgent(id)
	if err != nil || conv == "" {
		return chatRosterName{}, err
	}
	whole := chatAgentName(conv)
	short := chatStewardSuffix.ReplaceAllString(whole, "")
	if short == "" || short == whole || agentwire.PassesForOperator(short) {
		return chatRosterName{}, nil
	}
	steward := chatRosterName{chatParticipant{ID: id, Name: short}, chatFold(short)}
	if !steward.in(id, text) {
		return chatRosterName{}, nil
	}
	agents, err := db.ListActiveAgents()
	if err != nil {
		return chatRosterName{}, err
	}
	for _, a := range agents {
		if a.AgentID == id || a.CurrentConvID == "" {
			continue
		}
		if rest, is := strings.CutPrefix(chatFold(chatAgentName(a.CurrentConvID)), steward.folded); is && agentwire.ChatNameEnds(rest) {
			return chatRosterName{}, nil
		}
	}
	return steward, nil
}

func (n *chatNames) canRead(id string) bool {
	can, asked := n.reads[id]
	if !asked && !n.only {
		can = chatCanRead(id, n.channel) && !chatReadsOnlyByLink(id, n.channel)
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
		if m.Participant == db.ChatSteward {
			if id, err := db.ChatStewardIn(c.ID); err != nil {
				return nil, err
			} else if id != "" && !slices.ContainsFunc(out, func(p chatParticipant) bool { return p.ID == id }) {
				out = append(out, chatParticipant{ID: id, Name: chatParticipantName(id)})
			}
			continue
		}
		if slices.ContainsFunc(out, func(p chatParticipant) bool { return p.ID == m.Participant }) {
			continue
		}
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
	convs, err := chatGroupConvs(c.GroupID)
	if err != nil {
		return nil, err
	}
	for _, conv := range convs {
		id, err := db.AgentIDForConv(conv)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(out, func(p chatParticipant) bool { return p.ID == id }) {
			continue
		}
		if id != "" {
			out = append(out, chatParticipant{ID: id, Name: cmp.Or(chatAgentName(conv), id)})
		}
	}
	return out, nil
}

// chatReadsOnlyByLink is chatOnlyByLink for a participant who is not calling.
func chatReadsOnlyByLink(id string, c *db.ChatChannel) bool {
	if id == db.ChatOperator || c.Private || c.GroupID == 0 {
		return false
	}
	if _, ok := db.ParseChatElsewhere(id); ok {
		return true
	}
	by, err := agentHereByID(id)
	if err != nil || !by.agent() {
		return false
	}
	via, err := chatOnlyByLink(httpRequestAsAgent(by.Conv), by, c)
	return err != nil || via != nil
}

// chatLinkedNames lists the agents that the text names with "@" and that are not in the channel
// but read it by a link. Only those that the author may message are found, and those that are
// in the thread already, as an answer always reaches who wrote.
func chatLinkedNames(by chatCaller, c *db.ChatChannel, root, text string) ([]chatParticipant, error) {
	if c.Private || c.Kind == db.ChatDirect || c.GroupID == 0 || !strings.Contains(text, "@") {
		return nil, nil
	}
	links, err := db.ListAgentGroupLinks(c.GroupID, db.LinkIn)
	if err != nil || len(links) == 0 {
		return nil, err
	}
	var in []string
	if root != "" {
		if in, err = db.ChatThreadParticipants(root); err != nil {
			return nil, err
		}
	}
	text = chatFold(text)
	steward, err := chatStewardShort(text)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{by.ID: true}
	out := []chatParticipant{}
	for _, l := range links {
		if !l.Channels {
			continue
		}
		convs, err := chatGroupConvs(l.FromGroupID)
		if err != nil {
			return nil, err
		}
		for _, conv := range convs {
			id, err := db.AgentIDForConv(conv)
			if err != nil {
				return nil, err
			}
			name := cmp.Or(chatAgentName(conv), id)
			if id == "" || seen[id] || !strings.Contains(text, "@"+chatFold(name)) && !strings.Contains(text, "@"+id) && !steward.in(id, text) {
				continue
			}
			seen[id] = true
			if !chatCanRead(id, c) || !chatReadsOnlyByLink(id, c) {
				continue
			}
			may := slices.Contains(in, id)
			if !may {
				if may, err = chatMayAsk(by.ID, conv, false, c); err != nil {
					return nil, err
				}
			}
			if may {
				out = append(out, chatParticipant{ID: id, Name: name})
			}
		}
	}
	return out, nil
}

// in reports whether the text, which is folded, has this name of the agent behind an "@".
func (p chatRosterName) in(id, text string) bool {
	return id != "" && p.ID == id && strings.Contains(text, "@"+p.folded)
}

// chatGroupConvs lists the conversations of a group's members and owners.
func chatGroupConvs(groupID int64) ([]string, error) {
	members, err := db.ListAgentGroupMembers(groupID)
	if err != nil {
		return nil, err
	}
	owners, err := db.ListAgentGroupOwners(groupID)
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
	return slices.Compact(convs), nil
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
	by, err := agentHereByID(id)
	if err != nil || !by.agent() {
		return false
	}
	ok, err := chatReads(httpRequestAsAgent(by.Conv), by, c)
	return err == nil && ok
}

// chatCanPost reports whether an agent that is told of a post in the channel can answer it there.
// It asks nobody. When that cannot be found out, or the channel is read-only for everybody, it is
// yes: the answer itself then says why not.
func chatCanPost(id string, c *db.ChatChannel) bool {
	if c.Kind == db.ChatDirect || c.ReadOnly() {
		return true
	}
	by, err := agentHereByID(id)
	if err != nil || !by.agent() {
		return true
	}
	r := httpRequestAsAgent(by.Conv)
	if chatDenied(r, by, PermChatPost, chatContext(c)) {
		return false
	}
	ok, err := chatHolds(r, by, PermChatPost, c)
	return err != nil || ok
}

var chatAgentIDPattern = regexp.MustCompile(`^agt_[a-z0-9]+`)

// find finds the participant at the start of text, which is folded and follows
// an "@". The longest name wins; with several of the same name it is nobody.
func (n *chatNames) find(text string) (who chatParticipant, length int) {
	if who, length := n.findElsewhere(text); length > 0 {
		return who, length
	}
	if m := chatAgentIDPattern.FindString(text); m != "" && agentwire.ChatNameEnds(text[len(m):]) {
		if n.canRead(m) {
			return chatParticipant{ID: m, Name: chatParticipantName(m)}, len(m)
		}
		return who, len(m)
	}
	for _, name := range n.operator {
		if strings.HasPrefix(text, name) && agentwire.ChatNameEnds(text[len(name):]) && (!n.whole || text == name) {
			for _, p := range n.before {
				if p.ID != db.ChatOperator && len(p.folded) >= len(name) && strings.HasPrefix(text, p.folded) && agentwire.ChatNameEnds(text[len(p.folded):]) {
					return p.chatParticipant, len(p.folded)
				}
			}
			if n.canRead(db.ChatOperator) {
				who = chatParticipant{ID: db.ChatOperator, Name: cmp.Or(db.OperatorName(), db.ChatOperator)}
			}
			return who, len(name)
		}
	}
	for _, p := range n.roster {
		name := p.folded
		if len(name) < length || !strings.HasPrefix(text, name) || !agentwire.ChatNameEnds(text[len(name):]) {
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
	if length == 0 && n.elsewhere != nil {
		length = len(chatElsewherePattern.FindString(text))
	}
	return who, length
}

var chatElsewherePattern = regexp.MustCompile(`^[\p{L}\p{N}_][\p{L}\p{N}_.-]*@[\p{L}\p{N}_-]+`)

// findElsewhere is find for the names of those on other machines, which have the machine behind them.
func (n *chatNames) findElsewhere(text string) (who chatParticipant, length int) {
	if n.elsewhere == nil {
		return who, 0
	}
	for _, p := range n.elsewhere {
		name := p.folded
		if len(name) < length || !strings.HasPrefix(text, name) || !agentwire.ChatNameEnds(text[len(name):]) || n.whole && text != name {
			continue
		}
		if len(name) > length {
			who, length = p.chatParticipant, len(name)
		} else if who.ID != p.ID {
			who = chatParticipant{}
		}
	}
	return who, length
}

// chatOperatorNames are the names of the operator, folded, the longest first.
func chatOperatorNames() []string {
	names := []string{db.ChatOperator}
	if own := chatFold(db.OperatorName()); own != "" {
		names = append(names, own, own+" ("+db.ChatOperator+")")
	}
	slices.SortFunc(names, func(a, b string) int { return len(b) - len(a) })
	return names
}

var chatWordPattern = regexp.MustCompile(`^[\p{L}][\p{L}\p{N}_-]*`)

// chatNamed is whom a post names.
type chatNamed struct {
	named      []chatParticipant
	unresolved []string
	absent     []chatParticipant
}

// resolveChatMentions finds whom a post names. unresolved are the words after
// an "@" that name nobody here, or more than one. absent are those that outside finds
// instead, which may be nil. before and linked are newChatNames's.
func resolveChatMentions(body string, c *db.ChatChannel, before []db.ChatMention, linked []chatParticipant, there []chatRosterName, everyone func() bool, outside func(text string) (*chatNames, error)) (out chatNamed, err error) {
	if !strings.Contains(body, "@") {
		return out, nil
	}
	names, err := newChatNames(chatFold(body), c, before, linked)
	if err != nil {
		return out, err
	}
	if names.elsewhere = there; there != nil {
		// As with the names here: what an edited post says goes on meaning whom it meant.
		kept := []chatRosterName{}
		for _, m := range before {
			if _, ok := db.ParseChatElsewhere(m.Participant); ok {
				kept = append(kept, chatCalledElsewhere(m.Participant, cmp.Or(m.Name, chatParticipantName(m.Participant)))...)
			}
		}
		names.elsewhere = append(slices.Clone(kept), slices.DeleteFunc(there, func(p chatRosterName) bool {
			return slices.ContainsFunc(kept, func(k chatRosterName) bool { return k.folded == p.folded })
		})...)
	}
	// The operator has no mark for a channel that they are not in, so a name there
	// does not reach them. A question does.
	if _, named := names.reads[db.ChatOperator]; !named && c.Kind != db.ChatDirect {
		in, err := db.ChatPlacesOf(db.ChatOperator)
		if err != nil {
			return out, err
		}
		names.reads[db.ChatOperator] = chatAlong(c, in) == ""
	}
	everyone = sync.OnceValue(everyone)
	text := chatFold(agentwire.ChatWithoutCode(body))
	prev := ' '
	whole, elsewhere := text, (*chatNames)(nil)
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
		if !agentwire.ChatNameEnds(text[len(word):]) {
			word = ""
		}
		if word == db.ChatEveryone {
			// Reserved, whatever an agent is called.
			if length = len(word); everyone() {
				who = chatParticipant{ID: word, Name: word}
			}
		} else if who, length = names.find(text); who.ID == "" && outside != nil && word != db.ChatOperator && (length == 0 || strings.HasPrefix(text, "agt_")) {
			// A name that somebody in the channel has is theirs.
			if elsewhere == nil {
				if elsewhere, err = outside(whole); err != nil {
					return out, err
				}
			}
			if p, n := elsewhere.find(text); p.ID != "" {
				if !slices.ContainsFunc(out.absent, func(a chatParticipant) bool { return a.ID == p.ID }) && len(out.absent) < chatMaxUnresolved {
					out.absent = append(out.absent, p)
				}
				text, prev = text[n:], 'a'
				continue
			}
		}
		if length == 0 {
			length = len(word)
		}
		if length == 0 {
			continue
		}
		if who.ID == "" {
			word := "@" + text[:length]
			if slices.Contains(names.operator, text[:length]) {
				word = "@" + db.ChatOperator
			}
			if !slices.Contains(out.unresolved, word) && len(out.unresolved) < chatMaxUnresolved {
				out.unresolved = append(out.unresolved, word)
			}
		} else if !slices.ContainsFunc(out.named, func(p chatParticipant) bool { return p.ID == who.ID }) {
			out.named = append(out.named, who)
		}
		text = text[length:]
		prev = 'a'
	}
	return out, nil
}

// resolveChatParticipant finds the one participant that ref means: a name, an
// agent id or operator, with or without the "@". root is the thread it is about, "" for none.
func resolveChatParticipant(r *http.Request, by chatCaller, ref string, c *db.ChatChannel, root string) (chatParticipant, error) {
	name := chatFold(strings.TrimPrefix(strings.TrimSpace(ref), "@"))
	linked, err := chatLinkedNames(by, c, root, "@"+name)
	if err != nil {
		return chatParticipant{}, err
	}
	names, err := newChatNames("@"+name, c, nil, linked)
	if err != nil {
		return chatParticipant{}, err
	}
	names.whole = true
	if names.elsewhere, err = chatNamesElsewhere(r, by, c, root, "@"+name); err != nil {
		return chatParticipant{}, err
	}
	who, length := names.find(name)
	if who.ID != "" && length == len(name) {
		return who, nil
	}
	if names.elsewhere != nil && strings.Contains(name, "@") {
		return chatParticipant{}, &chatRefError{status: http.StatusNotFound, code: "not_found",
			message: ref + " is nobody that you can ask here: somebody on another machine has to be in the thread, or their group and this one be linked in both directions; for its operator, both links have to open the chat channels. Ask them in a channel of theirs that you can read, or with a message"}
	}
	if length == len(name) && length > 0 && !strings.HasPrefix(name, "agt_") && !isOperatorsName(name) {
		return chatParticipant{}, &chatRefError{status: http.StatusConflict, code: "ambiguous",
			message: "several agents here are called " + ref + ", or it cannot read the channel; use its agent id"}
	}
	return chatParticipant{}, &chatRefError{status: http.StatusNotFound, code: "not_found",
		message: "nobody in this channel is called " + ref}
}
