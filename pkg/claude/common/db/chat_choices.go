package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A question can give options, and whoever it asks picks among them with an answer.
// The pick is kept on the answer alone: what is picked is what the last answer with a
// pick says, so deleting that one goes back to the one before.

const (
	ChatOptionsMin         = 2
	ChatOptionsMax         = 6
	ChatOptionLabelMax     = 120
	ChatOptionDescrMax     = 300
	chatPickLabelSeparator = ", "
)

var (
	// ErrChatNotAsked: somebody else is asked.
	ErrChatNotAsked = errors.New("only the one who is asked can pick an option")
	// ErrChatChoiceClosed: there is no question to pick for, or not that one any more.
	ErrChatChoiceClosed = errors.New("the thread has no open question with options: it is done, the question was ended, or something else was asked since")
	// ErrChatPickMeanwhile: two picks at once.
	ErrChatPickMeanwhile = errors.New("something else was picked at the same moment; look at the question and pick again")
)

type ChatOption struct {
	Label string `json:"label"`
	Descr string `json:"description,omitempty"`
}

// ChatChoices are the options that a question gives.
type ChatChoices struct {
	Options []ChatOption `json:"options"`
	Multi   bool         `json:"multi"`
	// Recommend is the number of an option, from 1, or 0.
	Recommend int `json:"recommend,omitempty"`
}

// tidy trims the options and refuses what cannot be shown as one line each.
func (c *ChatChoices) tidy() error {
	if n := len(c.Options); n < ChatOptionsMin || n > ChatOptionsMax {
		return chatInvalid("a question has %d to %d options, not %d", ChatOptionsMin, ChatOptionsMax, n)
	}
	if c.Recommend < 0 || c.Recommend > len(c.Options) {
		return chatInvalid("option %d is recommended, but there are %d", c.Recommend, len(c.Options))
	}
	options := make([]ChatOption, 0, len(c.Options))
	for i, o := range c.Options {
		o.Label, o.Descr = strings.TrimSpace(o.Label), strings.TrimSpace(o.Descr)
		switch {
		case o.Label == "":
			return chatInvalid("option %d has no label", i+1)
		case len(o.Label) > ChatOptionLabelMax:
			return chatInvalid("the label of option %d is %d bytes; the most is %d", i+1, len(o.Label), ChatOptionLabelMax)
		case len(o.Descr) > ChatOptionDescrMax:
			return chatInvalid("the description of option %d is %d bytes; the most is %d", i+1, len(o.Descr), ChatOptionDescrMax)
		case !chatOneLine(o.Label) || !chatOneLine(o.Descr):
			return chatInvalid("option %d is not one line of text", i+1)
		case slices.ContainsFunc(options, func(other ChatOption) bool { return strings.EqualFold(other.Label, o.Label) }):
			return chatInvalid("two options are called %q", o.Label)
		}
		options = append(options, o)
	}
	c.Options = options
	return nil
}

func chatOneLine(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' })
}

func (c *ChatChoices) stored() string {
	if c == nil {
		return ""
	}
	b, _ := json.Marshal(c)
	return string(b)
}

// ChatPick is what an answer picks.
type ChatPick struct {
	// Question is the post that asked.
	Question string `json:"question"`
	// Options are numbers from 1, in order, and Labels what they said.
	Options []int    `json:"options"`
	Labels  []string `json:"labels"`
	// Was is what was picked before, when that is something else.
	Was []string `json:"was,omitempty"`
	// Words are what the author wrote besides. They are stored in the post's text.
	Words string `json:"-"`
}

func (p *ChatPick) stored() string {
	if p == nil {
		return ""
	}
	b, _ := json.Marshal(p)
	return string(b)
}

// heading is the first line of the answer's text.
func (p *ChatPick) heading() string {
	line := strings.Join(p.Labels, chatPickLabelSeparator)
	if len(p.Was) > 0 {
		line += " (was: " + strings.Join(p.Was, chatPickLabelSeparator) + ")"
	}
	return line
}

// Text is the answer's text: the labels, and the words under them.
func (p *ChatPick) Text() string {
	if strings.TrimSpace(p.Words) == "" {
		return p.heading()
	}
	return p.heading() + "\n" + p.Words
}

// WordsOf returns the words of a text of the answer, which may have the labels above.
func (p *ChatPick) WordsOf(text string) string {
	if text == p.heading() {
		return ""
	}
	return strings.TrimPrefix(text, p.heading()+"\n")
}

func chatPickNumbers(options []int) []int {
	options = slices.Clone(options)
	slices.Sort(options)
	return slices.Compact(options)
}

