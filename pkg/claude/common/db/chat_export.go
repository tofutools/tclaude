package db

import (
	"cmp"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/tofutools/tclaude/pkg/claude/common/emoji"
	"github.com/tofutools/tclaude/pkg/claude/common/groupexport"
)

// CollectGroupChat gathers the given open channels of the group for its export.
func CollectGroupChat(groupID int64, channels []*ChatChannel) (*groupexport.Chat, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	out := &groupexport.Chat{Channels: []groupexport.ChatChannel{}, Agents: map[string]string{}}
	type pair struct{ agent, conv string }
	agents, err := queryRows(d, func(s rowScanner) (p pair, err error) { return p, s.Scan(&p.agent, &p.conv) },
		`SELECT agent_id, current_conv_id FROM agents WHERE current_conv_id <> '' AND agent_id IN (
			SELECT agent_id FROM agent_group_members WHERE group_id = ?1 UNION SELECT agent_id FROM agent_group_owners WHERE group_id = ?1)`, groupID)
	if err != nil {
		return nil, fmt.Errorf("collect chat agents: %w", err)
	}
	for _, a := range agents {
		out.Agents[a.agent] = a.conv
	}
	admins, err := ChatAdmins("")
	if err != nil {
		return nil, fmt.Errorf("collect chat admins: %w", err)
	}
	for _, c := range channels {
		if c.Private || c.Kind == ChatDirect || c.GroupID != groupID {
			return nil, fmt.Errorf("channel %s is not an open one of the group", c.ID)
		}
		posts, files, err := collectChatPosts(d, c.ID)
		if err != nil {
			return nil, fmt.Errorf("collect channel %s: %w", c.ID, err)
		}
		if c.Kind == ChatMain && len(posts) == 0 && c.Descr == "" {
			continue // every group has it
		}
		ch := groupexport.ChatChannel{ID: c.ID, Descr: c.Descr, CreatedBy: c.CreatedBy,
			CreatedAt: chatExportTime(c.CreatedAt), ArchivedAt: chatExportTime(c.ArchivedAt), Posts: posts}
		if c.Kind == ChatTopic {
			ch.Name, ch.Admins = c.Name, append([]string{}, admins[c.ID]...)
		}
		out.Channels = append(out.Channels, ch)
		out.LeftOut.Files += files
	}
	// Nothing tells of a channel that is not in the file: it can be a private one.
	in := map[string]bool{}
	for _, c := range out.Channels {
		in[c.ID] = true
		for _, p := range c.Posts {
			in[p.ID] = true
		}
	}
	for _, c := range out.Channels {
		for i := range c.Posts {
			if from := c.Posts[i].Copied; from != nil && !in[from.Post] {
				from.Post = ""
			}
			c.Posts[i].Links = slices.DeleteFunc(c.Posts[i].Links, func(l groupexport.ChatLink) bool { return !in[l.Channel] })
		}
	}
	return out, nil
}

