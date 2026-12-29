package db

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// The chat's store: channels of a group and the posts in them. A post is
// stored once and everybody reads that same post. Who may read or write is
// the daemon's question; the store refuses only what can be nobody's to do
// (a post in an archived channel, a reply to a post in another one).
//
// A participant is an agent id or ChatOperator, never a conversation id, so a
// new conversation of an agent is the same participant.

const (
	ChatMain   = "main"   // a group's own channel; every member is in it
	ChatTopic  = "topic"  // made under a group's main channel
	ChatDirect = "direct" // between its members only

	// ChatOperator is the operator as a participant.
	ChatOperator = OperatorAssignee

	// ChatImportedOperator is the operator that an imported file speaks of. A file can come
	// from another machine, so that is nobody here. It is shown as it is.
	ChatImportedOperator = "operator (imported)"
	// ImportedTclaude is the sender of an imported file's mail that no agent wrote and that the
	// file does not mark as its operator's: the tclaude over there, such as a startup context.
	ImportedTclaude = "tclaude (imported)"

	// ChatSteward is a stored member that means whoever has the Steward's seat now, and
	// nobody while it is empty. It is nobody's id, and writes nothing itself.
	ChatSteward = "steward"

	// ChatMainName reaches a group's main channel whatever the group is
	// called, so no other channel can have the name.
	ChatMainName = "main"

	// ChatEveryone is stored as named when a post names everybody in the
	// channel, whoever that is when it is read.
	ChatEveryone = "channel"

	ChatPostMaxBytes        = 64 << 10
	ChatChannelNameMaxRunes = 40
	ChatDescrMaxBytes       = 1000
	chatClientKeyMaxBytes   = 200
)

var (
	ErrChatChannelNotFound = errors.New("no such channel")
	ErrChatPostNotFound    = errors.New("no such post")
	ErrChatNameTaken       = errors.New("there is a channel with this name already")
	// ErrChatReadOnly: the channel or its group is archived, or its group is
	// deleted.
	ErrChatReadOnly = errors.New("the channel is archived and can only be read")
	// ErrChatChangedMeanwhile: what is to be confirmed is not what was read.
	ErrChatChangedMeanwhile = errors.New("it changed or got a new answer meanwhile; read it again")
	// ErrChatNotProposed: the thread is open, and nobody proposes it as done (any more).
	ErrChatNotProposed = errors.New("nobody proposes this thread as done now; read it, and to mark it done all the same: tclaude agent chat done")
	// ErrChatKeyConflict: the key was used for a different post.
	ErrChatKeyConflict = errors.New("this key was already used for a different post")
)

// ChatInvalidError is a value the store refuses.
type ChatInvalidError struct{ Reason string }

func (e *ChatInvalidError) Error() string { return e.Reason }

func chatInvalid(format string, args ...any) error {
	return &ChatInvalidError{Reason: fmt.Sprintf(format, args...)}
}

// ChatLimitError: the group has as many active channels as it may.
type ChatLimitError struct{ Limit int }

func (e *ChatLimitError) Error() string {
	return fmt.Sprintf("the group already has %d active channels, which is the limit; archive one first", e.Limit)
}

// ChatChannel is a channel.
type ChatChannel struct {
	ID   string
	Kind string
	// GroupID is 0 for a direct channel, one in no group, and once the group is deleted.
	GroupID int64
	// GroupName is the group's name, the last one if the group is deleted.
	GroupName     string
	GroupArchived bool
	// FormerGroupID is the deleted group's id, which no other group gets.
	FormerGroupID int64
	// Ungrouped: it was made in no group. It is private, and all who are in it are stored
	// as guests are.
	Ungrouped bool
	// Name is the group's name for a main channel, "" for a direct one.
	Name       string
	Descr      string
	Private    bool
	CreatedBy  string
	CreatedAt  time.Time
	ArchivedAt time.Time
	// LastSeq is the number of the newest post, replies included.
	LastSeq int64
	// Version goes up with every change in the channel.
	Version int64
	// MembersVersion goes up when somebody comes, goes or changes standing in the channel.
	MembersVersion int64
}

// GroupDeleted reports whether the channel is what is left of a deleted group.
func (c *ChatChannel) GroupDeleted() bool {
	return c.Kind != ChatDirect && c.GroupID == 0 && !c.Ungrouped
}

// ReadOnly reports whether nobody can post in the channel.
func (c *ChatChannel) ReadOnly() bool {
	return !c.ArchivedAt.IsZero() || c.GroupArchived || c.GroupDeleted()
}

// ChatPost is one post.
type ChatPost struct {
	ID        string
	ChannelID string
	// Seq numbers the channel's posts from 1, replies included.
	Seq int64
	// RootID is the first post of the thread that a reply is in, "" for a
	// post in the channel itself. It is also the thread's id.
	RootID string
	Author string
	// InReplyTo is the post of its thread that it answers, "" for none in particular.
	InReplyTo string
	// AuthorName is what the author was called at the time.
	AuthorName string
	Body       string
	// Title is the subject of a message between agents.
	Title string
	Mail  ChatMail
	// Source names the part of tclaude that wrote an automatic notice, "" for
	// a post that the author wrote.
	Source string
	// Asks is the participant that the post asked, "" for none.
	Asks string
	// Choices are the options that it gives whom it asks, Pick is what it picked as
	// an answer; nil for none.
	Choices *ChatChoices
	Pick    *ChatPick
	// Waking is what chose whom the post woke, "" for nothing: the word in Body (agentwire.ChatWaking),
	// or ChatOnly for an answer to InReplyTo that told its author alone.
	Waking string
	// Ended is on a question that was ended without an answer (chat_question_end.go).
	Ended *ChatQuestionEnd
	// FileLinks are the files on this machine that Body names and that its author can read.
	FileLinks []HumanFileLink
	// Copied is on a copy (chat_copies.go), nil for any other post.
	Copied *ChatCopied
	// sent is NewChatPost.sent of a post with a key.
	sent string
	// Version is the channel's version at the post's last change.
	Version   int64
	CreatedAt time.Time
	EditedAt  time.Time
	// DeletedAt marks a deleted post, whose body is gone.
	DeletedAt time.Time
}

// Thread returns the id of the thread that the post is in or could start.
func (p *ChatPost) Thread() string {
	if p.RootID != "" {
		return p.RootID
	}
	return p.ID
}

func newChatID(prefix string) string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("db: crypto/rand failed generating chat id: " + err.Error())
	}
	return prefix + hex.EncodeToString(b[:])
}

// IsChatChannelID reports whether s has the shape of a channel's id.
func IsChatChannelID(s string) bool { return isChatID(s, "ch_") }

func isChatID(s, prefix string) bool {
	rest, ok := strings.CutPrefix(s, prefix)
	if !ok || len(rest) != 12 || strings.ToLower(rest) != rest {
		return false
	}
	_, err := hex.DecodeString(rest)
	return err == nil
}

// IsChatPostID reports whether s has the shape of a post's id.
func IsChatPostID(s string) bool { return isChatID(s, "po_") }

const chatChannelSelect = `SELECT c.id, c.kind, COALESCE(c.group_id, 0), COALESCE(g.name, c.group_name), COALESCE(c.former_group_id, 0),
	g.archived_at IS NOT NULL, CASE c.kind WHEN 'main' THEN COALESCE(g.name, c.group_name) ELSE c.name END,
	c.descr, c.private, c.created_by, c.created_at, c.archived_at, c.last_seq, c.version, c.members_version, c.ungrouped
	FROM chat_channels c LEFT JOIN agent_groups g ON g.id = c.group_id`