// ChatPickFor makes the pick of an answer that by writes in a thread, for the thread's
// newest question. question is the one that by was shown, or "".
func ChatPickFor(root, by, question string, options []int, words string) (*ChatPick, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return chatPickFor(d, root, by, question, options, words)
}

func chatPickFor(q taskTx, root, by, question string, options []int, words string) (*ChatPick, error) {
	asked, err := chatOpenQuestion(q, root)
	if err != nil {
		return nil, err
	}
	switch {
	case asked == nil || question != "" && question != asked.ID:
		return nil, ErrChatChoiceClosed
	case asked.Asks != by:
		return nil, ErrChatNotAsked
	}
	out := &ChatPick{Question: asked.ID, Options: chatPickNumbers(options), Words: words}
	if n := len(out.Options); n == 0 || n > 1 && !asked.Choices.Multi {
		return nil, chatInvalid("this question takes one option, not %d", n)
	}
	for _, n := range out.Options {
		if n < 1 || n > len(asked.Choices.Options) {
			return nil, chatInvalid("there is no option %d: they are 1 to %d", n, len(asked.Choices.Options))
		}
		out.Labels = append(out.Labels, asked.Choices.Options[n-1].Label)
	}
	before, err := chatPickedOf(q, asked)
	if err != nil {
		return nil, err
	}
	if before != nil && !slices.Equal(before.Pick.Options, out.Options) {
		out.Was = before.Pick.Labels
	}
	return out, nil
}

// ChatOpenQuestion returns the thread's question that a pick is taken for, or nil.
func ChatOpenQuestion(root string) (*ChatPost, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return chatOpenQuestion(d, root)
}

// ChatWaitedQuestion returns the question that the thread waits for, with options or without, or nil.
func ChatWaitedQuestion(t ChatThread) (*ChatPost, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	asked, err := chatNewestQuestion(d, t.RootID)
	if err != nil || asked == nil || asked.Asks != t.WaitsFor {
		return nil, err
	}
	return asked, nil
}

// chatOpenQuestion is chatNewestQuestion when that has options, or nil.
func chatOpenQuestion(q taskTx, root string) (*ChatPost, error) {
	asked, err := chatNewestQuestion(q, root)
	if err != nil || asked == nil || asked.Choices == nil {
		return nil, err
	}
	return asked, nil
}

// chatNewestQuestion returns the thread's newest question that is not ended, or nil when
// there is none or the thread is done.
func chatNewestQuestion(q taskTx, root string) (*ChatPost, error) {
	var done bool
	if err := q.QueryRow(`SELECT EXISTS(SELECT 1 FROM chat_threads WHERE root_id = ? AND state = 'done')`, root).Scan(&done); err != nil || done {
		return nil, err
	}
	asked, err := scanChatPost(q.QueryRow(chatPostSelect+` WHERE p.root_id = ? AND `+chatLiveQuestion("p")+` ORDER BY p.seq DESC LIMIT 1`, root))
	if errors.Is(err, sql.ErrNoRows) {
		asked, err = getChatPost(q, root)
	}
	if err != nil {
		return nil, err
	}
	if asked.Asks == "" || !asked.DeletedAt.IsZero() || asked.IsEnded() {
		return nil, nil
	}
	return asked, nil
}

// chatPickedOf returns the answer whose pick counts for the question, or nil.
func chatPickedOf(q taskTx, question *ChatPost) (*ChatPost, error) {
	answer, err := scanChatPost(q.QueryRow(chatPostSelect+` WHERE p.root_id = ? AND p.pick <> '' AND p.seq > ?
		AND json_extract(p.pick, '$.question') = ? ORDER BY p.seq DESC LIMIT 1`, question.Thread(), question.Seq, question.ID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return answer, err
}

// chatChoicesChangedTx raises the version of the thread's questions, whose
// state follows from the thread, so that a reader of changes gets them again.
func chatChoicesChangedTx(tx *sql.Tx, root string, version int64) error {
	if _, err := tx.Exec(`UPDATE chat_posts SET version = ? WHERE id = ? AND asks <> ''`, version, root); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE chat_posts SET version = ? WHERE root_id = ? AND asks <> ''`, version, root)
	return err
}

// chatWordsTx is chatChoicesChangedTx for the questions that whom they ask answers.
func chatWordsTx(tx *sql.Tx, root, author string, version int64) error {
	if _, err := tx.Exec(`UPDATE chat_posts SET version = ? WHERE id = ? AND asks = ?`, version, root, author); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE chat_posts SET version = ? WHERE root_id = ? AND asks <> '' AND asks = ?`, version, root, author)
	return err
}