func collectChatPosts(d *sql.DB, channelID string) (out []groupexport.ChatPost, files int, err error) {
	posts, err := queryRows(d, scanChatPost, chatPostSelect+` WHERE p.channel_id = ? ORDER BY p.seq`, channelID)
	if err != nil {
		return nil, 0, err
	}
	out = make([]groupexport.ChatPost, 0, len(posts))
	at := make(map[string]int, len(posts))
	for i, p := range posts {
		at[p.ID] = i
		post := groupexport.ChatPost{ID: p.ID, Root: p.RootID, Author: p.Author, AuthorName: p.AuthorName, Title: p.Title, Body: p.Body, Waking: p.Waking, InReplyTo: p.InReplyTo,
			Source: p.Source, Asks: p.Asks, CreatedAt: chatExportTime(p.CreatedAt), EditedAt: chatExportTime(p.EditedAt), DeletedAt: chatExportTime(p.DeletedAt)}
		if p.Choices != nil {
			post.Choices = json.RawMessage(p.Choices.stored())
		}
		if p.Pick != nil {
			post.Pick = json.RawMessage(p.Pick.stored())
		}
		if p.IsEnded() {
			post.Ended = &groupexport.ChatEnded{By: p.Ended.By, Why: p.Ended.Why, At: p.Ended.At, Explains: p.Ended.Explains}
		}
		post.Ends = p.Ended != nil && p.Ended.Ends
		if c := p.Copied; c != nil {
			post.Copied = &groupexport.ChatCopied{Copy: c.Copy, N: c.Ordinal, Of: c.Of, Post: c.Post, Author: c.Author, AuthorName: c.AuthorName, At: chatExportTime(c.WrittenAt())}
		}
		out = append(out, post)
	}
	// What is of a post that came in between is left out with it.
	of := func(id string) *groupexport.ChatPost {
		if i, ok := at[id]; ok {
			return &out[i]
		}
		return &groupexport.ChatPost{}
	}
	starts, err := ChatStartsOf(posts)
	if err != nil {
		return nil, 0, err
	}
	for id, s := range starts {
		p := of(id)
		p.StartedFor, p.StartFailed = &groupexport.ChatMention{ID: s.Agent, Name: s.Name}, s.Why
	}
	type mention struct {
		post string
		groupexport.ChatMention
	}
	mentions, err := queryRows(d, func(s rowScanner) (m mention, err error) { return m, s.Scan(&m.post, &m.ID, &m.Name) },
		`SELECT post_id, participant, name FROM chat_mentions WHERE channel_id = ? ORDER BY seq, participant`, channelID)
	if err != nil {
		return nil, 0, err
	}
	for _, m := range mentions {
		p := of(m.post)
		p.Mentions = append(p.Mentions, m.ChatMention)
	}
	type link struct {
		post string
		groupexport.ChatLink
	}
	links, err := queryRows(d, func(s rowScanner) (l link, err error) { return l, s.Scan(&l.post, &l.Text, &l.Channel) },
		`SELECT l.post_id, l.text, l.channel_id FROM chat_channel_links l JOIN chat_posts p ON p.id = l.post_id WHERE p.channel_id = ? ORDER BY p.seq, l.text`, channelID)
	if err != nil {
		return nil, 0, err
	}
	for _, l := range links {
		p := of(l.post)
		p.Links = append(p.Links, l.ChatLink)
	}
	reactions, err := queryRows(d, scanChatReaction, chatReactionSelect+` JOIN chat_posts p ON p.id = r.post_id WHERE p.channel_id = ? ORDER BY `+chatReactionOrder, channelID)
	if err != nil {
		return nil, 0, err
	}
	for _, r := range reactions {
		p := of(r.post)
		p.Reactions = append(p.Reactions, groupexport.ChatReaction{Emoji: r.emoji, ID: r.who.Participant, Name: r.who.Name, At: chatExportTime(r.at.Time())})
	}
	attached, err := queryRows(d, scanChatFile, chatFileSelect+` WHERE post_id IN (SELECT id FROM chat_posts WHERE channel_id = ?) ORDER BY post_id, ordinal`, channelID)
	if err != nil {
		return nil, 0, err
	}
	for _, f := range attached {
		if _, ok := at[f.PostID]; ok {
			files++
		}
		p := of(f.PostID)
		p.Files = append(p.Files, groupexport.ChatFile{Name: f.Filename, Bytes: f.SizeBytes})
	}
	threads, err := queryRows(d, scanChatThread, chatThreadSelect+` WHERE t.channel_id = ? AND (t.state = 'done' OR t.title <> '')`, channelID)
	if err != nil {
		return nil, 0, err
	}
	for _, t := range threads {
		p := of(t.RootID)
		p.ThreadName = t.Name
		if !t.Done {
			continue
		}
		p.DoneBy, p.DoneAt = t.UpdatedBy, chatExportTime(t.UpdatedAt)
	}
	return out, files, nil
}

func chatExportTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// CheckGroupChat refuses a chat from a file that this store could not have written.
func CheckGroupChat(chat *groupexport.Chat) error {
	mains, names, ids := 0, map[string]bool{}, map[string]bool{}
	for _, c := range chat.Channels {
		if c.ID == "" || ids[c.ID] {
			return chatInvalid("channel %q has no id, or is there twice", c.ID)
		}
		ids[c.ID] = true
		if c.Name == "" {
			if mains++; mains > 1 {
				return chatInvalid("the group has two main channels")
			}
			if c.ArchivedAt != "" {
				return chatInvalid("the group's main channel is archived")
			}
		} else if name, err := NormalizeChatChannelName(c.Name); err != nil {
			return err
		} else if name != c.Name || c.ArchivedAt == "" && names[name] {
			return chatInvalid("the channel name %q is not one, or there twice", c.Name)
		} else if c.ArchivedAt == "" {
			names[name] = true
		}
		if len(c.Descr) > ChatDescrMaxBytes {
			return chatInvalid("a channel description has at most %d bytes", ChatDescrMaxBytes)
		}
		if err := checkChatTimes(c.CreatedAt, c.ArchivedAt); err != nil {
			return err
		}
		roots := map[string]string{} // the thread of each post so far
		copies := map[string]bool{}
		for _, p := range c.Posts {
			if p.ID == "" || ids[p.ID] || p.Author == "" || p.Author == ChatEveryone {
				return chatInvalid("post %q has no id or author, or is there twice", p.ID)
			}
			ids[p.ID] = true
			if p.Root != "" && roots[p.Root] != p.Root {
				return chatInvalid("post %s answers one that is not before it", p.ID)
			}
			if p.Root != "" && p.DoneAt != "" {
				return chatInvalid("post %s is an answer and cannot be done", p.ID)
			}
			if name, err := CheckChatThreadName(p.ThreadName); err != nil || name != p.ThreadName || p.Root != "" && name != "" {
				return chatInvalid("post %s names a thread as it cannot be", p.ID)
			}
			roots[p.ID] = cmp.Or(p.Root, p.ID)
			if p.InReplyTo != "" && (p.InReplyTo == p.ID || roots[p.InReplyTo] != roots[p.ID]) {
				return chatInvalid("post %s replies to none of its thread", p.ID)
			}
			if p.DeletedAt == "" {
				if p.StartedFor != nil && p.StartedFor.ID == "" || len(p.StartFailed) > ChatDescrMaxBytes {
					return chatInvalid("post %s is a task for nobody", p.ID)
				}
				if err := CheckChatBody(p.Body, len(p.Files) > 0 || p.StartedFor != nil); err != nil {
					return fmt.Errorf("post %s: %w", p.ID, err)
				}
			}
			if err := checkChatTimes(p.CreatedAt, p.EditedAt, p.DeletedAt, p.DoneAt); err != nil {
				return err
			}
			if from := p.Copied; from != nil {
				one := fmt.Sprint(from.Copy, " ", from.N)
				if from.Author == "" || from.Author == ChatEveryone || from.N < 1 || from.N > from.Of || copies[one] {
					return chatInvalid("post %s is a copy that cannot be one", p.ID)
				}
				copies[one] = true
				if err := checkChatTimes(from.At); err != nil {
					return err
				}
			}
			for _, r := range p.Reactions {
				if r.ID == "" || r.ID == ChatEveryone {
					return chatInvalid("post %s has a reaction of nobody", p.ID)
				}
				if err := checkChatTimes(r.At); err != nil {
					return err
				}
			}
			var choices *ChatChoices
			if len(p.Choices) > 0 {
				if err := json.Unmarshal(p.Choices, &choices); err != nil || choices == nil {
					return chatInvalid("post %s has choices that cannot be read", p.ID)
				}
				if err := choices.tidy(); err != nil {
					return fmt.Errorf("post %s: %w", p.ID, err)
				}
			}
			if p.Ended != nil {
				if p.Asks == "" || p.Ended.By != p.Asks && p.Ended.By != p.Author {
					return chatInvalid("post %s is a question that somebody else ended", p.ID)
				}
				if err := checkChatEndWhy(p.Ended.Why); err != nil {
					return err
				}
				if err := checkChatTimes(p.Ended.At); err != nil {
					return err
				}
			}
			var pick *ChatPick
			if len(p.Pick) > 0 {
				if err := json.Unmarshal(p.Pick, &pick); err != nil || pick == nil || roots[pick.Question] != roots[p.ID] {
					return chatInvalid("post %s picks from no question of its thread", p.ID)
				}
			}
		}
	}
	return nil
}

// checkChatTimes: the first must be there.
func checkChatTimes(at ...string) error {
	for i, s := range at {
		if s == "" && i > 0 {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, s)
		if err == nil {
			_, err = timeToUnixNano(t)
		}
		if err != nil {
			return chatInvalid("%q is not a time", s)
		}
	}
	return nil
}

// chatIDInText finds the ids that posts write of each other, of channels and of agents.
var chatIDInText = regexp.MustCompile(`\b(?:(?:po|ch)_[0-9a-f]{12}|` + AgentIDPrefix + `[0-9a-f]{32})\b`)