func scanChatChannel(s rowScanner) (*ChatChannel, error) {
	var c ChatChannel
	var created, archived dbTimestamp
	if err := s.Scan(&c.ID, &c.Kind, &c.GroupID, &c.GroupName, &c.FormerGroupID, &c.GroupArchived, &c.Name,
		&c.Descr, &c.Private, &c.CreatedBy, &created, &archived, &c.LastSeq, &c.Version, &c.MembersVersion, &c.Ungrouped); err != nil {
		return nil, err
	}
	c.CreatedAt, c.ArchivedAt = created.Time(), archived.Time()
	return &c, nil
}

func getChatChannel(q taskTx, where string, args ...any) (*ChatChannel, error) {
	c, err := scanChatChannel(q.QueryRow(chatChannelSelect+` WHERE `+where, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrChatChannelNotFound
	}
	return c, err
}

// GetChatChannel returns a channel by its id.
func GetChatChannel(id string) (*ChatChannel, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return getChatChannel(d, `c.id = ?`, id)
}

// ChatMainChannel returns the group's main channel and makes it the first
// time. An archived group gets none made.
func ChatMainChannel(groupID int64) (*ChatChannel, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	const main = `c.group_id = ? AND c.kind = 'main'`
	c, err := getChatChannel(d, main, groupID)
	if !errors.Is(err, ErrChatChannelNotFound) {
		return c, err
	}
	if _, err := d.Exec(`INSERT OR IGNORE INTO chat_channels (id, kind, group_id, created_at)
		SELECT ?, 'main', id, ? FROM agent_groups WHERE id = ? AND archived_at IS NULL`,
		newChatID("ch_"), dbTime(time.Now()), groupID); err != nil {
		return nil, err
	}
	chatChanged()
	return getChatChannel(d, main, groupID)
}

// ListChatGroupChannels lists the group's channels, the main one first and
// the others by name.
func ListChatGroupChannels(groupID int64, withArchived bool) ([]*ChatChannel, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, scanChatChannel, chatChannelSelect+` WHERE c.group_id = ? AND (? OR c.archived_at IS NULL)
		ORDER BY c.kind <> 'main', c.name, c.created_at, c.id`, groupID, withArchived)
}

// NormalizeChatChannelName returns the name in the form it is stored:
// lower-case letters, digits, '-' and '_', without a leading '#'.
func NormalizeChatChannelName(name string) (string, error) {
	name = norm.NFC.String(strings.ToLower(strings.TrimPrefix(strings.TrimSpace(name), "#")))
	if name == "" {
		return "", chatInvalid("a channel needs a name")
	}
	if utf8.RuneCountInString(name) > ChatChannelNameMaxRunes {
		return "", chatInvalid("a channel name has at most %d characters", ChatChannelNameMaxRunes)
	}
	for i, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && (i == 0 || !unicode.IsMark(r) && r != '-' && r != '_') {
			return "", chatInvalid("a channel name has letters, digits, '-' and '_', and starts with a letter or a digit: %q does not", name)
		}
	}
	if name == ChatMainName {
		return "", chatInvalid("%q is the name of every group's main channel", ChatMainName)
	}
	return name, nil
}

// NewChatChannel is a channel to make under a group's main channel, or with Ungrouped in no
// group, which is always private.
type NewChatChannel struct {
	GroupID   int64
	Ungrouped bool
	Name      string
	Descr     string
	Private   bool
	CreatedBy string
	// Guest: whoever makes it is not in the group (ChatMember.Guest).
	Guest bool
	// Limit is how many active channels the group may have, this one
	// included and its main channel not; 0 for no limit.
	Limit int
	// OwnLimit is how many active channels CreatedBy may have made, this one included;
	// nil for no limit.
	OwnLimit *int
}

// CreateChatChannel makes a channel. An agent that makes one is in it, and its first
// admin.
func CreateChatChannel(in NewChatChannel) (*ChatChannel, error) {
	name, err := NormalizeChatChannelName(in.Name)
	if err != nil {
		return nil, err
	}
	if len(in.Descr) > ChatDescrMaxBytes {
		return nil, chatInvalid("a channel description has at most %d bytes", ChatDescrMaxBytes)
	}
	if in.CreatedBy == "" {
		return nil, chatInvalid("a channel needs a creator")
	}
	if err := chatHere(in.CreatedBy); err != nil {
		return nil, err
	}
	if in.Ungrouped {
		if in.GroupID != 0 {
			return nil, chatInvalid("a channel is in a group or in none")
		}
		in.Private, in.Guest = true, true
	}
	var out *ChatChannel
	err = withChatTx(func(tx *sql.Tx, now time.Time) error {
		var groupName string
		var archived bool
		var err error
		if !in.Ungrouped {
			err = tx.QueryRow(`SELECT name, archived_at IS NOT NULL FROM agent_groups WHERE id = ?`, in.GroupID).Scan(&groupName, &archived)
		}
		if errors.Is(err, sql.ErrNoRows) {
			return chatInvalid("no such group")
		} else if err != nil {
			return err
		}
		if archived {
			return ErrChatReadOnly
		}
		if err := chatNameFreeTx(tx, in.GroupID, groupName, name, in.Limit); err != nil {
			return err
		}
		if err := chatOwnLimitTx(tx, in.CreatedBy, in.OwnLimit); err != nil {
			return err
		}
		id := newChatID("ch_")
		if _, err := tx.Exec(`INSERT INTO chat_channels (id, kind, group_id, ungrouped, name, descr, private, created_by, created_at)
			VALUES (?, 'topic', NULLIF(?, 0), ?, ?, ?, ?, ?, ?)`, id, in.GroupID, in.Ungrouped, name, in.Descr, in.Private, in.CreatedBy, dbTime(now)); err != nil {
			return err
		}
		if in.Private || in.Guest {
			if _, err := tx.Exec(`INSERT INTO chat_members (channel_id, participant, added_by, added_at, guest) VALUES (?, ?, ?, ?, ?)`,
				id, in.CreatedBy, in.CreatedBy, dbTime(now), in.Guest); err != nil {
				return err
			}
		}
		if in.CreatedBy != ChatOperator {
			if _, err := tx.Exec(`INSERT INTO chat_admins (channel_id, participant, added_by, added_at) VALUES (?, ?, ?, ?)`,
				id, in.CreatedBy, in.CreatedBy, dbTime(now)); err != nil {
				return err
			}
		}
		out, err = getChatChannel(tx, `c.id = ?`, id)
		return err
	})
	return out, err
}

// chatNameFreeTx checks that the group can have one more active channel, with
// this name. Group 0 is the channels in no group, which have no limit together.
func chatNameFreeTx(tx *sql.Tx, groupID int64, groupName, name string, limit int) error {
	// The main channel answers to the group's name.
	if norm.NFC.String(strings.ToLower(groupName)) == name {
		return ErrChatNameTaken
	}
	if groupID == 0 {
		limit = 0
	}
	var active, same int
	if err := tx.QueryRow(`SELECT count(*), COALESCE(sum(name = ?1), 0) FROM chat_channels
		WHERE kind = 'topic' AND archived_at IS NULL AND CASE ?2 WHEN 0 THEN ungrouped = 1 ELSE group_id = ?2 END`, name, groupID).Scan(&active, &same); err != nil {
		return err
	}
	if same > 0 {
		return ErrChatNameTaken
	}
	if limit > 0 && active >= limit {
		return &ChatLimitError{Limit: limit}
	}
	return nil
}

