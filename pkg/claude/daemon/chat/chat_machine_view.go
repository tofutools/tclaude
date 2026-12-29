package chat

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// What a linked machine answers is in its own words: "operator" is its operator, and "agt_…" its
// agent. chatMachineView writes it down anew as it is seen from here, field by field: a field that
// is not named here is not passed on, and no text or name goes on unchecked.

type chatMachineView struct {
	machine string
	ref     string
	group   chatGroupThere
	by      chatseam.Caller
	// ours is this machine's id, "" when it can't be read: then nobody there is one of ours.
	ours string
	// files is what the machine lets one do with files, nil from an older one.
	files *chatFilesCanJSON
}

func newChatMachineView(g chatGroupThere, by chatseam.Caller) *chatMachineView {
	v := &chatMachineView{machine: g.peer.InstanceID, ref: core.ChatMachineRef(g.peer), group: g, by: by}
	if id, err := need.Machines.OwnID(); err == nil {
		v.ours = id
	}
	return v
}

// chatPageFromThere is a page of a channel or a thread, chatPostedFromThere the answer to a post.
type chatPageFromThere struct {
	Channel          chatChannelJSON `json:"channel"`
	Posts            []chatPostJSON  `json:"posts"`
	First            *chatPostJSON   `json:"first"`
	Replies          []chatPostJSON  `json:"replies"`
	More             bool            `json:"more"`
	Older            bool            `json:"older"`
	Newer            bool            `json:"newer"`
	FirstSeq         int64           `json:"first_seq"`
	LastSeq          int64           `json:"last_seq"`
	NextChangedAfter int64           `json:"next_changed_after"`
	// Files is nil from a machine whose tclaude doesn't give any yet.
	Files *chatFilesCanJSON `json:"files"`
	// Can is what else the reader can do there (chatCanSearch).
	Can    []string        `json:"can"`
	Filter *chatFilterJSON `json:"filter"`
	// Gone are the posts that changed and don't fit the filter any more.
	Gone []string `json:"gone"`
}

type chatPostedFromThere struct {
	ID         string                                  `json:"id"`
	Seq        int64                                   `json:"seq"`
	Thread     string                                  `json:"thread"`
	ChannelID  string                                  `json:"channel_id"`
	Name       string                                  `json:"channel_name"`
	Kind       string                                  `json:"kind"`
	Created    bool                                    `json:"created"`
	DeletedAt  string                                  `json:"deleted_at"`
	Mentioned  []chatParticipant                       `json:"mentioned"`
	Unresolved []string                                `json:"unresolved"`
	Channels   []agentwire.ChatLink                    `json:"channels"`
	Files      []*core.DashboardHumanMessageAttachment `json:"files"`
	Told       []struct {
		chatParticipant
		Why string `json:"why"`
	} `json:"told"`
	// MutedUntil is when the operator there, who is asked, hears of it again.
	MutedUntil string `json:"muted_until"`
}

func (v *chatMachineView) invalid() error {
	return &chatRefError{status: chatMachineFailed, code: "peer_invalid_response", message: v.ref + " sent an answer that is none"}
}

func (v *chatMachineView) page(in chatPageFromThere, route string) (map[string]any, error) {
	channel, ok := v.channel(in.Channel)
	if !ok {
		return nil, v.invalid()
	}
	out := map[string]any{"channel": channel, "more": in.More, "older": in.Older, "newer": in.Newer, "first_seq": in.FirstSeq, "last_seq": in.LastSeq,
		"machine": v.ref, "outside": chatOutsideNote(v.ref)}
	if v.files = in.Files; v.files != nil {
		v.files = &chatFilesCanJSON{Open: in.Files.Open, MaxBytes: max(0, in.Files.MaxBytes), MaxAllBytes: max(0, in.Files.MaxAllBytes), MaxFiles: max(0, in.Files.MaxFiles)}
		out["files"] = v.files
	}
	if in.NextChangedAfter != 0 {
		out["next_changed_after"] = in.NextChangedAfter
	}
	can := []string{}
	for _, one := range []string{chatCanSearch, chatCanReact, chatCanDone, chatCanReply} {
		if slices.Contains(in.Can, one) {
			can = append(can, one)
		}
	}
	out["can"] = can
	if f := in.Filter; f != nil {
		out["filter"] = chatFilterJSON{Matched: max(0, f.Matched), Total: max(0, f.Total), Whole: f.Whole}
		gone := []string{}
		for _, id := range in.Gone {
			if at := v.postAt(id); at != "" {
				gone = append(gone, at)
			}
		}
		out["gone"] = gone
	}
	if route == "history" {
		out["posts"], ok = v.posts(in.Posts)
	} else if in.First == nil {
		ok = false
	} else if out["first"], ok = v.post(*in.First); ok {
		out["replies"], ok = v.posts(in.Replies)
	}
	if !ok {
		return nil, v.invalid()
	}
	return out, nil
}

