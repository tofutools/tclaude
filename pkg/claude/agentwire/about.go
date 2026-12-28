package agentwire

import (
	"strings"
	"time"
)

// AboutStatus is what somebody is at: an emoji, a few words, and when it ends.
type AboutStatus struct {
	Emoji string `json:"emoji,omitempty"`
	Text  string `json:"text,omitempty"`
	Until string `json:"until,omitempty"`
}

func (s AboutStatus) String() string {
	out := ChatLine(strings.TrimSpace(s.Emoji + " " + s.Text))
	if s.Until != "" {
		out += " (until " + AboutTime(s.Until, time.Now()) + ")"
	}
	return out
}

// AboutTime is a time for the eye, without the day when that is today.
func AboutTime(at string, now time.Time) string {
	t, err := time.Parse(time.RFC3339, at)
	if err != nil {
		return ChatLine(at)
	}
	if t, now = t.Local(), now.Local(); t.YearDay() == now.YearDay() && t.Year() == now.Year() {
		return t.Format("15:04")
	}
	return ChatTime(at)
}