// SetChatChannelArchived archives a channel, or brings it back, which counts
// against limit as a new one does, and against ownLimit (NewChatChannel.OwnLimit). A main
// channel follows its group instead.
func SetChatChannelArchived(id string, archived bool, limit int, ownLimit *int) (*ChatChannel, error) {
	var out *ChatChannel
	err := withChatTx(func(tx *sql.Tx, now time.Time) error {
		c, err := getChatChannel(tx, `c.id = ?`, id)
		if err != nil {
			return err
		}
		if c.Kind != ChatTopic {
			return chatInvalid("a group's main channel is archived with its group")
		}
		if c.GroupArchived || c.GroupDeleted() {
			return ErrChatReadOnly
		}
		if out = c; archived != c.ArchivedAt.IsZero() {
			return nil
		}
		var at any
		if archived {
			at = dbTime(now)
		} else if err := chatNameFreeTx(tx, c.GroupID, c.GroupName, c.Name, limit); err != nil {
			return err
		} else if err := chatOwnLimitTx(tx, c.CreatedBy, ownLimit); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE chat_channels SET archived_at = ?, version = version + 1 WHERE id = ?`, at, id); err != nil {
			return err
		}
		out, err = getChatChannel(tx, `c.id = ?`, id)
		return err
	})
	return out, err
}

// EditChatChannel changes the name, the description or both of a channel made
// under a group's main channel; nil leaves one as it is.
func EditChatChannel(id string, name, descr *string) (*ChatChannel, error) {
	var out *ChatChannel
	err := withChatTx(func(tx *sql.Tx, _ time.Time) error {
		c, err := getChatChannel(tx, `c.id = ?`, id)
		if err != nil {
			return err
		}
		if c.ReadOnly() {
			return ErrChatReadOnly
		}
		newName, newDescr := c.Name, c.Descr
		if name != nil {
			if c.Kind != ChatTopic {
				return chatInvalid("a main channel has its group's name")
			}
			if newName, err = NormalizeChatChannelName(*name); err != nil {
				return err
			}
			if newName != c.Name {
				if err := chatNameFreeTx(tx, c.GroupID, c.GroupName, newName, 0); err != nil {
					return err
				}
			}
		}
		if descr != nil {
			if newDescr = *descr; len(newDescr) > ChatDescrMaxBytes {
				return chatInvalid("a channel description has at most %d bytes", ChatDescrMaxBytes)
			}
		}
		if c.Kind != ChatTopic {
			newName = ""
		}
		if _, err := tx.Exec(`UPDATE chat_channels SET name = ?, descr = ?, version = version + 1 WHERE id = ?`, newName, newDescr, id); err != nil {
			return err
		}
		out, err = getChatChannel(tx, `c.id = ?`, id)
		return err
	})
	return out, err
}

// ListChatUngroupedChannels lists the channels that are in no group, by name.
func ListChatUngroupedChannels(withArchived bool) ([]*ChatChannel, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, scanChatChannel, chatChannelSelect+` WHERE c.ungrouped = 1 AND (? OR c.archived_at IS NULL) ORDER BY c.name, c.created_at, c.id`, withArchived)
}

// ListChatDeletedGroupChannels lists the channels kept of deleted groups.
func ListChatDeletedGroupChannels() ([]*ChatChannel, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, scanChatChannel, chatChannelSelect+` WHERE c.kind <> 'direct' AND c.group_id IS NULL AND c.ungrouped = 0
		ORDER BY c.group_name, c.former_group_id, c.kind <> 'main', c.name, c.id`)
}

// IsChatMember reports whether participant is a stored member of the channel
// (a private or a direct one).
func IsChatMember(channelID, participant string) (bool, error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	var is bool
	err = d.QueryRow(`SELECT EXISTS(SELECT 1 FROM chat_members WHERE channel_id = ? AND participant = ?)`, channelID, participant).Scan(&is)
	return is, err
}

// ChatThread is a thread's summary. A post has one once somebody answered it,
// asked with it, or marked it done.
type ChatThread struct {
	// RootID is the id of the first post, which is the thread's id.
	RootID    string
	ChannelID string
	Replies   int
	// LastSeq is the number of the newest reply, 0 for none, and LastAt when
	// it was written.
	LastSeq int64
	LastAt  time.Time
	Done    bool
	// WaitsFor is the participant that was asked and has not answered.
	WaitsFor string
	// Untold is why whoever it waits for on another machine will not answer (chat_untold.go), ""
	// when they can or are here.
	Untold string
	// UpdatedBy last asked, answered an ask, marked it done or reopened it.
	UpdatedBy string
	UpdatedAt time.Time
	Version   int64
	// ProposedTo is the participant that is to confirm that it is done, as ProposedBy
	// says in ProposedPost (chat_proposals.go).
	ProposedBy, ProposedTo, ProposedPost string
	ProposedAt                           time.Time
	// ListedAt is its place in the lists of threads (chat_thread_list.go).
	ListedAt time.Time
	// Name is what somebody called it, "" for none: then it goes by its first line.
	Name string
	// Start is the newest start of an agent in it, nil for none.
	Start *ChatStart
}

const chatThreadSelect = `SELECT t.root_id, t.channel_id, t.replies, t.last_seq, t.state = 'done', t.waits_for, IIF(t.waits_for = '', '', t.waits_untold),
	t.updated_by, t.updated_at, t.version, t.listed_at, t.proposed_by, t.proposed_to, t.proposed_post, t.proposed_at, t.title,
	(SELECT l.created_at FROM chat_posts l WHERE l.channel_id = t.channel_id AND l.seq = t.last_seq), ` + chatStartNewestSQL + ` FROM chat_threads t`

func scanChatThread(s rowScanner) (ChatThread, error) {
	var t ChatThread
	var updated, last, listed, proposed dbTimestamp
	var start string
	err := s.Scan(&t.RootID, &t.ChannelID, &t.Replies, &t.LastSeq, &t.Done, &t.WaitsFor, &t.Untold, &t.UpdatedBy, &updated, &t.Version, &listed,
		&t.ProposedBy, &t.ProposedTo, &t.ProposedPost, &proposed, &t.Name, &last, &start)
	if err == nil {
		t.Start, err = chatStartNewest(start)
	}
	t.UpdatedAt, t.LastAt, t.ListedAt, t.ProposedAt = updated.Time(), last.Time(), listed.Time(), proposed.Time()
	return t, err
}

// ChatThreadsOf returns the threads that start at the given posts, by id.
func ChatThreadsOf(posts []*ChatPost) (map[string]ChatThread, error) {
	out := map[string]ChatThread{}
	if len(posts) == 0 {
		return out, nil
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	args := make([]any, len(posts))
	for i, p := range posts {
		args[i] = p.ID
	}
	list, err := queryRows(d, scanChatThread, chatThreadSelect+` WHERE t.root_id IN (?`+strings.Repeat(`, ?`, len(args)-1)+`)`, args...)
	for _, t := range list {
		out[t.RootID] = t
	}
	return out, err
}

// ListChatWaiting lists the threads that wait for somebody, the longest
// waiting first: for one participant, or "" for anybody.
func ListChatWaiting(participant string) ([]ChatThread, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, scanChatThread, chatThreadSelect+` WHERE t.waits_for <> '' AND t.state = 'open' AND (? = '' OR t.waits_for = ?)
		ORDER BY t.updated_at, t.root_id`, participant, participant)
}

// chatThreadChange is what a post or a command does to a thread's state.
type chatThreadChange struct {
	done     bool
	waitsFor string
}

// setChatThreadTx sets the state, and takes back that it was proposed as done.
func setChatThreadTx(tx *sql.Tx, rootID, channelID, by string, to chatThreadChange, version int64, now time.Time) error {
	state := "open"
	if to.done {
		state = "done"
	}
	if err := chatOwnThreadStateTx(tx, channelID, rootID, by, to.done, now); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT INTO chat_threads (root_id, channel_id, state, waits_for, updated_by, updated_at, version)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(root_id) DO UPDATE SET state = excluded.state, waits_for = excluded.waits_for, waits_untold = '',
			updated_by = excluded.updated_by, updated_at = excluded.updated_at, version = excluded.version, `+chatNoProposal,
		rootID, channelID, state, to.waitsFor, by, dbTime(now), version)
	if err == nil {
		err = listChatThreadTx(tx, rootID)
	}
	if err != nil {
		return err
	}
	return chatChoicesChangedTx(tx, rootID, version)
}

// SetChatThreadDone marks the thread that a post is in as done, or opens it
// again. Either way it waits for nobody afterwards.
func SetChatThreadDone(postID, by string, done bool) (ChatThread, error) {
	return setChatThreadDone(postID, by, done, false, 0)
}

func setChatThreadDone(postID, by string, done, confirm bool, seen int64) (ChatThread, error) {
	var out ChatThread
	err := withChatTx(func(tx *sql.Tx, now time.Time) error {
		p, c, err := chatPostToChangeTx(tx, postID)
		if err != nil {
			return err
		}
		if err := chatMayChange(by, c); err != nil {
			return err
		}
		root := p.Thread()
		read := func() error {
			out, err = scanChatThread(tx.QueryRow(chatThreadSelect+` WHERE t.root_id = ?`, root))
			return err
		}
		if err := read(); err == nil && out.Done == done && out.ProposedTo == "" || errors.Is(err, sql.ErrNoRows) && !done {
			out.RootID, out.ChannelID = root, c.ID
			if done {
				return chatOwnThreadStateTx(tx, c.ID, root, by, true, now)
			}
			return nil
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if confirm && out.ProposedTo == "" {
			return ErrChatNotProposed
		}
		if confirm && seen > 0 {
			if err := chatProposalSeenTx(tx, out, seen); err != nil {
				return err
			}
		}
		version, err := chatChangedTx(tx, c)
		if err != nil {
			return err
		}
		if err := setChatThreadTx(tx, root, c.ID, by, chatThreadChange{done: done}, version, now); err != nil {
			return err
		}
		return read()
	})
	if err == nil && done && by == ChatOperator {
		chatReadChanges.Add(1)
		chatChanged()
	}
	return out, err
}

// chatPostToChangeTx reads a post and its channel, which must not be
// read-only.
func chatPostToChangeTx(tx *sql.Tx, postID string) (*ChatPost, *ChatChannel, error) {
	p, err := getChatPost(tx, postID)
	if err != nil {
		return nil, nil, err
	}
	c, err := getChatChannel(tx, `c.id = ?`, p.ChannelID)
	if err == nil && c.ReadOnly() {
		err = ErrChatReadOnly
	}
	return p, c, err
}

// chatChangedTx raises the channel's version and returns the new one.
func chatChangedTx(tx *sql.Tx, c *ChatChannel) (int64, error) {
	_, err := tx.Exec(`UPDATE chat_channels SET version = version + 1 WHERE id = ?`, c.ID)
	return c.Version + 1, err
}

// EditChatPost changes a post's text and whom it names; names says what those
// are called now, and links which channels it names.
func EditChatPost(id, body string, mentions []string, names map[string]string, links ...ChatLink) (*ChatPost, error) {
	return EditChatPostAndMail(id, 0, body, mentions, names, links...)
}

// EditChatPostAndMail changes the message that the post is as well, 0 for none. If that can't
// be changed any more, neither is.
func EditChatPostAndMail(id string, messageID int64, body string, mentions []string, names map[string]string, links ...ChatLink) (*ChatPost, error) {
	var out *ChatPost
	err := withChatTx(func(tx *sql.Tx, now time.Time) error {
		p, c, err := chatPostToChangeTx(tx, id)
		if err != nil {
			return err
		}
		if err := chatMayName(c, append([]string{p.Author}, mentions...)...); err != nil {
			return err
		}
		if !p.DeletedAt.IsZero() {
			return chatInvalid("the post is deleted")
		}
		if p.Copied != nil {
			return chatInvalid("a copy stays as it was made")
		}
		var files bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM chat_post_files WHERE post_id = ?)`, id).Scan(&files); err != nil {
			return err
		}
		if p.Pick != nil {
			// What was picked stays; another pick is another answer.
			p.Pick.Words = p.Pick.WordsOf(body)
			body = p.Pick.Text()
		}
		start, err := chatStartOfTx(tx, id)
		if err != nil {
			return err
		}
		if err := CheckChatBody(body, files || start != nil); err != nil {
			return err
		}
		if messageID != 0 {
			if err := replaceMailTx(tx, messageID, body); err != nil {
				return err
			}
		}
		if out = p; p.Body == body {
			return nil
		}
		version, err := chatChangedTx(tx, c)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE chat_posts SET body = ?, file_links = '', edited_at = ?, version = ? WHERE id = ?`, body, dbTime(now), version, id); err != nil {
			return err
		}
		if err := chatRepliedChangedTx(tx, p, version); err != nil {
			return err
		}
		if messageID != 0 && p.Mail.Cut {
			// The new text is whole in the post.
			if _, err := tx.Exec(`UPDATE chat_posts SET mail = json_remove(mail, '$.cut') WHERE id = ?`, id); err != nil {
				return err
			}
		}
		if p.Asks != "" {
			// Named by the asking, not by the text.
			mentions = append([]string{p.Asks}, mentions...)
		}
		if start != nil {
			mentions = append([]string{start.Agent}, mentions...)
		}
		var confirms string
		if err := tx.QueryRow(`SELECT proposed_to FROM chat_threads WHERE root_id = ? AND proposed_post = ?`, p.Thread(), p.ID).Scan(&confirms); err == nil {
			mentions = append([]string{confirms}, mentions...)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		before, err := queryRows(tx, func(s rowScanner) (who string, err error) { return who, s.Scan(&who) },
			`SELECT participant FROM chat_mentions WHERE post_id = ?`, id)
		if err != nil {
			return err
		}
		for _, who := range mentions {
			if slices.Contains(before, who) {
				continue
			}
			if err := chatFollowAgainTx(tx, c.ID, p.Thread(), who); err != nil {
				return err
			}
		}
		if err := setChatMentionsTx(tx, p, mentions, names); err != nil {
			return err
		}
		if err := setChatLinksTx(tx, p.ID, links); err != nil {
			return err
		}
		out, err = getChatPost(tx, id)
		return err
	})
	return out, err
}

// DeleteChatPost empties a post and leaves it as a marker, so that numbers and
// threads stay as they are. If it asked whom its thread waits for, the thread
// waits no more.
func DeleteChatPost(id, by string) (*ChatPost, error) {
	var out *ChatPost
	err := withChatTx(func(tx *sql.Tx, now time.Time) (err error) {
		out, err = deleteChatPostTx(tx, now, id, by)
		return err
	})
	return out, err
}

func deleteChatPostTx(tx *sql.Tx, now time.Time, id, by string) (*ChatPost, error) {
	p, c, err := chatPostToChangeTx(tx, id)
	if err != nil {
		return nil, err
	}
	if err := chatMayChange(by, c); err != nil {
		return nil, err
	}
	if !p.DeletedAt.IsZero() {
		return p, nil
	}
	version, err := chatChangedTx(tx, c)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`UPDATE chat_posts SET body = '', waking = '', file_links = '', title = '', choices = '', pick = '', ended = '', deleted_at = ?, version = ? WHERE id = ?`, dbTime(now), version, id); err != nil {
		return nil, err
	}
	if err := chatRepliedChangedTx(tx, p, version); err != nil {
		return nil, err
	}
	if err := forgetChatWakesTx(tx, id); err != nil {
		return nil, err
	}
	if err := setChatMentionsTx(tx, p, nil, nil); err != nil {
		return nil, err
	}
	if err := setChatLinksTx(tx, p.ID, nil); err != nil {
		return nil, err
	}
	for _, table := range []string{"chat_post_files", "chat_reactions", "chat_starts"} {
		if _, err := tx.Exec(`DELETE FROM `+table+` WHERE post_id = ?`, id); err != nil {
			return nil, err
		}
	}
	if p.Asks != "" || p.RootID != "" {
		if err := chatChoicesChangedTx(tx, p.Thread(), version); err != nil {
			return nil, err
		}
	}
	if p.Asks != "" && !p.IsEnded() { // an ended one is not what the thread waits for
		// The thread waits because of its newest question.
		if err := chatQuestionGoneTx(tx, p, by, version, now); err != nil {
			return nil, err
		}
	}
	if _, err := tx.Exec(`UPDATE chat_threads SET `+chatNoProposal+`, version = ? WHERE root_id = ? AND proposed_post = ?`, version, p.Thread(), p.ID); err != nil {
		return nil, err
	}
	if p.RootID == "" {
		// Its name may say what the post did.
		if _, err := tx.Exec(`UPDATE chat_threads SET title = '', version = ? WHERE root_id = ? AND title <> ''`, version, id); err != nil {
			return nil, err
		}
	}
	if err := listChatThreadTx(tx, p.Thread()); err != nil {
		return nil, err
	}
	if p.Copied != nil {
		// Its original is not folded any more.
		if err := touchChatOriginalsTx(tx, p.Copied.Copy); err != nil {
			return nil, err
		}
	}
	return getChatPost(tx, id)
}

