package db

import (
	"database/sql"
	"time"
)

// A thread can be proposed as done, with a post that says what was done. It stays open until
// the participant that it was proposed to confirms, which closes it. Closing or reopening the
// thread, a question in it, an answer by that participant and the deletion of the post take
// the proposal back.

// chatNoProposal takes the proposal of a thread back.
const chatNoProposal = `proposed_by = '', proposed_to = '', proposed_post = '', proposed_at = NULL`

// proposeChatThreadTx is setChatThreadTx for a post that proposes its thread as done.
func proposeChatThreadTx(tx *sql.Tx, p *ChatPost, to string, version int64, now time.Time) error {
	if err := setChatThreadTx(tx, p.Thread(), p.ChannelID, p.Author, chatThreadChange{}, version, now); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE chat_threads SET proposed_by = ?, proposed_to = ?, proposed_post = ?, proposed_at = ? WHERE root_id = ?`,
		p.Author, to, p.ID, dbTime(now), p.Thread())
	return err
}

// ListChatProposals lists the threads that are proposed as done, the oldest proposal first.
func ListChatProposals() ([]ChatThread, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, scanChatThread, chatThreadSelect+` WHERE t.proposed_to <> '' ORDER BY t.proposed_at, t.root_id`)
}

// CountChatProposals counts the threads that the participant is to confirm, without those
// in read-only channels.
func CountChatProposals(participant string) (int, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	var n int
	err = d.QueryRow(`WITH RECURSIVE `+chatMutedGroups+` `+chatProposalCount, participant).Scan(&n)
	return n, err
}

// ConfirmChatThread closes the thread of a post that is proposed as done. One that is closed
// already stays so. seen is the highest version of the thread, its first post and the
// proposal that by has read: with a later one it stays open. 0 is for whatever is there.
func ConfirmChatThread(postID, by string, seen int64) (ChatThread, error) {
	return setChatThreadDone(postID, by, true, true, seen)
}

// chatProposalSeenTx refuses when something in the thread is newer than seen.
func chatProposalSeenTx(tx *sql.Tx, t ChatThread, seen int64) error {
	var newest int64
	err := tx.QueryRow(`SELECT MAX(version) FROM chat_posts WHERE id IN (?, ?)`, t.RootID, t.ProposedPost).Scan(&newest)
	if err == nil && max(newest, t.Version) > seen {
		err = ErrChatChangedMeanwhile
	}
	return err
}

// ChatPostConfirmer returns who is to confirm what the post proposes, "" for nobody.
func ChatPostConfirmer(p *ChatPost) (string, error) {
	threads, err := ChatThreadsOf([]*ChatPost{{ID: p.Thread()}})
	if t := threads[p.Thread()]; err == nil && t.ProposedPost == p.ID {
		return t.ProposedTo, nil
	}
	return "", err
}

// ChatAnswerSince returns the thread's newest answer if it is later than the post, or nil.
func ChatAnswerSince(t ChatThread, p *ChatPost) (*ChatPost, error) {
	if t.LastSeq <= p.Seq {
		return nil, nil
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return scanChatPost(d.QueryRow(chatPostSelect+` WHERE p.channel_id = ? AND p.seq = ?`, t.ChannelID, t.LastSeq))
}

// ChatThreadAuthors returns who wrote in the thread, the last one first, without automatic
// notices.
func ChatThreadAuthors(root string) ([]string, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (id string, err error) { return id, s.Scan(&id) },
		`SELECT author FROM chat_posts WHERE (id = ?1 OR root_id = ?1) AND source = '' GROUP BY author ORDER BY MAX(seq) DESC`, root)
}

// ChatProposedThere is a thread that somebody on another machine is to confirm as done.
type ChatProposedThere struct {
	Thread, Channel, Post string
	// By proposed it, and To is a ChatElsewhere.
	By, To string
	// Refused: they were not told of it and will not be, or were told that it is over, as when the
	// channel was archived for a while.
	Refused bool
}

// ListChatProposedThere lists the open proposals to people on other machines. One of which their
// machine could not be told before the given time counts as refused.
func ListChatProposedThere(before time.Time) ([]ChatProposedThere, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (p ChatProposedThere, err error) {
		return p, s.Scan(&p.Thread, &p.Channel, &p.Post, &p.By, &p.To, &p.Refused)
	}, `SELECT t.root_id, t.channel_id, t.proposed_post, t.proposed_by, t.proposed_to,
			n.id IS NULL OR n.state = 'over' OR COALESCE(CASE WHEN n.envelope_id = '' THEN n.created_at < ?2 ELSE b.state IN ('`+FedOutboxRefused+`', '`+FedOutboxExpired+`') END, 0)
		FROM chat_threads t
		LEFT JOIN chat_notices n ON n.post_id = t.proposed_post AND n.participant = t.proposed_to
		LEFT JOIN federation_outbox b ON b.envelope_id = n.envelope_id
		JOIN chat_channels c ON c.id = t.channel_id AND c.archived_at IS NULL
		JOIN agent_groups g ON g.id = c.group_id AND g.archived_at IS NULL
		WHERE t.state = 'open' AND t.proposed_to <> '' AND t.proposed_to >= ?1 AND substr(t.proposed_to, 1, length(?1)) = ?1 ORDER BY t.proposed_at, t.root_id`, chatElsewherePrefix, dbTime(before))
}

// ChatToldThere reports whether there is a notice of the post for the participant.
func ChatToldThere(post, participant string) (told bool, err error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	err = d.QueryRow(`SELECT EXISTS (SELECT 1 FROM chat_notices WHERE post_id = ? AND participant = ?)`, post, participant).Scan(&told)
	return told, err
}

// PassChatProposal has somebody else confirm what was proposed. It reports whether it did, and
// changes nothing once the thread is not as p says any more.
func PassChatProposal(p ChatProposedThere, to string) (changed bool, err error) {
	err = withChatTx(func(tx *sql.Tx, now time.Time) error {
		post, c, err := chatPostToChangeTx(tx, p.Post)
		if err != nil {
			return err
		}
		if err := chatMayName(c, to); err != nil {
			return err
		}
		changed, err = chatRowsChanged(tx, `UPDATE chat_threads SET proposed_to = ?, version = ? WHERE root_id = ? AND state = 'open' AND proposed_post = ? AND proposed_to = ?`,
			to, c.Version+1, p.Thread, p.Post, p.To)
		if err != nil || !changed {
			return err
		}
		if _, err := chatChangedTx(tx, c); err != nil {
			return err
		}
		if _, elsewhere := ParseChatElsewhere(to); elsewhere {
			return addChatNoticesTx(tx, post, c.GroupID, []ChatNotice{{Participant: to, Why: ChatWakeAsked, Confirm: true}}, now)
		}
		return nil
	})
	return changed, err
}
