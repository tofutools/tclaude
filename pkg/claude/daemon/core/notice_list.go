package core

import (
	"strings"
)

const NoticeNameMax = 30

// NoticeField makes s safe and short for one field of a line that is pasted: what
// ends the notice or a quote in it, or cannot be pasted, is left out.
func NoticeField(s string, most int) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		switch {
		case strings.ContainsRune("[]\"", r):
			return '\''
		case r == '\n' || r == '\t' || r == '\u2028' || r == '\u2029':
			return ' '
		case !PasteSafe(string(r)):
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))), " ")
	if r := []rune(s); len(r) > most {
		return strings.TrimSpace(string(r[:most-1])) + "…"
	}
	return s
}

// NoticeName is a name for a notice. Of one on another machine the agent's part is cut, so that
// the machine stays.
func NoticeName(name string, most int) string {
	at := strings.LastIndex(name, "@")
	if at < 0 || len([]rune(name)) <= most {
		return NoticeField(name, most)
	}
	machine := NoticeField(name[at:], 40)
	return NoticeField(name[:at], max(12, most-len([]rune(machine)))) + machine
}