func setChatMentionsTx(tx *sql.Tx, p *ChatPost, mentions []string, names map[string]string) error {
	before, err := chatMentionsOf(tx, []*ChatPost{p})
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM chat_mentions WHERE post_id = ?`, p.ID); err != nil {
		return err
	}
	for _, who := range mentions {
		if who == p.Author {
			continue
		}
		name := names[who]
		if i := slices.IndexFunc(before[p.ID], func(m ChatMention) bool { return m.Participant == who }); name == "" && i >= 0 {
			name = before[p.ID][i].Name
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO chat_mentions (participant, channel_id, seq, post_id, name) VALUES (?, ?, ?, ?, ?)`,
			who, p.ChannelID, p.Seq, p.ID, name); err != nil {
			return err
		}
	}
	return nil
}

// ChatMention is somebody that a post names.
type ChatMention struct {
	Participant string
	// Name is what they were called when the post was written, "" if that is
	// not known.
	Name string
}

// ChatMentionsOf returns whom each of the posts names, by post id.
func ChatMentionsOf(posts []*ChatPost) (map[string][]ChatMention, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return chatMentionsOf(d, posts)
}

func chatMentionsOf(q rowQuerier, posts []*ChatPost) (map[string][]ChatMention, error) {
	out := map[string][]ChatMention{}
	if len(posts) == 0 {
		return out, nil
	}
	args := make([]any, len(posts))
	for i, p := range posts {
		args[i] = p.ID
	}
	type row struct {
		post string
		ChatMention
	}
	list, err := queryRows(q, func(s rowScanner) (m row, err error) {
		err = s.Scan(&m.post, &m.Participant, &m.Name)
		return m, err
	}, `SELECT post_id, participant, name FROM chat_mentions WHERE post_id IN (?`+strings.Repeat(`, ?`, len(args)-1)+`) ORDER BY participant`, args...)
	for _, m := range list {
		out[m.post] = append(out[m.post], m.ChatMention)
	}
	return out, err
}

