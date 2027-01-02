package harness

import "strings"

// Antigravity 1.6.7 can leave the daemon idle during a question, and
// cancelling one need not emit a hook. Require the bottommost composer
// and its idle hint. After a paste the hint gives way to the model alone.
func agyNoticeReady(conv string, p NoticePane, draft string) bool {
	y := p.Y
	if !agyID(conv) || y < 1 || y+2 >= len(p.Lines) || p.X < 2 {
		return false
	}
	for _, line := range p.Lines[y+3:] {
		if strings.TrimSpace(line) != "" {
			return false
		}
	}
	bar := p.Lines[y+1]
	if len(bar) < len("────────") || strings.Trim(bar, "─") != "" {
		return false
	}
	footer := p.Lines[y+2]
	if !strings.Contains(footer, " · ") {
		return false
	}
	if draft == "" {
		return p.X == 2 && p.Lines[y] == ">" && p.Lines[y-1] == bar && strings.HasPrefix(footer, "? for shortcuts ")
	}
	if !strings.HasPrefix(footer, "    ") {
		return false
	}
	first := y
	for first > 0 && strings.HasPrefix(p.Lines[first], "  ") {
		first--
	}
	if first == 0 || p.Lines[first-1] != bar || !strings.HasPrefix(p.Lines[first], "> ") {
		return false
	}
	for _, line := range p.Lines[first : y+1] {
		var ok bool
		draft, ok = strings.CutPrefix(strings.TrimSpace(draft), strings.TrimSpace(line[2:]))
		if !ok {
			return false
		}
	}
	return strings.TrimSpace(draft) == ""
}