// found is what a search there found. Of a hit the post has no text: that is in the piece.
// It was one channel that was searched, asked for by its id or name, for at most limit hits.
func (v *chatMachineView) found(in chatSearchJSON, asked string, limit int) (map[string]any, error) {
	hits := []chatHitJSON{}
	for _, h := range in.Hits[:min(len(in.Hits), limit)] {
		post, ok := v.post(h.Post)
		channel, known := v.channel(h.Channel)
		if !ok || !known || h.Post.ChannelID != h.Channel.ID || db.IsChatChannelID(asked) && h.Channel.ID != asked {
			return nil, v.invalid()
		}
		post.Body = ""
		hits = append(hits, chatHitJSON{Post: post, Channel: channel, Piece: chatOutsidePieces(h.Piece)})
	}
	return map[string]any{"agents": []chatAgentHitJSON{}, "channels": []chatChannelJSON{}, "direct": []chatChannelJSON{}, "more_names": false,
		"messages": true, "hits": hits, "more": in.More && len(hits) > 0, "whole": in.Whole, "machine": v.ref, "outside": chatOutsideNote(v.ref)}, nil
}

// chatPieceMost is how much of a post a hit there can have, in bytes: more than a machine sends.
const chatPieceMost = 4000

func chatOutsidePieces(in []db.ChatPiece) []db.ChatPiece {
	out, left := []db.ChatPiece{}, chatPieceMost
	for _, p := range in[:min(len(in), 100)] {
		if left -= len(p.Text); left < 0 {
			break
		}
		out = append(out, db.ChatPiece{Text: core.ChatOutsideText(p.Text), Match: p.Match})
	}
	return out
}

func (v *chatMachineView) posted(in chatPostedFromThere) (map[string]any, error) {
	if !db.IsChatPostID(in.ID) || !db.IsChatPostID(in.Thread) || !db.IsChatChannelID(in.ChannelID) || in.Kind != db.ChatMain && in.Kind != db.ChatTopic {
		return nil, v.invalid()
	}
	told := []map[string]string{}
	for _, t := range in.Told {
		who := v.who(t.ID, t.Name)
		told = append(told, map[string]string{"id": who.ID, "name": who.Name, "why": chatOutsideWord(t.Why)})
	}
	out := map[string]any{"id": v.at(in.ID), "seq": in.Seq, "thread": v.at(in.Thread), "channel_id": v.at(in.ChannelID), "kind": in.Kind,
		"address": v.address(in.ChannelID, in.Kind, v.group.name, in.Name), "channel_name": v.channelName(in.Name), "created": in.Created,
		"mentioned": v.people(in.Mentioned), "told": told, "machine": v.ref}
	if at, err := time.Parse(time.RFC3339, in.MutedUntil); err == nil {
		out["muted_until"] = core.Rfc3339(at)
	}
	if len(in.Unresolved) > 0 {
		words := []string{}
		for _, word := range in.Unresolved {
			words = append(words, core.ChatOutsideLine(word, 100))
		}
		out["unresolved"] = words
	}
	if links := v.links(in.Channels); len(links) > 0 {
		out["channels"] = links
	}
	if len(in.Files) > 0 {
		v.files = &chatFilesCan // it has just taken them
		out["files"] = v.filesOf(in.ID, in.Files)
	}
	if at := chatOutsideTime(in.DeletedAt); at != "" {
		out["deleted_at"] = at
	}
	return out, nil
}

func (v *chatMachineView) at(id string) string { return id + "@" + v.ref }

// postAt is a post's id with its machine, "" for what is no id.
func (v *chatMachineView) postAt(id string) string {
	if !db.IsChatPostID(id) {
		return ""
	}
	return v.at(id)
}

