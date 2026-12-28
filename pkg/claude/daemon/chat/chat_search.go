package chat

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// The search (docs/chat-reference.md): agents, channels and direct messages by their names, and
// the text of the posts only when asked for, as it costs more. The operator finds
// everything there is, an agent only what the lists and pages of the chat and
// `agent ls` give it. What is elsewhere is not there for it: no hit, no number and no
// other error says so.

const (
	chatSearchDefault = 20
	chatSearchMax     = 100
	chatSearchText    = 500 // bytes
	chatSearchNames   = 20  // of a kind
	chatSearchTimeout = 5 * time.Second
	chatSearchSlow    = 500 * time.Millisecond
)

var (
	chatWholeAgentID = regexp.MustCompile(`^agt_[0-9a-f]{32}$`)
	chatSomeAgentID  = regexp.MustCompile(`^agt_[0-9a-f]{4,32}$`)
)

type chatHitJSON struct {
	Post    chatPostJSON    `json:"post"`
	Channel chatChannelJSON `json:"channel"`
	// Piece is the text around what was found. Post has no body here.
	Piece []db.ChatPiece `json:"piece"`
}

type chatAgentHitJSON struct {
	AgentID string   `json:"agent_id"`
	Name    string   `json:"name"`
	Roles   []string `json:"roles,omitempty"`
	Groups  []string `json:"groups,omitempty"`
	Retired bool     `json:"retired,omitempty"`
}

type chatSearchJSON struct {
	Agents    []chatAgentHitJSON `json:"agents"`
	Channels  []chatChannelJSON  `json:"channels"`
	Direct    []chatChannelJSON  `json:"direct"`
	MoreNames bool               `json:"more_names"`
	// Messages: the posts were searched too.
	Messages bool          `json:"messages"`
	Hits     []chatHitJSON `json:"hits"`
	More     bool          `json:"more"`
	// Whole: the last word was too short to stand for longer ones.
	Whole bool `json:"whole,omitempty"`
}

// handleChatSearch finds names by ?q= and with ?messages=1 posts too, newest first.
// These are only for posts, and search them alone: ?from= an author, ?in= a channel,
// ?since= and ?until= times, ?before= the last post of the page before.
func handleChatSearch(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	start := time.Now()
	q := r.URL.Query()
	if there, err := chatIsThere(by, q.Get("in")); err != nil {
		writeChatError(w, err)
		return
	} else if there != nil {
		chatSearchThere(w, r, by, there)
		return
	}
	filtered := slices.ContainsFunc([]string{"from", "in", "since", "until", "before"}, func(name string) bool { return q.Get(name) != "" })
	out := chatSearchJSON{Agents: []chatAgentHitJSON{}, Channels: []chatChannelJSON{}, Direct: []chatChannelJSON{}, Hits: []chatHitJSON{},
		Messages: filtered || q.Get("messages") == "1" || q.Get("messages") == "true"}
	in, err := chatSearchOf(q, out.Messages)
	if err != nil {
		writeChatError(w, err)
		return
	}
	places := db.ChatPlaces{}
	if by.Operator() {
		if places, err = db.ChatPlacesOf(by.ID); err != nil {
			writeChatError(w, err)
			return
		}
	}
	view := func(c *db.ChatChannel) chatChannelJSON {
		v := chatChannelView(c, by)
		if by.Operator() {
			v.Along = chatAlongRow(v, places)
		}
		return v
	}
	if !filtered {
		if err := chatSearchNamed(r, by, q.Get("q"), &out, view); err != nil {
			writeChatError(w, err)
			return
		}
	}
	// The id of a post finds it without the search for messages: it is a name too.
	if out.Messages || in.Post != "" {
		ctx, cancel := context.WithTimeout(r.Context(), chatSearchTimeout)
		defer cancel()
		if err := chatSearchPosts(ctx, r, by, q, in, &out, view); err != nil {
			switch {
			case r.Context().Err() != nil: // the page has asked for something else
			case errors.Is(ctx.Err(), context.DeadlineExceeded):
				writeChatError(w, chatSearchStopped(", or in one channel"))
			default:
				writeChatError(w, err)
			}
			return
		}
	}
	if took := time.Since(start); took > chatSearchSlow {
		slog.Info("chat: a slow search", "took", took, "messages", out.Messages, "filtered", filtered, "operator", by.Operator(),
			"names", len(out.Agents)+len(out.Channels)+len(out.Direct), "hits", len(out.Hits))
	}
	core.WriteJSON(w, http.StatusOK, out)
}

