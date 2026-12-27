package db

// What is new in the chat, summed up for the marks outside of it: for a whole
// group, for each author, and the newest of a group's conversations. The rules
// are chatUnreadRows's.

// ChatCount is what is new in several channels together, as in ChatUnread.
type ChatCount struct{ Posts, Named int }

// ChatAuthorNews is what is new from one author.
type ChatAuthorNews struct {
	ChatCount
	// Newest is their newest such post, one that names the participant before
	// any other.
	ChannelID, RootID, Newest string
}

// ChatNews is everything that is new for a participant.
type ChatNews struct {
	Total ChatCount
	// WaitsSeen are the threads that wait for the participant to answer or to confirm, with
	// nothing in them that Total.Named counts: they have seen it, and done nothing yet.
	WaitsSeen int
	// Groups are by name, and have no direct messages.
	Groups  map[string]ChatCount
	Authors map[string]ChatAuthorNews
}

// ChatNewsOf sums up what is new for the participant: unread is what ChatUnreadOf gives of all
// their channels.
func ChatNewsOf(participant string, unread map[string]*ChatUnread) (ChatNews, error) {
	out := ChatNews{Groups: map[string]ChatCount{}, Authors: map[string]ChatAuthorNews{}}
	d, err := Open()
	if err != nil {
		return out, err
	}
	type place struct{ channel, group string }
	places, err := queryRows(d, func(s rowScanner) (p place, err error) { return p, s.Scan(&p.channel, &p.group) },
		`SELECT c.id, COALESCE(g.name, '') FROM chat_channels c LEFT JOIN agent_groups g ON g.id = c.group_id`)
	if err != nil {
		return out, err
	}
	for _, p := range places {
		u := unread[p.channel]
		if u == nil || u.Posts == 0 && u.Named == 0 {
			continue
		}
		out.Total.Posts += u.Posts
		out.Total.Named += u.Named
		if p.group != "" {
			g := out.Groups[p.group]
			out.Groups[p.group] = ChatCount{Posts: g.Posts + u.Posts, Named: g.Named + u.Named}
		}
	}
	type row struct {
		author string
		kind   int // 0 fresh, 1 named, 2 the threads of WaitsSeen
		count  int
		news   ChatAuthorNews
	}
	rows, err := queryRows(d, func(s rowScanner) (r row, err error) {
		return r, s.Scan(&r.author, &r.kind, &r.count, &r.news.ChannelID, &r.news.RootID, &r.news.Newest)
	}, chatNewsQuery, participant, "", 0)
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		if r.kind == 2 {
			out.WaitsSeen += r.count
			continue
		}
		// The one that names the participant comes last, and so wins.
		r.news.ChatCount = out.Authors[r.author].ChatCount
		if r.kind == 1 {
			r.news.Named = r.count
		} else {
			r.news.Posts = r.count
		}
		out.Authors[r.author] = r.news
	}
	return out, nil
}

// chatNewsQuery is one query, so that chatUnreadRows, which costs by the length of the history,
// is worked out once.
var chatNewsQuery = chatUnreadRows + `SELECT a.author, a.kind, a.count, p.channel_id, COALESCE(p.root_id, ''), p.id FROM (
			SELECT author, 0 AS kind, COUNT(*) AS count, MAX(n) AS n FROM fresh GROUP BY author
			UNION ALL
			SELECT author, 1, COUNT(*), MAX(n) FROM named GROUP BY author
		) a JOIN chat_posts p ON p.n = a.n
	UNION ALL
	SELECT '', 2, (` + chatWaitingCount + chatNotNamed + `) + (` + chatProposalCount + chatNotNamed + `), '', '', ''
	ORDER BY 2`

const chatNotNamed = ` AND t.root_id NOT IN (SELECT COALESCE(root_id, id) FROM named)`

// ChatNewThread is a conversation with something new in it: a thread, or a post
// that nobody answered.
type ChatNewThread struct {
	// PostID is the newest new post, one that names the participant before any
	// other.
	PostID string
	RootID string
	// New is how many are new in it, Named whether one names the participant,
	// and Waits whether it waits for them to answer.
	New   int
	Named bool
	Waits bool
}

// ChatNewInGroup returns the conversations with something new in a group's
// channels, at most limit: those that name the participant first, and the newest
// first.
func ChatNewInGroup(participant string, groupID int64, limit int) ([]ChatNewThread, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (t ChatNewThread, err error) {
		return t, s.Scan(&t.PostID, &t.RootID, &t.New, &t.Named, &t.Waits)
	}, chatUnreadRows+`SELECT p.id, COALESCE(p.root_id, p.id), a.count, a.named, COALESCE(t.state = 'open' AND t.waits_for = ?1, 0) FROM (
			SELECT COUNT(DISTINCT n) AS count, MAX(named) AS named, COALESCE(MAX(CASE WHEN named THEN n END), MAX(n)) AS n FROM (
				SELECT n, COALESCE(root_id, id) AS thread, 0 AS named FROM fresh
				UNION ALL
				SELECT n, COALESCE(root_id, id), 1 FROM named
			) GROUP BY thread
		) a JOIN chat_posts p ON p.n = a.n
		LEFT JOIN chat_threads t ON t.root_id = COALESCE(p.root_id, p.id)
		ORDER BY a.named DESC, a.n DESC LIMIT ?4`, participant, "", groupID, limit)
}

// ChatChannelMark is a channel and its newest number.
type ChatChannelMark struct {
	ID      string
	LastSeq int64
}

// ChatNewChannels returns a group's channels with something new, with the
// number to mark them read up to: what comes later stays new.
func ChatNewChannels(participant string, groupID int64) ([]ChatChannelMark, error) {
	channels, err := ListChatGroupChannels(groupID, false)
	if err != nil {
		return nil, err
	}
	unread, err := chatUnreadOf(participant, nil, groupID)
	if err != nil {
		return nil, err
	}
	out := []ChatChannelMark{}
	for _, c := range channels {
		if u := unread[c.ID]; u != nil && (u.Posts > 0 || u.Named > 0) {
			out = append(out, ChatChannelMark{ID: c.ID, LastSeq: c.LastSeq})
		}
	}
	return out, nil
}