// chatGroupDeletedTx keeps a deleted group's channels to be read, under the
// name that the group had. Channels without a post are removed.
func chatGroupDeletedTx(tx *sql.Tx, groupID int64, name string) error {
	if _, err := tx.Exec(`DELETE FROM chat_channels WHERE group_id = ? AND last_seq = 0`, groupID); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE chat_channels SET group_name = ?, former_group_id = group_id, archived_at = COALESCE(archived_at, ?), version = version + 1
		WHERE group_id = ?`, name, dbTime(time.Now()), groupID)
	return err
}

const chatPostSelect = `SELECT p.id, p.channel_id, p.seq, COALESCE(p.root_id, ''), p.author, p.author_name, p.body, p.title, p.mail, p.source, p.asks, p.choices, p.pick, p.ended, p.waking, p.in_reply_to, p.file_links, p.sent,
	p.version, p.created_at, p.edited_at, p.deleted_at, COALESCE(` + chatCopiedSQL + `, '') FROM chat_posts p`

func scanChatPost(s rowScanner) (*ChatPost, error) {
	var p ChatPost
	var mail, choices, pick, ended, fileLinks, copied string
	var created, edited, deleted dbTimestamp
	if err := s.Scan(&p.ID, &p.ChannelID, &p.Seq, &p.RootID, &p.Author, &p.AuthorName, &p.Body, &p.Title, &mail, &p.Source, &p.Asks, &choices, &pick, &ended, &p.Waking, &p.InReplyTo, &fileLinks, &p.sent,
		&p.Version, &created, &edited, &deleted, &copied); err != nil {
		return nil, err
	}
	if copied != "" {
		if err := json.Unmarshal([]byte(copied), &p.Copied); err != nil {
			return nil, err
		}
	}
	p.CreatedAt, p.EditedAt, p.DeletedAt = created.Time(), edited.Time(), deleted.Time()
	if mail != "" {
		if err := json.Unmarshal([]byte(mail), &p.Mail); err != nil {
			return nil, err
		}
	}
	if choices != "" {
		if err := json.Unmarshal([]byte(choices), &p.Choices); err != nil {
			return nil, err
		}
	}
	if pick != "" {
		if err := json.Unmarshal([]byte(pick), &p.Pick); err != nil {
			return nil, err
		}
		p.Pick.Words = p.Pick.WordsOf(p.Body)
	}
	if ended != "" {
		if err := json.Unmarshal([]byte(ended), &p.Ended); err != nil {
			return nil, err
		}
	}
	if fileLinks != "" {
		if err := json.Unmarshal([]byte(fileLinks), &p.FileLinks); err != nil {
			return nil, err
		}
	}
	return &p, nil
}

func getChatPost(q taskTx, id string) (*ChatPost, error) {
	return chatPostOrNone(scanChatPost(q.QueryRow(chatPostSelect+` WHERE p.id = ?`, id)))
}

func chatPostByKey(q taskTx, channelID, author, key string) (*ChatPost, error) {
	return chatPostOrNone(scanChatPost(q.QueryRow(chatPostSelect+` WHERE p.channel_id = ? AND p.author = ? AND p.client_key = ?`,
		channelID, author, key)))
}

func chatPostOrNone(p *ChatPost, err error) (*ChatPost, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrChatPostNotFound
	}
	return p, err
}

// ChatKeyUsed reports whether the author already posted with this key in the
// channel. AddChatPost then gives that post back.
func ChatKeyUsed(channelID, author, key string) (bool, error) {
	if key == "" {
		return false, nil
	}
	d, err := Open()
	if err != nil {
		return false, err
	}
	_, err = chatPostByKey(d, channelID, author, key)
	if errors.Is(err, ErrChatPostNotFound) {
		return false, nil
	}
	return err == nil, err
}

// GetChatPost returns a post by its id.
func GetChatPost(id string) (*ChatPost, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return getChatPost(d, id)
}

// NewChatPost is a post to add.
type NewChatPost struct {
	ChannelID string
	// Crossed, if given, is filled with what the author has not read there, and may hold the post.
	Crossed *ChatCrossed
	// ReplyTo is any post of the thread to answer in, "" for a post in the
	// channel itself.
	ReplyTo string
	// InReplyTo is the post in that thread that it answers, "" for none in particular.
	InReplyTo  string
	Author     string
	AuthorName string
	Body       string
	// Source marks an automatic notice (ChatPost.Source). It is never taken
	// from a sender's request.
	Source string
	// Key is the sender's own key for this post: a second send with it gives
	// the first post back. "" for none.
	Key string
	// Mentions are the participants that the post names.
	Mentions []string
	// Names says what those it names and asks are called now, by participant.
	Names map[string]string
	// Links are the channels that it names.
	Links []ChatLink
	// WaitsFor asks a participant: the thread then waits for them until they
	// post in it.
	WaitsFor string
	// AskedAs is WaitsFor as the sender wrote it. With a Key it tells a retry,
	// which needs no WaitsFor, from another question.
	AskedAs string
	// Choices are the options that it gives whom it asks.
	Choices *ChatChoices
	// Pick makes it a pick for the thread's question, from ChatPickFor, and Body is
	// then Pick.Text. A retry has only the Options and the Words.
	Pick *ChatPick
	// Ends is a question that the reply ends, and EndWhy why. EndExplains: the author will explain
	// what to do instead.
	Ends, EndWhy string
	EndExplains  bool
	// Done marks the thread done with this reply, and Reopen opens it again.
	Done, Reopen bool
	// Propose proposes the thread as done, for ProposeTo to confirm. A retry needs no
	// ProposeTo.
	Propose   bool
	ProposeTo string
	// ReadTo is how far the operator, who writes in a channel, was shown it; nil for all.
	ReadTo *int64
	// Confirm closes the thread with Done only while it is proposed.
	Confirm bool
	// Seen goes with Confirm, as in ConfirmChatThread. 0 is for whatever is there.
	Seen int64
	// Files are stored already. The caller removes them if no post is created.
	Files []ChatFile
	// Wakes are the agents that the post wakes, and Notices those on linked machines whom it is for.
	Wakes   []ChatWake
	Notices []ChatNotice
	// Waking is ChatPost.Waking.
	Waking string
	// Title and Mail are for a message between agents.
	Title string
	Mail  ChatMail
	// Start says for which new agent the post is a task: only its Agent and Name count. Such
	// a post can do without a text.
	Start *ChatStart
	// HasFiles: the sender sent files. A retry has it without Files, and is not
	// told from one with other files.
	HasFiles bool
	// copied makes it a copy, and copyOf is what a retry of one repeats (CopyChatPosts).
	copied *ChatCopied
	copyOf string
}

// sent is a hash of what the sender sent, in the thread that starts at root.
func (in *NewChatPost) sent(root string) string {
	if in.Key == "" {
		return ""
	}
	body := in.Body
	if in.Pick != nil {
		body = in.Pick.Words
	}
	if in.copyOf != "" {
		body = "" // the request says it all (sentCopy)
	}
	what := fmt.Appendf(nil, "%q %q %q %t", body, root, in.AskedAs, in.Done)
	if in.HasFiles {
		what = fmt.Append(what, " files")
	}
	if in.InReplyTo != "" {
		what = fmt.Append(what, " in reply to ", in.InReplyTo)
	}
	if in.Propose {
		what = fmt.Append(what, " propose")
	}
	if in.Reopen {
		what = fmt.Append(what, " reopen")
	}
	if in.Choices != nil {
		what = fmt.Append(what, " choices ", in.Choices.stored())
	}
	if in.Pick != nil {
		what = fmt.Append(what, " pick ", chatPickNumbers(in.Pick.Options))
	}
	if in.Ends != "" {
		what = fmt.Append(what, " ends ", in.Ends)
		if in.EndExplains {
			what = fmt.Append(what, " explains")
		}
	}
	if in.copyOf != "" {
		what = fmt.Append(what, " copy ", in.copyOf)
	}
	sum := sha256.Sum256(what)
	return hex.EncodeToString(sum[:])
}

// answers reports whether the post can be the answer that a thread waits for: no notice is, and
// not that an agent was started in it without a word.
func (in *NewChatPost) answers() bool {
	return in.Source == "" && (in.Start == nil || strings.TrimSpace(in.Body) != "")
}

func (in *NewChatPost) check() error {
	switch {
	case in.Author == "":
		return chatInvalid("a post needs an author")
	case len(in.Key) > chatClientKeyMaxBytes:
		return chatInvalid("a key has at most %d bytes", chatClientKeyMaxBytes)
	case in.WaitsFor != "" && in.WaitsFor == in.Author:
		return chatInvalid("a post cannot ask its own author")
	case in.Done && in.WaitsFor != "":
		return chatInvalid("a thread that is done waits for nobody")
	case (in.Done || in.Reopen || in.Propose) && in.ReplyTo == "":
		return chatInvalid("only a reply can mark its thread done")
	case in.Propose && (in.Done || in.Reopen || in.WaitsFor != "" || in.ProposeTo == in.Author), in.Done && in.Reopen:
		return chatInvalid("a thread is marked done, reopened or proposed as done to somebody else, one of them")
	case in.Choices != nil && in.WaitsFor == "" && in.AskedAs == "":
		return chatInvalid("options are for whom the post asks, and it asks nobody")
	case in.Pick != nil && in.ReplyTo == "":
		return chatInvalid("an option is picked in the thread of its question")
	case in.Ends != "" && in.ReplyTo == "":
		return chatInvalid("a question is ended in its thread")
	}
	if err := checkChatEndWhy(in.EndWhy); err != nil {
		return err
	}
	for _, w := range in.Wakes {
		if err := chatHere(w.AgentID); err != nil {
			return err
		}
	}
	if in.Start != nil {
		if err := chatHere(in.Start.Agent); err != nil {
			return err
		}
	}
	if in.Choices != nil {
		if err := in.Choices.tidy(); err != nil {
			return err
		}
	}
	return CheckChatBody(in.Body, in.HasFiles || in.Pick != nil || in.Start != nil)
}

// CheckChatBody refuses what cannot be the text of a post. Only one with files
// can do without any.
func CheckChatBody(body string, files bool) error {
	switch {
	case strings.TrimSpace(body) == "" && !files:
		return chatInvalid("the post is empty")
	case len(body) > ChatPostMaxBytes:
		return chatInvalid("the post is %d bytes; the most is %d", len(body), ChatPostMaxBytes)
	case !utf8.ValidString(body) || strings.ContainsRune(body, 0):
		return chatInvalid("the post is not text")
	}
	return nil
}

// AddChatPost adds a post and gives it the channel's next number. A key that
// this author already used in the channel returns that post, created false.
func AddChatPost(in NewChatPost) (post *ChatPost, created bool, err error) {
	if err := in.check(); err != nil {
		return nil, false, err
	}
	err = withChatTx(func(tx *sql.Tx, now time.Time) (err error) {
		post, created, err = addChatPostTx(tx, now, in)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return post, created, nil
}

// addChatPostTx is AddChatPost for a post that is checked.
func addChatPostTx(tx *sql.Tx, now time.Time, in NewChatPost) (post *ChatPost, created bool, err error) {
	root := ""
	if in.ReplyTo != "" {
		to, err := getChatPost(tx, in.ReplyTo)
		if err != nil {
			return post, created, err
		}
		if to.ChannelID != in.ChannelID {
			return post, created, ErrChatPostNotFound
		}
		root = to.Thread()
	}
	// First: a retry is answered even if the channel is archived by now.
	if in.Key != "" {
		old, err := chatPostByKey(tx, in.ChannelID, in.Author, in.Key)
		if err == nil {
			changed := !old.EditedAt.IsZero() || !old.DeletedAt.IsZero()
			if old.sent != "" && old.sent != in.sent(root) {
				return post, created, ErrChatKeyConflict
			}
			// Posts from before the hash was kept.
			if old.sent == "" && (old.RootID != root || old.Body != in.Body && !changed) {
				return post, created, ErrChatKeyConflict
			}
			post = old
			return post, created, nil
		} else if !errors.Is(err, ErrChatPostNotFound) {
			return post, created, err
		}
	}
	c, err := getChatChannel(tx, `c.id = ?`, in.ChannelID)
	if err != nil {
		return post, created, err
	}
	if c.ReadOnly() {
		return post, created, ErrChatReadOnly
	}
	if err := chatReplyToTx(tx, c.ID, root, in.InReplyTo); err != nil {
		return post, created, err
	}
	if err := in.Crossed.lookTx(tx, in.Author, c, root); err != nil {
		return post, created, err
	}
	if err := chatMayName(c, append([]string{in.Author, in.WaitsFor, in.ProposeTo}, in.Mentions...)...); err != nil {
		return post, created, err
	}
	for _, n := range in.Notices {
		if err := chatMayName(c, n.Participant); err != nil {
			return post, created, err
		}
	}
	var done, proposed bool
	if in.Propose || in.Confirm || in.Reopen {
		if err := tx.QueryRow(`SELECT state = 'done', proposed_to <> '' FROM chat_threads WHERE root_id = ?`, root).Scan(&done, &proposed); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return post, created, err
		}
	}
	if in.Propose && done {
		return post, created, chatInvalid("the thread is done already")
	}
	if in.Confirm && !proposed {
		return post, created, ErrChatNotProposed
	}
	if in.Confirm && in.Seen > 0 {
		t, err := scanChatThread(tx.QueryRow(chatThreadSelect+` WHERE t.root_id = ?`, root))
		if err == nil {
			err = chatProposalSeenTx(tx, t, in.Seen)
		}
		if err != nil {
			return post, created, err
		}
	}
	if in.Pick != nil {
		// Again: somebody may have asked or picked since it was made.
		pick, err := chatPickFor(tx, root, in.Author, in.Pick.Question, in.Pick.Options, in.Pick.Words)
		if err != nil {
			return post, created, err
		}
		if in.Pick.Question == "" || pick.Text() != in.Body {
			return post, created, ErrChatPickMeanwhile
		}
	}
	if _, err := tx.Exec(`UPDATE chat_channels SET last_seq = last_seq + 1, version = version + 1 WHERE id = ?`, c.ID); err != nil {
		return post, created, err
	}
	id := newChatID("po_")
	if _, err := tx.Exec(`INSERT INTO chat_posts (id, channel_id, seq, root_id, author, author_name, body, title, mail, source, asks, choices, pick, waking, in_reply_to, sent, client_key, version, created_at)
		VALUES (?, ?, ?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?, ?)`, id, c.ID, c.LastSeq+1, root, in.Author, in.AuthorName,
		in.Body, in.Title, in.Mail.stored(), in.Source, in.WaitsFor, in.Choices.stored(), in.Pick.stored(), in.Waking, in.InReplyTo, in.sent(root), in.Key, c.Version+1, dbTime(now)); err != nil {
		return post, created, err
	}
	if in.copied != nil {
		if err := addChatCopiedTx(tx, id, in.copied); err != nil {
			return post, created, err
		}
	}
	if root != "" {
		if _, err := tx.Exec(`INSERT INTO chat_threads (root_id, channel_id, replies, last_seq, updated_by, updated_at, version)
			VALUES (?, ?, 1, ?, ?, ?, ?)
			ON CONFLICT(root_id) DO UPDATE SET replies = replies + 1, last_seq = excluded.last_seq, version = excluded.version`,
			root, c.ID, c.LastSeq+1, in.Author, dbTime(now), c.Version+1); err != nil {
			return post, created, err
		}
		if err := listChatThreadTx(tx, root); err != nil {
			return post, created, err
		}
	}
	if in.Pick != nil {
		if err := chatChoicesChangedTx(tx, root, c.Version+1); err != nil {
			return post, created, err
		}
	} else if root != "" && in.answers() {
		if err := chatWordsTx(tx, root, in.Author, c.Version+1); err != nil {
			return post, created, err
		}
	}
	created = true
	if post, err = getChatPost(tx, id); err != nil {
		return post, created, err
	}
	if err := addChatFilesTx(tx, id, in.Files); err != nil {
		return post, created, err
	}
	if in.Start != nil {
		if err := addChatStartTx(tx, post, in.Start, now); err != nil {
			return post, created, err
		}
	}
	if in.Author == ChatOperator && in.Source == "" {
		// Whoever writes has read what is above, as far as it was shown.
		read := c.LastSeq + 1
		if in.ReadTo != nil && root == "" {
			read = min(read, max(0, *in.ReadTo))
		}
		// But a copy can go into a channel that they were not shown.
		if in.copied == nil {
			if _, err := setChatReadTx(tx, in.Author, ChatReading{ChannelID: c.ID, Thread: root, Seq: read}, now); err != nil {
				return post, created, err
			}
		}
		if c.Kind != ChatDirect {
			if err := chatOwnThreadTx(tx, c.ID, post.Thread(), c.LastSeq+1, now); err != nil {
				return post, created, err
			}
		}
	}
	named := in.Mentions
	if in.WaitsFor != "" {
		named = append([]string{in.WaitsFor}, named...)
	}
	if in.ProposeTo != "" {
		named = append([]string{in.ProposeTo}, named...)
	}
	if err := setChatMentionsTx(tx, post, named, in.Names); err != nil {
		return post, created, err
	}
	if err := setChatLinksTx(tx, id, in.Links); err != nil {
		return post, created, err
	}
	if err := chatFollowAgainTx(tx, c.ID, post.Thread(), append([]string{in.Author}, named...)...); err != nil {
		return post, created, err
	}
	if err := addChatWakesTx(tx, post, c.GroupID, in.Wakes, now); err != nil {
		return post, created, err
	}
	if err := addChatNoticesTx(tx, post, c.GroupID, in.Notices, now); err != nil {
		return post, created, err
	}
	if in.Ends != "" {
		if err := endChatQuestionTx(tx, in.Ends, in.Author, in.EndWhy, in.EndExplains, c.Version+1, now); err != nil {
			return post, created, err
		}
		// It answers that question alone: another one of the thread goes on waiting, and so
		// does a proposal that it is done.
		_, err := tx.Exec(`UPDATE chat_posts SET ended = ? WHERE id = ?`, (&ChatQuestionEnd{Ends: true, Explains: in.EndExplains}).stored(), id)
		return post, created, err
	}
	if in.Propose {
		return post, created, proposeChatThreadTx(tx, post, in.ProposeTo, c.Version+1, now)
	}
	// What is open already stays so, and a question in it too.
	if in.WaitsFor != "" || in.Done || in.Reopen && (done || proposed) {
		return post, created, setChatThreadTx(tx, post.Thread(), c.ID, in.Author, chatThreadChange{done: in.Done, waitsFor: in.WaitsFor}, c.Version+1, now)
	}
	if in.answers() {
		// An answer from whom it waits for.
		_, err = tx.Exec(`UPDATE chat_threads SET waits_for = '', waits_untold = '', updated_by = ?, updated_at = ?
			WHERE root_id = ? AND waits_for = ?`,
			in.Author, dbTime(now), root, in.Author)
		if err == nil {
			_, err = tx.Exec(`UPDATE chat_threads SET `+chatNoProposal+` WHERE root_id = ? AND proposed_to = ?`, root, in.Author)
		}
	}
	return post, created, err
}

// ChatPostPage selects a page of posts.
type ChatPostPage struct {
	// The page is the newest posts, or with Forward the oldest, of those after
	// After and before Before, where 0 is no limit. Neither number is itself in
	// the page.
	Forward bool
	After   int64
	Before  int64
	Limit   int
	Notices ChatNotices
}

// ChatNotices says what a page does with automatic notices.
type ChatNotices string

const (
	ChatNoticesShown ChatNotices = ""
	ChatNoticesHide  ChatNotices = "hide"
	ChatNoticesOnly  ChatNotices = "only"
)

func (p ChatPostPage) list(d *sql.DB, where string, arg string) ([]*ChatPost, error) {
	if p.Limit <= 0 {
		return nil, chatInvalid("a page needs a limit")
	}
	args := []any{arg}
	switch p.Notices {
	case ChatNoticesShown:
	case ChatNoticesHide:
		where += ` AND ` + chatNoNotice
	case ChatNoticesOnly:
		where += ` AND NOT ` + chatNoNotice
	default:
		return nil, chatInvalid("notices is hide or only, not %q", p.Notices)
	}
	order := `DESC`
	if p.Forward {
		order = `ASC`
	}
	if p.Forward || p.After > 0 {
		where, args = where+` AND p.seq > ?`, append(args, p.After)
	}
	if p.Before > 0 {
		where, args = where+` AND p.seq < ?`, append(args, p.Before)
	}
	return queryRows(d, scanChatPost, `SELECT * FROM (`+chatPostSelect+` WHERE `+where+` ORDER BY p.seq `+order+` LIMIT ?)
		ORDER BY seq`, append(args, p.Limit)...)
}

// ListChatPosts lists the posts in the channel itself, without replies, the
// oldest of the page first.
func ListChatPosts(channelID string, page ChatPostPage) ([]*ChatPost, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return page.list(d, `p.channel_id = ? AND p.root_id IS NULL`, channelID)
}

// ListChatReplies lists a thread's replies, without its first post.
func ListChatReplies(rootID string, page ChatPostPage) ([]*ChatPost, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return page.list(d, `p.root_id = ?`, rootID)
}

// CountChatReplies counts a thread's answers after and before those numbers, without deleted
// ones and those of the participant.
func CountChatReplies(rootID, without string, after, before int64) (n int, err error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	err = d.QueryRow(`SELECT COUNT(*) FROM chat_posts WHERE root_id = ? AND seq > ? AND seq < ? AND deleted_at IS NULL AND +author <> ?`, rootID, after, before, without).Scan(&n)
	return n, err
}

// ChatSeqBefore returns the number of the channel's last post before the time, 0 for none.
func ChatSeqBefore(channelID string, at time.Time) (int64, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	var seq int64
	err = d.QueryRow(`SELECT `+chatSeqBefore(`?1`, `?2`), channelID, dbTime(at)).Scan(&seq)
	return seq, err
}

// ChatSeqRange returns the first and last number of the channel's own posts, or with
// rootID of that thread's answers; 0 when there are none.
func ChatSeqRange(channelID, rootID string) (first, last int64, err error) {
	d, err := Open()
	if err != nil {
		return 0, 0, err
	}
	where, arg := `channel_id = ?1 AND root_id IS NULL`, channelID
	if rootID != "" {
		where, arg = `root_id = ?1`, rootID
	}
	// Each alone goes to one end of the index.
	err = d.QueryRow(`SELECT COALESCE((SELECT MIN(seq) FROM chat_posts WHERE `+where+`), 0), COALESCE((SELECT MAX(seq) FROM chat_posts WHERE `+where+`), 0)`, arg).Scan(&first, &last)
	return first, last, err
}

// ListChatChanges lists what changed after a version, up to the one that c was
// read at, the oldest change first:
// in a channel its own posts, also when only their thread changed, or with
// rootID the replies of that thread. next is the version to go on from, and
// more says that there is another page. A page has more than limit posts when its last
// change touched several.
//
// With answers a channel's post has changed too when an answer to it was edited or deleted,
// which can make it fit a filter or not.
func ListChatChanges(c *ChatChannel, rootID string, after int64, limit int, answers bool) (posts []*ChatPost, next int64, more bool, err error) {
	if limit <= 0 {
		return nil, 0, false, chatInvalid("a page needs a limit")
	}
	d, err := Open()
	if err != nil {
		return nil, 0, false, err
	}
	// A change can touch several posts, as a pick does its question, and they all get
	// its version. A page ends between versions, or the rest would be passed over.
	changed := `SELECT id, version FROM chat_posts WHERE channel_id = ? AND version > ? AND version <= ? AND root_id IS NULL
		UNION ALL SELECT root_id, version FROM chat_threads WHERE channel_id = ? AND version > ? AND version <= ?`
	args := []any{c.ID, after, c.Version, c.ID, after, c.Version}
	if answers {
		changed += ` UNION ALL SELECT root_id, version FROM chat_posts WHERE channel_id = ? AND version > ? AND version <= ? AND root_id IS NOT NULL`
		args = append(args, c.ID, after, c.Version)
	}
	if rootID != "" {
		changed = `SELECT id, version FROM chat_posts WHERE root_id = ? AND version > ? AND version <= ?`
		args = []any{rootID, after, c.Version}
	}
	type change struct {
		id           string
		version, all int64
	}
	list, err := queryRows(d, func(s rowScanner) (x change, err error) {
		err = s.Scan(&x.id, &x.version, &x.all)
		return x, err
	}, `SELECT id, v, n FROM (SELECT id, v, RANK() OVER (ORDER BY v) AS place, COUNT(*) OVER () AS n
		FROM (SELECT id, MAX(version) AS v FROM (`+changed+`) GROUP BY id)) WHERE place <= ? ORDER BY v, id`, append(args, limit)...)
	if err != nil {
		return nil, 0, false, err
	}
	more = len(list) > 0 && list[0].all > int64(len(list))
	if next = after; !more {
		next = max(after, c.Version)
	}
	for _, x := range list {
		p, err := getChatPost(d, x.id)
		if err != nil {
			return nil, 0, false, err
		}
		posts, next = append(posts, p), max(next, x.version)
	}
	return posts, next, more, nil
}

func withChatTx(fn func(tx *sql.Tx, now time.Time) error) error {
	if err := withChatReadTx(fn); err != nil {
		return err
	}
	chatChanged()
	return nil
}