// chatSearchOf reads what is asked for, but for whom and where.
func chatSearchOf(q url.Values, messages bool) (in db.ChatSearch, err error) {
	invalid := func(message string) error {
		return &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: message}
	}
	in = db.ChatSearch{Text: strings.TrimSpace(q.Get("q")), Limit: chatSearchDefault, Before: q.Get("before")}
	if len(in.Text) > chatSearchText {
		return in, invalid("search for less: " + strconv.Itoa(chatSearchText) + " bytes at most")
	}
	if s := q.Get("limit"); s != "" {
		if in.Limit, err = strconv.Atoi(s); err != nil || in.Limit < 1 || in.Limit > chatSearchMax {
			return in, invalid("limit must be between 1 and " + strconv.Itoa(chatSearchMax))
		}
	}
	for name, at := range map[string]*time.Time{"since": &in.Since, "until": &in.Until} {
		if s := q.Get(name); s != "" {
			if *at, err = time.Parse(time.RFC3339, s); err != nil {
				return in, invalid(name + " must be a time like 2026-12-24T00:00:00Z")
			}
		}
	}
	if in.Before != "" && !db.IsChatPostID(in.Before) {
		return in, invalid("before must be the id of a post")
	}
	from, where := q.Get("from"), q.Get("in")
	if in.Text == "" && from == "" && where == "" && in.Since.IsZero() && in.Until.IsZero() {
		return in, invalid("search for what?")
	}
	// An id finds what it is the id of: the post, or what the agent wrote.
	if db.IsChatPostID(in.Text) {
		in.Post, in.Text = in.Text, ""
	} else if chatSomeAgentID.MatchString(in.Text) && from == "" {
		q.Set("from", in.Text)
		in.Text = ""
	} else if messages && in.Text != "" {
		if ok, _ := db.ChatSearchable(in.Text); !ok {
			return in, invalid("there is no word to search for in that")
		}
	}
	return in, nil
}

func chatSearchPosts(ctx context.Context, r *http.Request, by chatseam.Caller, q url.Values, in db.ChatSearch, out *chatSearchJSON, view func(*db.ChatChannel) chatChannelJSON) error {
	// Why a start failed is for this machine (chatForElsewhere), and a hit would tell of it.
	in.NoStarts = !by.Here()
	if q.Get("in") != "" {
		c, err := resolveChatChannel(r, by, q.Get("in"), false)
		if err != nil {
			return err
		}
		in.Channels = []string{c.ID}
	} else if !by.Operator() {
		readable, err := chatSearchChannels(r, by)
		if err != nil {
			return err
		}
		in.Channels = []string{}
		for _, c := range readable {
			in.Channels = append(in.Channels, c.ID)
		}
	}
	if q.Get("from") != "" {
		channel := ""
		var err error
		if q.Get("in") != "" {
			channel = in.Channels[0]
		}
		if in.Authors, err = chatSearchAuthors(ctx, by, q.Get("from"), channel); err != nil {
			return err
		}
	}
	hits, more, err := db.SearchChatPosts(ctx, in)
	if err != nil {
		return err
	}
	posts := make([]*db.ChatPost, 0, len(hits))
	for _, hit := range hits {
		posts = append(posts, hit.Post)
	}
	views, err := chatPostViews(by, posts)
	if err != nil {
		return err
	}
	channels := map[string]chatChannelJSON{}
	for i, post := range views {
		if _, known := channels[post.ChannelID]; !known {
			c, err := db.GetChatChannel(post.ChannelID)
			if err != nil {
				return err
			}
			channels[post.ChannelID] = view(c)
		}
		post.Body, post.FileLinks = "", nil
		out.Hits = append(out.Hits, chatHitJSON{Post: post, Channel: channels[post.ChannelID], Piece: chatCopyPiece(by, hits[i].Post, hits[i].Piece)})
	}
	out.More = more
	_, out.Whole = db.ChatSearchable(in.Text)
	return nil
}

// chatSearchAuthors is whose posts are meant: everybody of that name, retired ones too,
// or with that beginning of an id. Nobody is not an error: it would tell an agent of
// others that it cannot see. channel is the only one that is searched, "" for no one.
func chatSearchAuthors(ctx context.Context, by chatseam.Caller, ref, channel string) ([]string, error) {
	ref = strings.TrimPrefix(strings.TrimSpace(ref), "@")
	switch {
	case ref == "me" || ref == ".":
		return []string{by.ID}, nil
	case need.Who.OperatorsName(ref):
		return []string{db.ChatOperator}, nil
	case chatWholeAgentID.MatchString(ref):
		return []string{ref}, nil
	}
	if _, ok := db.ParseChatElsewhere(ref); ok {
		return []string{ref}, nil
	}
	names, err := db.ListAgentNames()
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for _, a := range names {
		if chatFold(a.Name) == chatFold(ref) || chatSomeAgentID.MatchString(ref) && strings.HasPrefix(a.AgentID, ref) {
			ids = append(ids, a.AgentID)
		}
	}
	if strings.Contains(ref, "@") {
		there, err := chatAuthorsElsewhere(ctx, ref, channel)
		return append(ids, there...), err
	}
	return ids, nil
}