// chatImport writes a file's chat into the group that the import makes.
type chatImport struct {
	*importCtx
	chat *groupexport.Chat
	now  time.Time
	// ids are the new ids of channels, posts and participants by those in the file.
	ids map[string]string
	// found are the channels that the posts name, by the new ids of both.
	found map[string][]ChatLink
	// threads are the channel and the thread of each post in the file, and copies the new numbers of
	// ChatCopied.Copy.
	threads map[string][2]string
	copies  map[int64]int64
}

// chat lands the file's channels, which CheckGroupChat passed. The group is new, so they
// meet no channel that is there. An id that is taken here gets a new one, everywhere in
// the chat. Nobody is told, and nothing in it is new to anybody or waits for them.
func (c *importCtx) chat() error {
	if c.exp.Chat == nil {
		return nil
	}
	in := &chatImport{importCtx: c, chat: c.exp.Chat, now: time.Now(), ids: map[string]string{}, found: map[string][]ChatLink{},
		threads: map[string][2]string{}, copies: map[int64]int64{}}
	if err := in.run(); err != nil {
		return fmt.Errorf("import: chat: %w", err)
	}
	return nil
}

func (in *chatImport) run() error {
	for _, c := range in.chat.Channels {
		if err := in.keepOrNew(c.ID, "ch_", `SELECT EXISTS(SELECT 1 FROM chat_channels WHERE id = ?)`); err != nil {
			return err
		}
		if err := in.participant(c.CreatedBy); err != nil {
			return err
		}
		for _, who := range c.Admins {
			if err := in.participant(who); err != nil {
				return err
			}
		}
		for _, p := range c.Posts {
			if err := in.keepOrNew(p.ID, "po_", `SELECT EXISTS(SELECT 1 FROM chat_posts WHERE id = ?)`); err != nil {
				return err
			}
			in.threads[p.ID] = [2]string{c.ID, cmp.Or(p.Root, p.ID)}
			if p.Copied != nil {
				if err := in.participant(p.Copied.Author); err != nil {
					return err
				}
			}
			for _, who := range []string{p.Author, p.Asks, p.DoneBy} {
				if err := in.participant(who); err != nil {
					return err
				}
			}
			if p.StartedFor != nil {
				if err := in.participant(p.StartedFor.ID); err != nil {
					return err
				}
			}
			for _, m := range p.Mentions {
				if err := in.participant(m.ID); err != nil {
					return err
				}
			}
			for _, r := range p.Reactions {
				if err := in.participant(r.ID); err != nil {
					return err
				}
			}
		}
	}
	names, err := in.channelNames()
	if err != nil {
		return err
	}
	for i, c := range in.chat.Channels {
		if err := in.channel(c, names[i]); err != nil {
			return err
		}
	}
	if at := in.exp.Group.ChatStartChannel; IsChatChannelID(at) && in.ids[at] != "" {
		if err := in.chatStartChannel(in.ids[at]); err != nil {
			return err
		}
	}
	for post, links := range in.found {
		if err := setChatLinksTx(in.tx, post, links); err != nil {
			return err
		}
	}
	return in.markRead()
}

// keepOrNew keeps an id that is free here.
func (in *chatImport) keepOrNew(id, prefix, taken string) error {
	is := true
	if isChatID(id, prefix) {
		if err := in.tx.QueryRow(taken, id).Scan(&is); err != nil {
			return err
		}
	}
	if is {
		in.ids[id] = newChatID(prefix)
	} else {
		in.ids[id] = id
	}
	return nil
}