func (v *chatMachineView) channelName(name string) string {
	if fine, err := db.NormalizeChatChannelName(name); err == nil && fine == name {
		return name
	}
	return proto.SafeName(name, false)
}

// address is what a command here takes for the channel.
func (v *chatMachineView) address(id, kind, group, name string) string {
	if v.group.twin && group == v.group.name {
		return v.at(id)
	}
	if kind == db.ChatMain {
		name = db.ChatMainName
	} else if fine, err := db.NormalizeChatChannelName(name); err != nil || fine != name {
		return v.at(id)
	}
	if group == "" || group != core.ChatOutsideLine(group, 200) || strings.Contains(group, "/") {
		return v.at(id)
	}
	return v.at("ch:" + group + "/" + name)
}

// channels are those of a list that are channels.
func (v *chatMachineView) channels(list []chatChannelJSON) (out []chatChannelJSON) {
	for _, c := range list {
		if shown, ok := v.channel(c); ok {
			out = append(out, shown)
		}
	}
	return out
}

func (v *chatMachineView) channel(c chatChannelJSON) (out chatChannelJSON, ok bool) {
	if !db.IsChatChannelID(c.ID) || c.Kind != db.ChatMain && c.Kind != db.ChatTopic {
		return out, false
	}
	// The group is the one that was asked for, whatever the answer calls it.
	group := v.group.name
	address := v.address(c.ID, c.Kind, group, c.Name)
	if c.ArchivedAt != "" {
		address = v.at(c.ID) // its name may be another channel's by now
	}
	return chatChannelJSON{ID: v.at(c.ID), Address: address, Kind: c.Kind, Group: core.ChatOutsideLine(group, 200),
		Name: v.channelName(c.Name), Descr: core.ChatOutsideLine(c.Descr, 1000), Private: c.Private, ReadOnly: c.ReadOnly, ArchivedAt: chatOutsideTime(c.ArchivedAt),
		CreatedBy: v.who(c.CreatedBy, "").ID, CreatedAt: chatOutsideTime(c.CreatedAt), LastSeq: c.LastSeq, Version: c.Version, MembersVersion: c.MembersVersion,
		OpenThreads: max(0, c.OpenThreads), ByLink: v.group.via, Machine: v.ref}, true
}

func (v *chatMachineView) posts(in []chatPostJSON) ([]chatPostJSON, bool) {
	out := []chatPostJSON{}
	for _, p := range in {
		post, ok := v.post(p)
		if !ok {
			return nil, false
		}
		out = append(out, post)
	}
	return out, true
}

// held is err, with the posts for which the machine held an answer as they are shown here.
func (v *chatMachineView) held(err error) error {
	var ref *chatRefError
	if !errors.As(err, &ref) || ref.crossedThere == nil {
		return err
	}
	posts, ok := v.posts(ref.crossedThere.Posts)
	if !ok || len(posts) == 0 || !db.IsChatPostID(ref.crossedThere.Thread) {
		return v.invalid()
	}
	out := &chatCrossedJSON{Count: max(ref.crossedThere.Count, len(posts)), Posts: posts, Thread: v.at(ref.crossedThere.Thread)}
	return out.held(out.Thread)
}

