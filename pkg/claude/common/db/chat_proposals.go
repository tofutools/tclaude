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
	err = d.QueryRow(chatProposalCount, participant).Scan(&n)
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