// participant finds who an id in the file is here. One of the file's agents is the
// agent that this import made of it. Anybody else is not taken for the agent that has
// that id here, as with the file's messages (agentd/import_foreign_refs.go): they get a
// new id, and the posts keep the name. The file's operator is ChatImportedOperator, also
// when the operator imports it.
func (in *chatImport) participant(id string) error {
	if _, ok := in.ids[id]; ok {
		return nil
	}
	switch id {
	case "", ChatEveryone:
		in.ids[id] = id
		return nil
	case ChatOperator, ChatImportedOperator:
		in.ids[id] = ChatImportedOperator
		return nil
	}
	if conv, ok := in.plan.ConvRemap[in.chat.Agents[id]]; ok && conv != "" {
		agentID, err := agentIDForConvTx(in.tx, conv)
		if err != nil {
			return err
		}
		if agentID != "" && in.createdActors[agentID] {
			in.ids[id] = agentID
			return nil
		}
	}
	taken := true
	if hexPart, ok := strings.CutPrefix(id, AgentIDPrefix); ok && len(hexPart) == 32 && strings.ToLower(id) == id {
		if _, err := hex.DecodeString(hexPart); err == nil {
			if err := in.tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM agents WHERE agent_id = ?)`, id).Scan(&taken); err != nil {
				return err
			}
		}
	}
	if taken {
		in.ids[id] = NewAgentID()
	} else {
		in.ids[id] = id
	}
	return nil
}

// called is the name to store for an id in the file.
func (in *chatImport) called(id, name string) string {
	if in.ids[id] == ChatImportedOperator {
		return ChatImportedOperator
	}
	return name
}

// channelNames are the channels' names, another one for a channel that is called as the
// new group is: the main channel answers to that.
func (in *chatImport) channelNames() ([]string, error) {
	group := norm.NFC.String(strings.ToLower(in.plan.TargetName))
	names := make([]string, len(in.chat.Channels))
	for i, c := range in.chat.Channels {
		names[i] = c.Name
	}
	for i, c := range in.chat.Channels {
		if c.Name == "" || c.Name != group {
			continue
		}
		base := []rune(c.Name)
		base = base[:min(len(base), ChatChannelNameMaxRunes-5)]
		for n := 2; ; n++ {
			name, err := NormalizeChatChannelName(fmt.Sprintf("%s-%d", string(base), n))
			if err != nil {
				return nil, err
			}
			if name != group && !slices.Contains(names, name) {
				names[i] = name
				break
			}
		}
		in.chatRenamed = append(in.chatRenamed, c.Name+" as "+names[i])
	}
	return names, nil
}

func (in *chatImport) text(s string) string {
	return chatIDInText.ReplaceAllStringFunc(s, func(id string) string { return cmp.Or(in.ids[id], id) })
}

func (in *chatImport) channel(c groupexport.ChatChannel, name string) error {
	id, last := in.ids[c.ID], len(c.Posts)
	kind := ChatMain
	if name != "" {
		kind = ChatTopic
	}
	if _, err := in.tx.Exec(`INSERT INTO chat_channels (id, kind, group_id, name, descr, created_by, created_at, archived_at, last_seq, version)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, kind, in.newGroupID, name, in.text(c.Descr), in.ids[c.CreatedBy],
		dbTimeText(c.CreatedAt), nullableDBTimeText(c.ArchivedAt), last, last); err != nil {
		return err
	}
	admins := c.Admins
	if admins == nil {
		admins = []string{c.CreatedBy}
	}
	for _, who := range admins {
		if name == "" || who == "" || in.ids[who] == ChatImportedOperator || who == ChatEveryone {
			continue
		}
		if _, err := in.tx.Exec(`INSERT OR IGNORE INTO chat_admins (channel_id, participant, added_by, added_at) VALUES (?, ?, ?, ?)`,
			id, in.ids[who], in.ids[c.CreatedBy], dbTimeText(c.CreatedAt)); err != nil {
			return err
		}
	}
	type thread struct{ replies, last int }
	threads := map[string]thread{}
	for i, p := range c.Posts {
		seq := i + 1
		if err := in.post(id, seq, p); err != nil {
			return fmt.Errorf("post %s: %w", p.ID, err)
		}
		if p.Root != "" {
			threads[p.Root] = thread{threads[p.Root].replies + 1, seq}
		}
	}
	for _, p := range c.Posts {
		t, answered := threads[p.ID]
		if !answered && p.DoneAt == "" && p.ThreadName == "" {
			continue
		}
		state, by, at := "open", p.Author, p.CreatedAt
		if p.DoneAt != "" {
			state, by, at = "done", p.DoneBy, p.DoneAt
		}
		if _, err := in.tx.Exec(`INSERT INTO chat_threads (root_id, channel_id, title, state, replies, last_seq, updated_by, updated_at, version)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, in.ids[p.ID], id, p.ThreadName, state, t.replies, t.last, in.ids[by], dbTimeText(at), last); err != nil {
			return err
		}
		if err := listChatThreadTx(in.tx, in.ids[p.ID]); err != nil {
			return err
		}
	}
	return nil
}

// copied keeps that a post is a copy. Where the original is not in the file, nothing leads to it.
func (in *chatImport) copied(id string, p groupexport.ChatPost) error {
	from := p.Copied
	if from == nil {
		return nil
	}
	if _, ok := in.copies[from.Copy]; !ok {
		at := in.threads[from.Post]
		res, err := in.tx.Exec(`INSERT INTO chat_copies (from_channel, from_root, to_root, made_by, made_at, posts) VALUES (?, ?, ?, ?, ?, ?)`,
			in.ids[at[0]], in.ids[at[1]], in.ids[cmp.Or(p.Root, p.ID)], in.ids[p.Author], dbTimeText(p.CreatedAt), from.Of)
		if err != nil {
			return err
		}
		if in.copies[from.Copy], err = res.LastInsertId(); err != nil {
			return err
		}
	}
	at, err := time.Parse(time.RFC3339Nano, from.At)
	if err != nil {
		return err
	}
	return addChatCopiedTx(in.tx, id, &ChatCopied{Copy: in.copies[from.Copy], Ordinal: from.N, Post: in.ids[from.Post],
		Author: in.ids[from.Author], AuthorName: in.called(from.Author, from.AuthorName), At: at.UnixNano()})
}

func (in *chatImport) post(channelID string, seq int, p groupexport.ChatPost) error {
	id := in.ids[p.ID]
	var choices *ChatChoices
	var pick *ChatPick
	var ended *ChatQuestionEnd
	title, body, mentions := "", "", []groupexport.ChatMention(nil)
	if p.DeletedAt == "" {
		// Cut and not refused: a live reply takes a subject of any length.
		title, mentions = truncateUTF8(in.text(p.Title), ChatPostMaxBytes), p.Mentions
		if len(p.Choices) > 0 {
			if err := json.Unmarshal(p.Choices, &choices); err != nil {
				return err
			}
		}
		if len(p.Pick) > 0 {
			if err := json.Unmarshal(p.Pick, &pick); err != nil {
				return err
			}
			pick.Question = in.ids[pick.Question]
			body = p.Body // it repeats the labels, which stay as they are
		} else {
			body = in.text(p.Body)
		}
		if p.Ended != nil {
			ended = &ChatQuestionEnd{By: in.ids[p.Ended.By], Why: in.text(p.Ended.Why), At: p.Ended.At, Explains: p.Ended.Explains && p.Ended.By == p.Asks}
		} else if p.Ends {
			ended = &ChatQuestionEnd{Ends: true}
		}
		body = chatWithoutFiles(body, p.Files)
	}
	if _, err := in.tx.Exec(`INSERT INTO chat_posts (id, channel_id, seq, root_id, author, author_name, title, body, source, asks, choices, pick, ended, waking, in_reply_to, version, created_at, edited_at, deleted_at)
		VALUES (?, ?, ?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, channelID, seq, in.ids[p.Root], in.ids[p.Author], in.called(p.Author, p.AuthorName), title, body,
		p.Source, in.ids[p.Asks], choices.stored(), pick.stored(), ended.stored(), p.Waking, in.ids[p.InReplyTo], seq,
		dbTimeText(p.CreatedAt), nullableDBTimeText(p.EditedAt), nullableDBTimeText(p.DeletedAt)); err != nil {
		return err
	}
	if err := in.copied(id, p); err != nil {
		return err
	}
	if p.DeletedAt == "" {
		in.links(id, p.Links)
		if err := in.start(id, p); err != nil {
			return err
		}
		if err := in.reactions(id, p.Reactions); err != nil {
			return err
		}
	}
	for _, m := range mentions {
		if _, err := in.tx.Exec(`INSERT OR IGNORE INTO chat_mentions (participant, channel_id, seq, post_id, name) VALUES (?, ?, ?, ?, ?)`,
			in.ids[m.ID], channelID, seq, id, m.Name); err != nil {
			return err
		}
	}
	return nil
}

// start says for whom the post is a task. How a start that was under way went, the file does
// not know.
func (in *chatImport) start(id string, p groupexport.ChatPost) error {
	if p.StartedFor == nil {
		return nil
	}
	state, why := ChatStartRunning, in.text(p.StartFailed)
	if why != "" {
		state = ChatStartFailed
	}
	_, err := in.tx.Exec(`INSERT INTO chat_starts (post_id, root_id, agent_id, name, state, why, started_by, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, cmp.Or(in.ids[p.Root], id), in.ids[p.StartedFor.ID], in.called(p.StartedFor.ID, in.text(p.StartedFor.Name)), state, why, in.ids[p.Author], dbTimeText(p.CreatedAt))
	return err
}

// reactions leaves out what is no emoji here, as one that only a newer tclaude knows.
// Nobody is told of them.
func (in *chatImport) reactions(postID string, reactions []groupexport.ChatReaction) error {
	places := map[string]int{}
	for _, r := range reactions {
		if !emoji.Is(r.Emoji) || places[r.Emoji] == 0 && len(places) == ChatReactionsMax {
			continue
		}
		if places[r.Emoji] == 0 {
			places[r.Emoji] = len(places) + 1
		}
		if _, err := in.tx.Exec(`INSERT OR IGNORE INTO chat_reactions (post_id, emoji, participant, name, created_at, place) VALUES (?, ?, ?, ?, ?, ?)`,
			postID, r.Emoji, in.ids[r.ID], in.called(r.ID, r.Name), dbTimeText(r.At), places[r.Emoji]); err != nil {
			return err
		}
	}
	return nil
}

// links leaves out one to a channel that the file does not have. The others may come later
// in the file, so that they are written at the end (run).
func (in *chatImport) links(postID string, links []groupexport.ChatLink) {
	for _, l := range links {
		if l.Text != "" && slices.ContainsFunc(in.chat.Channels, func(c groupexport.ChatChannel) bool { return c.ID == l.Channel }) {
			in.found[postID] = append(in.found[postID], ChatLink{Text: l.Text, Channel: in.ids[l.Channel]})
		}
	}
}

// chatNoFilesMax is how long the note about a post's files gets at most.
const chatNoFilesMax = 8 << 10

// chatWithoutFiles says at a post which files it had. A text that leaves no room for that
// is cut, as no post may be longer than ChatPostMaxBytes.
func chatWithoutFiles(body string, files []groupexport.ChatFile) string {
	if len(files) == 0 {
		return body
	}
	var names []string
	for _, f := range files {
		names = append(names, fmt.Sprintf("%s (%s)", f.Name, chatFileSize(f.Bytes)))
	}
	list := chatCut(strings.Join(names, ", "), chatNoFilesMax)
	note := "\n\n[Not in the group's export: " + list + "]"
	return strings.TrimPrefix(chatCut(body, ChatPostMaxBytes-len(note))+note, "\n\n")
}

func chatCut(s string, most int) string {
	if len(s) <= most {
		return s
	}
	return strings.ToValidUTF8(s[:most-len("…")], "") + "…"
}

func chatFileSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}

// chatThreadsToMark are the threads that would have something new for ?1: theirs, and those
// with an answer to everybody, which counts for whoever was in the group by then.
const chatThreadsToMark = chatThreadsIn + ` UNION SELECT p.root_id FROM chat_mentions n JOIN chat_posts p ON p.id = n.post_id
	WHERE n.participant = '` + ChatEveryone + `' AND n.channel_id = ?2 AND p.root_id IS NOT NULL`

// markRead: the operator and everybody in the group has read what the file brought.
func (in *chatImport) markRead() error {
	agents, err := queryRows(in.tx, func(s rowScanner) (id string, err error) { return id, s.Scan(&id) },
		`SELECT agent_id FROM agent_group_members WHERE group_id = ?1 UNION SELECT agent_id FROM agent_group_owners WHERE group_id = ?1`, in.newGroupID)
	if err != nil {
		return err
	}
	for _, c := range in.chat.Channels {
		if len(c.Posts) == 0 {
			continue
		}
		id, last := in.ids[c.ID], int64(len(c.Posts))
		if _, err := setChatReadingTx(in.tx, ChatOperator, ChatReading{ChannelID: id, Seq: last, Threads: true}, in.now); err != nil {
			return err
		}
		for _, agentID := range agents {
			if _, err := setChatReadTx(in.tx, agentID, ChatReading{ChannelID: id, Seq: last}, in.now); err != nil {
				return err
			}
			roots, err := queryRows(in.tx, func(s rowScanner) (root string, err error) { return root, s.Scan(&root) }, chatThreadsToMark, agentID, id)
			if err != nil {
				return err
			}
			for _, root := range roots {
				if _, err := setChatReadTx(in.tx, agentID, ChatReading{ChannelID: id, Thread: root, Seq: last}, in.now); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
