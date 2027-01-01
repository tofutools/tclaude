package harness

import "strings"

// OpenCode's previous idle_outcome survives the next turn, including
// permission prompts. Killing a standalone instance can also leave time_busy
// set forever. A turn predating this tmux session belonged to a previous
// process. A same-second start is ambiguous and stays held.
func openCode2NoticeReady(conv string, pane NoticePane, draft string) bool {
	if !IsPrefixedLaunchID(conv) || !openCode2Composer(pane, draft) {
		return false
	}
	conn, err := openCode2Database()
	if err != nil || conn == nil {
		return false
	}
	defer func() { _ = conn.Close() }()
	var ready bool
	err = conn.QueryRow(`SELECT (time_idle IS NOT NULL AND time_idle >= time_busy) OR (time_busy > 0 AND time_busy < ?)
 FROM session_v2 WHERE id=? AND time_archived IS NULL AND parent_id IS NULL`, pane.SessionCreated*1000, conv).Scan(&ready)
	return err == nil && ready
}

func openCode2Composer(p NoticePane, draft string) bool {
	n := len(p.Lines)
	if n < 7 || p.Y != n-6 || p.X < 5 {
		return false
	}
	// The input ends four rows above the footer. The cursor moves into
	// the centre of the pane for menus, even if the footer stays visible.
	y := p.Y
	if strings.Contains(p.Lines[y+4], "esc interrupt") || strings.Contains(p.Lines[y+2], "(unavailable)") ||
		strings.TrimSpace(p.Lines[y+1]) != "┃" || !strings.HasPrefix(p.Lines[y+2], "  ┃  ") ||
		!strings.Contains(p.Lines[y+2], " · ") || !strings.HasPrefix(p.Lines[y+3], "  ╹▀▀▀") {
		return false
	}
	if draft == "" {
		return p.X == 5 && p.Lines[y] == "  ┃" && p.Lines[y-1] == "  ┃" && (y < 2 || !strings.HasPrefix(p.Lines[y-2], "  ┃"))
	}
	// V2 collapses long and multiline bracketed pastes to a chip.
	const prefix = "  ┃  "
	first := y
	for first > 0 && strings.HasPrefix(p.Lines[first-1], prefix) {
		first--
	}
	if first == 0 || p.Lines[first-1] != "  ┃" || !strings.HasPrefix(p.Lines[y], prefix) {
		return false
	}
	text := strings.TrimPrefix(p.Lines[y], prefix)
	if first == y && strings.HasPrefix(text, "[Pasted ") && strings.HasSuffix(text, " lines]") {
		return true
	}
	// Word-wrap may remove the space between adjacent lines. Match each
	// displayed fragment in order, never a partial or modified draft.
	for _, line := range p.Lines[first : y+1] {
		var ok bool
		draft, ok = strings.CutPrefix(strings.TrimSpace(draft), strings.TrimSpace(strings.TrimPrefix(line, prefix)))
		if !ok {
			return false
		}
	}
	return strings.TrimSpace(draft) == ""
}
