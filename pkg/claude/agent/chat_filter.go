package agent

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

// ChatFilterParams leave only some of a channel's threads. Exported, or its flags are not
// bound.
type ChatFilterParams struct {
	Grep      string `long:"grep" short:"-" optional:"true" help:"Only threads with these words in the first post or an answer: all in one post, a phrase in \"quotes\""`
	By        string `long:"by" short:"-" optional:"true" help:"Only threads that this one wrote in: a name, agent id, operator, or me"`
	Open      bool   `long:"open" short:"-" help:"Only threads that are not done"`
	DoneSince string `long:"done-since" short:"-" optional:"true" help:"Leave out threads that were marked as done before this time, written as for --since: 7d for a week ago"`
	Files     bool   `long:"files" short:"-" help:"Only threads with a file"`
	ForMe     bool   `long:"for-me" short:"-" help:"Only threads that name you, or wait for you to answer or to confirm"`
}

func (p *ChatFilterParams) any() bool {
	return p.Grep != "" || p.By != "" || p.Open || p.DoneSince != "" || p.Files || p.ForMe
}

// set adds the filter to the request. The times are then about answers too.
func (p *ChatFilterParams) set(q url.Values) error {
	if !p.any() {
		return nil
	}
	if p.DoneSince != "" {
		t, err := parseWhen(p.DoneSince, time.Now())
		if err != nil {
			return fmt.Errorf("--done-since: %w", err)
		}
		q.Set("done_since", t.UTC().Format(time.RFC3339Nano))
	}
	for name, value := range map[string]string{"q": p.Grep, "by": p.By, "from_time": q.Get("since"), "to_time": q.Get("until")} {
		if value != "" {
			q.Set(name, value)
		}
	}
	q.Del("since")
	q.Del("until")
	for name, on := range map[string]bool{"open": p.Open, "files": p.Files, "for_me": p.ForMe} {
		if on {
			q.Set(name, "1")
		}
	}
	return nil
}

// again are the flags for another page.
func (p *chatHistoryParams) again() string {
	f, out := p.ChatFilterParams, ""
	if !f.any() {
		return out
	}
	for _, x := range [][2]string{{"--grep", f.Grep}, {"--by", f.By}, {"--since", p.Since}, {"--until", p.Until}, {"--done-since", f.DoneSince}} {
		if x[1] != "" {
			out += " " + x[0] + " " + chatArg(x[1])
		}
	}
	for _, x := range []struct {
		flag string
		on   bool
	}{{"--open", f.Open}, {"--files", f.Files}, {"--for-me", f.ForMe}} {
		if x.on {
			out += " " + x.flag
		}
	}
	return out
}

type chatFilter struct {
	Matched       int   `json:"matched"`
	Total         int   `json:"total"`
	HiddenNew     int   `json:"hidden_new"`
	HiddenNewFrom int64 `json:"hidden_new_from,omitempty"`
	Whole         bool  `json:"whole,omitempty"`
}

func (f *chatFilter) String() string {
	out := fmt.Sprintf("%d of %d posts fit", f.Matched, f.Total)
	if f.Whole {
		out += "; the last word is short, and was looked for whole"
	}
	return out
}

type chatFound struct {
	Post       string      `json:"post"`
	Seq        int64       `json:"seq"`
	Author     string      `json:"author"`
	AuthorName string      `json:"author_name,omitempty"`
	Outside    bool        `json:"outside,omitempty"`
	CreatedAt  string      `json:"created_at"`
	Piece      []chatPiece `json:"piece"`
}

func chatPieceText(pieces []chatPiece) string {
	var b strings.Builder
	for _, p := range pieces {
		b.WriteString(p.Text)
	}
	return b.String()
}