// chatAuthorsElsewhere are those on other machines who wrote here and are called so ("ann@laptop",
// "operator@laptop"), or have that id ("agt_…@laptop").
func chatAuthorsElsewhere(ctx context.Context, ref, channel string) ([]string, error) {
	at := strings.LastIndex(ref, "@")
	who, machine := ref[:at], ref[at+1:]
	if peer, err := core.ResolveFederationPeerOpt(machine, false); err == nil {
		machine = peer.InstanceID
	}
	is := db.ChatElsewhere{Machine: machine, Agent: who}
	if need.Who.OperatorsName(who) {
		is.Agent = ""
	}
	if is.Agent == "" || strings.HasPrefix(who, db.AgentIDPrefix) {
		if _, ok := db.ParseChatElsewhere(is.String()); ok {
			return []string{is.String()}, nil
		}
	}
	wrote, err := db.ListChatAuthorsElsewhere(ctx, channel)
	ids, called := []string{}, map[string]string{} // by machine
	for _, a := range wrote {
		e, ok := db.ParseChatElsewhere(a.ID)
		if !ok {
			continue
		}
		if called[e.Machine] == "" {
			called[e.Machine] = chatMachineCalled(e.Machine)
		}
		// The name costs a look at all machines: first whether it can be of this one.
		if strings.HasSuffix(chatFold(ref), chatFold("@"+called[e.Machine])) && chatFold(agentwire.ElsewhereName(e, a.Name)) == chatFold(ref) {
			ids = append(ids, a.ID)
		}
	}
	return ids, err
}

// chatMachineCalled is what stands behind the "@" in the names of a machine's people here.
func chatMachineCalled(machine string) string {
	return strings.TrimPrefix(agentwire.ElsewhereName(db.ChatElsewhere{Machine: machine}, ""), db.ChatOperator+"@")
}

// chatSearchChannels lists the channels that the agent can open, its direct ones and
// archived ones too.
func chatSearchChannels(r *http.Request, by chatseam.Caller) ([]*db.ChatChannel, error) {
	groups, err := chatListedGroups(r, by)
	if err != nil {
		return nil, err
	}
	all, err := db.ListChatChannelsOf(by.ID, true)
	if err != nil {
		return nil, err
	}
	for _, g := range groups {
		channels, err := db.ListChatGroupChannels(g.ID, true)
		if err != nil {
			return nil, err
		}
		all = append(all, channels...)
	}
	ungrouped, err := db.ListChatUngroupedChannels(true)
	if err != nil {
		return nil, err
	}
	return chatReadable(r, by, append(all, ungrouped...))
}

func chatReadable(r *http.Request, by chatseam.Caller, all []*db.ChatChannel) ([]*db.ChatChannel, error) {
	var out []*db.ChatChannel
	for _, c := range all {
		if ok, err := chatReads(r, by, c); err != nil {
			return nil, err
		} else if ok {
			out = append(out, c)
		}
	}
	return out, nil
}

// chatNameMatch says how well something fits what was typed: 0 its name begins with
// it, 1 every word is in the name, 2 it is the beginning of the id, 3 every word is in
// the name or in what else is known, -1 not at all.
func chatNameMatch(words []string, id, name string, more ...string) int {
	name = chatFold(name)
	in := func(text string) bool {
		return !slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(text, word) })
	}
	_, bare, _ := strings.Cut(id, "_")
	switch {
	case strings.HasPrefix(name, strings.Join(words, " ")):
		return 0
	case in(name):
		return 1
	case len(words) == 1 && len(words[0]) > 3 && (strings.HasPrefix(bare, words[0]) || len(words[0]) > len(id)-len(bare) && strings.HasPrefix(id, words[0])):
		return 2
	case in(name + "\n" + chatFold(strings.Join(more, "\n"))):
		return 3
	}
	return -1
}

// chatRanked sorts what was found and cuts it to what is shown.
func chatRanked[T any](found []chatFound[T], more *bool) []T {
	slices.SortStableFunc(found, func(a, b chatFound[T]) int { return cmp.Compare(a.rank, b.rank) })
	if len(found) > chatSearchNames {
		found, *more = found[:chatSearchNames], true
	}
	out := make([]T, 0, len(found))
	for _, f := range found {
		out = append(out, f.what)
	}
	return out
}

type chatFound[T any] struct {
	what T
	rank int
}