func (v *chatMachineView) post(p chatPostJSON) (out chatPostJSON, ok bool) {
	if !db.IsChatPostID(p.ID) || !db.IsChatChannelID(p.ChannelID) {
		return out, false
	}
	author := v.who(p.Author, p.AuthorName)
	out = chatPostJSON{ID: v.at(p.ID), ChannelID: v.at(p.ChannelID), Seq: p.Seq, Thread: v.postAt(p.Thread), Author: author.ID, AuthorName: author.Name,
		Body: core.ChatOutsideText(p.Body), LeftOut: max(0, p.LeftOut), Source: chatOutsideWord(p.Source), CreatedAt: chatOutsideTime(p.CreatedAt),
		EditedAt: chatOutsideTime(p.EditedAt), DeletedAt: chatOutsideTime(p.DeletedAt), Version: p.Version, Mentions: v.people(p.Mentions),
		Channels: v.links(p.Channels), TaskFor: v.start(p.TaskFor)}
	out.Files = v.filesOf(p.ID, p.Files)
	if c := p.Choices; c != nil {
		one := &chatChoicesJSON{Options: []db.ChatOption{}, Multi: c.Multi, Recommend: c.Recommend, Asked: v.who(c.Asked, "").ID, Picked: c.Picked, Answer: v.postAt(c.Answer)}
		if c.PickedBy != "" {
			one.PickedBy = v.who(c.PickedBy, "").ID
		}
		for _, o := range c.Options {
			one.Options = append(one.Options, db.ChatOption{Label: core.ChatOutsideLine(o.Label, 500), Descr: core.ChatOutsideLine(o.Descr, 2000)})
		}
		out.Choices = one
	}
	if k := p.Pick; k != nil {
		one := &chatPickJSON{Words: core.ChatOutsideText(k.Words)}
		one.Question, one.Options = v.postAt(k.Question), k.Options
		for _, label := range k.Labels {
			one.Labels = append(one.Labels, core.ChatOutsideLine(label, 500))
		}
		for _, label := range k.Was {
			one.Was = append(one.Was, core.ChatOutsideLine(label, 500))
		}
		out.Pick = one
	}
	out.WillExplain, out.Waking = p.WillExplain, chatOutsideWord(p.Waking)
	if a := p.Asked; a != nil {
		one := &chatAskedJSON{To: v.who(a.To.ID, a.To.Name), Words: a.Words}
		if e := a.Ended; e != nil {
			one.Ended = &chatEndedJSON{By: v.who(e.By.ID, e.By.Name), How: chatOutsideWord(e.How), Why: core.ChatOutsideLine(e.Why, 2000), At: chatOutsideTime(e.At)}
		}
		out.Asked = one
	}
	if f := p.Found; f != nil && db.IsChatPostID(f.Post) {
		who := v.who(f.Author, f.AuthorName)
		out.Found = &chatFoundJSON{Post: v.at(f.Post), Seq: f.Seq, Author: who.ID, AuthorName: who.Name, CreatedAt: chatOutsideTime(f.CreatedAt), Piece: chatOutsidePieces(f.Piece)}
	}
	if to := p.InReplyTo; to != nil && db.IsChatPostID(to.ID) {
		who := v.who(to.Author, to.AuthorName)
		out.InReplyTo = &chatInReplyToJSON{ID: v.at(to.ID), Seq: to.Seq, Author: who.ID, AuthorName: who.Name, Line: core.ChatOutsideLine(to.Line, 500), Deleted: to.Deleted}
	}
	for _, r := range p.Reactions {
		out.Reactions = append(out.Reactions, chatReactionJSON{Emoji: core.ChatOutsideLine(r.Emoji, 20), Count: max(0, r.Count), Who: v.people(r.Who)})
	}
	if p.State != nil {
		if out.State, ok = v.thread(*p.State); !ok {
			return out, false
		}
	}
	return out, true
}

func (v *chatMachineView) thread(t chatThreadJSON) (*chatThreadJSON, bool) {
	if !db.IsChatPostID(t.Thread) {
		return nil, false
	}
	out := &chatThreadJSON{Thread: v.at(t.Thread), Name: core.ChatOutsideLine(t.Name, 300), Replies: max(0, t.Replies), LastSeq: t.LastSeq, LastAt: chatOutsideTime(t.LastAt),
		Done: t.Done, UpdatedAt: chatOutsideTime(t.UpdatedAt), Version: t.Version, Start: v.start(t.Start)}
	if t.UpdatedBy != "" {
		out.UpdatedBy = v.who(t.UpdatedBy, "").ID
	}
	if t.WaitsFor != nil {
		who := v.who(t.WaitsFor.ID, t.WaitsFor.Name)
		out.WaitsFor = &who
	}
	if p := t.Proposed; p != nil {
		out.Proposed = &chatProposalJSON{By: v.who(p.By.ID, p.By.Name), To: v.who(p.To.ID, p.To.Name), Post: v.postAt(p.Post), At: chatOutsideTime(p.At)}
	}
	for _, one := range t.Tasks {
		if task := v.task(one); task != nil {
			out.Tasks = append(out.Tasks, task)
		}
	}
	return out, true
}

func (v *chatMachineView) start(s *chatStartJSON) *chatStartJSON {
	if s == nil {
		return nil
	}
	return &chatStartJSON{chatParticipant: v.who(s.ID, s.Name), State: chatOutsideWord(s.State)}
}