// chatSearchNamed finds agents, channels and direct messages by what they are called.
func chatSearchNamed(r *http.Request, by chatseam.Caller, text string, out *chatSearchJSON, view func(*db.ChatChannel) chatChannelJSON) error {
	text = strings.TrimLeft(chatFold(strings.TrimSpace(text)), "#@")
	text = strings.TrimPrefix(strings.TrimPrefix(text, "ch:"), "dm:")
	words := strings.Fields(strings.ReplaceAll(text, `"`, " "))
	if len(words) == 0 {
		return nil
	}
	names, err := db.ListAgentNames()
	if err != nil {
		return err
	}
	groups, err := chatSearchGroups(r, by)
	if err != nil {
		return err
	}
	var agents []chatFound[chatAgentHitJSON]
	var with []string // whose direct messages are found
	if text := strings.Join(words, " "); slices.ContainsFunc(chatOperatorNames(), func(name string) bool { return strings.HasPrefix(name, text) }) {
		with = append(with, db.ChatOperator)
	}
	for _, a := range names {
		if a.Name == "" || agentwire.PassesForOperator(a.Name) {
			a.Name = a.AgentID
		}
		in := groups[a.ConvID]
		rank := chatNameMatch(words, a.AgentID, a.Name, append(slices.Clone(in.roles), in.names...)...)
		if rank < 0 {
			continue
		}
		if rank < 3 {
			with = append(with, a.AgentID)
		}
		if a.AgentID == by.ID || !chatSeesAgent(by, a, in) {
			continue
		}
		if a.Retired {
			if rank == 3 {
				continue
			}
			rank += 4
		}
		agents = append(agents, chatFound[chatAgentHitJSON]{chatAgentHitJSON{AgentID: a.AgentID, Name: a.Name, Roles: in.roles, Groups: in.names, Retired: a.Retired}, rank})
	}
	out.Agents = chatRanked(agents, &out.MoreNames)

	var all []*db.ChatChannel
	if by.Operator() {
		all, err = db.ListAllChatGroupChannels()
	} else {
		all, err = chatSearchChannels(r, by)
	}
	if err != nil {
		return err
	}
	var channels []chatFound[*db.ChatChannel]
	for _, c := range all {
		if c.Kind == db.ChatDirect {
			continue
		}
		rank := chatNameMatch(words, c.ID, c.Name, c.GroupName, chatAddress(c), c.Descr)
		if rank < 0 {
			continue
		}
		if !c.ArchivedAt.IsZero() || c.ReadOnly() {
			rank += 4
		}
		channels = append(channels, chatFound[*db.ChatChannel]{c, rank})
	}
	for _, c := range chatRanked(channels, &out.MoreNames) {
		out.Channels = append(out.Channels, view(c))
	}

	if len(with) == 0 {
		return nil
	}
	direct, err := db.ChatDirectChannelsWith(with, by.ID, !by.Operator(), chatSearchNames+1)
	if err != nil {
		return err
	}
	if direct, err = chatReadable(r, by, direct); err != nil {
		return err
	}
	if len(direct) > chatSearchNames {
		direct, out.MoreNames = direct[:chatSearchNames], true
	}
	for _, c := range direct {
		out.Direct = append(out.Direct, view(c))
	}
	return nil
}

type chatGroupsOf struct{ names, roles []string }

// chatSeesAgent reports whether the caller is told of the agent, whose groups are those that
// chatSearchGroups gives. Like `agent ls`: those in the caller's groups, and those in none.
func chatSeesAgent(by chatseam.Caller, a db.AgentName, in chatGroupsOf) bool {
	return by.Operator() || a.AgentID == by.ID || !a.Retired && (!a.Grouped || len(in.names) > 0)
}

// chatSearchGroups gives each member's groups and roles, by its conversation, of the
// groups whose members `agent ls` lists for the caller.
func chatSearchGroups(r *http.Request, by chatseam.Caller) (map[string]chatGroupsOf, error) {
	list := db.ListAgentGroups
	if !by.Operator() && !need.Boards.ReadsFleet(r, by.Conv) {
		list = func() ([]*db.AgentGroup, error) { return db.ListGroupsForConv(by.Conv) }
	}
	groups, err := list()
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(groups))
	for _, g := range groups {
		ids = append(ids, g.ID)
	}
	members, err := db.ListAgentGroupMembersBatch(ids)
	if err != nil {
		return nil, err
	}
	out := map[string]chatGroupsOf{}
	for _, g := range groups {
		for _, m := range members[g.ID] {
			in := out[m.ConvID]
			in.names = append(in.names, g.Name)
			if m.Role != "" && !slices.Contains(in.roles, m.Role) {
				in.roles = append(in.roles, m.Role)
			}
			out[m.ConvID] = in
		}
	}
	return out, nil
}