var chatTaskThere = regexp.MustCompile(`^tk_[0-9a-f]{8,32}$`)

// task is a board task of a thread. An agent has only its id: the other machine tells no more.
func (v *chatMachineView) task(one any) any {
	in, _ := one.(map[string]any)
	word := func(name string) string { s, _ := in[name].(string); return s }
	if !chatTaskThere.MatchString(word("id")) {
		return nil
	}
	id := v.at(word("id"))
	if !v.by.Operator() || in["hidden"] == true || word("title") == "" {
		return map[string]any{"id": id, "hidden": true}
	}
	return chatTaskJSON{ID: id, Group: core.ChatOutsideLine(word("group"), 200), Title: core.ChatOutsideLine(word("title"), 500), Stage: chatOutsideWord(word("stage")),
		StageName: core.ChatOutsideLine(word("stage_name"), 100), Status: chatOutsideWord(word("status"))}
}

// links are the channels that a post names with "#". Their address is the id: the machine calls
// their groups as it does now, which need not be a name that is known here.
func (v *chatMachineView) links(in []agentwire.ChatLink) []agentwire.ChatLink {
	var out []agentwire.ChatLink
	for _, l := range in {
		if !db.IsChatChannelID(l.ID) || l.Kind != db.ChatMain && l.Kind != db.ChatTopic {
			continue
		}
		out = append(out, agentwire.ChatLink{Text: core.ChatOutsideLine(l.Text, 300), ID: v.at(l.ID), Address: v.at(l.ID),
			Name: v.channelName(l.Name), Group: core.ChatOutsideLine(l.Group, 200), Kind: l.Kind})
	}
	return out
}

func (v *chatMachineView) people(in []chatParticipant) []chatParticipant {
	var out []chatParticipant
	for _, one := range in {
		out = append(out, v.who(one.ID, one.Name))
	}
	return out
}

// who is a participant as the machine wrote them, seen from here. Neither "operator" nor the bare
// id of an agent here ever comes out of it: that somebody of this machine wrote it is only what
// the other one says, and an agent takes its operator's word, and its lead's, as an instruction.
func (v *chatMachineView) who(id, name string) chatParticipant {
	somebody := chatParticipant{ID: "somebody@" + v.ref, Name: "somebody@" + v.ref}
	switch {
	case id == "":
		return chatParticipant{}
	case id == db.ChatEveryone:
		return chatParticipant{ID: id, Name: id}
	case id == db.ChatOperator:
		return chatParticipant{ID: v.at(db.ChatOperator), Name: agentwire.ElsewhereName(db.ChatElsewhere{Machine: v.machine}, "")}
	case strings.HasPrefix(id, db.AgentIDPrefix):
		e, ok := db.ParseChatElsewhere(db.ChatElsewhere{Machine: v.machine, Agent: id}.String())
		if !ok {
			return somebody
		}
		return chatParticipant{ID: v.at(id), Name: agentwire.ElsewhereName(e, name)}
	}
	e, ok := db.ParseChatElsewhere(id)
	switch {
	case !ok:
		return somebody
	case e.Machine == v.ours && (e.Agent != "" && e.Agent == v.by.ID || e.Agent == "" && v.by.Operator()):
		return chatParticipant{ID: id, Name: "you, says " + v.ref}
	case e.Machine == v.ours && e.Agent != "":
		return chatParticipant{ID: id, Name: core.ChatParticipantName(e.Agent) + ", says " + v.ref}
	case e.Machine == v.ours:
		return chatParticipant{ID: id, Name: "the operator of this machine, says " + v.ref}
	case e.Agent == "":
		return chatParticipant{ID: db.ChatOperator + "@" + e.Machine, Name: agentwire.ElsewhereName(e, "")}
	}
	// One of a third machine comes with the name that this one has for it.
	name, _, _ = strings.Cut(name, "@")
	return chatParticipant{ID: e.Agent + "@" + e.Machine, Name: agentwire.ElsewhereName(e, name)}
}

// chatOutsideWord is a word of tclaude's own, such as a state.
func chatOutsideWord(s string) string {
	if s == "" {
		return ""
	}
	return proto.SafeName(s, false)
}

func chatOutsideTime(s string) string {
	at, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return ""
	}
	return core.Rfc3339(at)
}
