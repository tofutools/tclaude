package agentd

import (
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// The operator's own mutes in the chat (db/chat_mutes.go).

// chatMuteJSON says until when something is muted.
type chatMuteJSON struct {
	// Until is left out when it holds until it is taken off.
	Until string `json:"until,omitempty"`
	// From is what was muted: "channel", also for a direct message, "thread", "group" or
	// "machine". Group is that group, which can be one above the channel's own, and Machine a
	// linked machine.
	From    string `json:"from"`
	Group   string `json:"group,omitempty"`
	Machine string `json:"machine,omitempty"`
}

func chatMuteView(m db.ChatMute) chatMuteJSON {
	out := chatMuteJSON{Until: rfc3339(m.Until), From: "channel", Group: m.GroupName}
	if m.GroupID != 0 {
		out.From = "group"
	} else if m.RootID != "" {
		out.From = "thread"
	}
	return out
}

type chatMutedGroupJSON struct {
	Group string `json:"group"`
	Until string `json:"until,omitempty"`
}

type chatMutedMachineJSON struct {
	Machine string `json:"machine"`
	Until   string `json:"until,omitempty"`
}

type chatMutedThreadJSON struct {
	Thread  string `json:"thread"`
	Channel string `json:"channel"`
	Until   string `json:"until,omitempty"`
}

// addChatMutes adds to the operator's list of channels the groups, threads and linked machines
// that are muted themselves: some have no row in it.
func addChatMutes(out map[string]any) error {
	mutes, err := db.ListChatMutes()
	if err != nil {
		return err
	}
	groups, threads := []chatMutedGroupJSON{}, []chatMutedThreadJSON{}
	for _, m := range mutes {
		if m.GroupID != 0 {
			groups = append(groups, chatMutedGroupJSON{Group: m.GroupName, Until: rfc3339(m.Until)})
		} else if m.RootID != "" {
			threads = append(threads, chatMutedThreadJSON{Thread: m.RootID, Channel: m.ChannelID, Until: rfc3339(m.Until)})
		}
	}
	if chatMachinesOn() {
		there, err := readChatMutesThere()
		if err != nil {
			return err
		}
		machines := []chatMutedMachineJSON{}
		for _, m := range there.mutes {
			ref := there.refs[m.Peer]
			if m.Channel == "" {
				machines = append(machines, chatMutedMachineJSON{Machine: ref, Until: rfc3339(m.Until)})
			} else if m.Thread != "" {
				threads = append(threads, chatMutedThreadJSON{Thread: m.Thread + "@" + ref, Channel: m.Channel + "@" + ref, Until: rfc3339(m.Until)})
			}
		}
		out["muted_machines"] = machines
	}
	out["muted_groups"], out["muted_threads"] = groups, threads
	return nil
}

// chatMuteTarget finds what is to be muted, or with old to be muted no more. there is set for what
// is on another machine. For a refusal it has written the answer.
func chatMuteTarget(w http.ResponseWriter, r *http.Request, by chatCaller, channel, thread, group, machine string, old bool) (m db.ChatMute, there *db.ChatMuteThere, ok bool) {
	if !by.operator() {
		writeError(w, http.StatusForbidden, "auth", "only the operator mutes; for a thread there is: tclaude agent chat unfollow po_…")
		return m, nil, false
	}
	given := 0
	for _, s := range []string{channel, thread, group, machine} {
		if s != "" {
			given++
		}
	}
	if given != 1 {
		writeError(w, http.StatusBadRequest, "invalid_arg", "send a channel, a thread or a group")
		return m, nil, false
	}
	if strings.HasPrefix(machine, "@") {
		// So the command writes a machine, and a group can be called that.
		g, err := db.GetAgentGroupByName(machine)
		if err != nil {
			writeChatError(w, err)
			return m, nil, false
		}
		if g != nil {
			group, machine = machine, ""
		}
	}
	if group == "" {
		there, err := chatMuteThereOf(r, by, channel, thread, machine, old)
		if err != nil {
			writeChatError(w, err)
			return m, nil, false
		}
		if there != nil {
			setAuditDetail(r, "on "+there.Peer)
			return m, there, true
		}
	}
	m, ok = chatMuteHere(w, r, by, channel, thread, group)
	return m, nil, ok
}

func chatMuteHere(w http.ResponseWriter, r *http.Request, by chatCaller, channel, thread, group string) (m db.ChatMute, ok bool) {
	if group != "" {
		g, err := db.GetAgentGroupByName(group)
		if err != nil {
			writeChatError(w, err)
			return m, false
		}
		if g == nil {
			writeError(w, http.StatusNotFound, "not_found", "no group "+group)
			return m, false
		}
		setAuditGroup(r, g.Name)
		return db.ChatMute{GroupID: g.ID, GroupName: g.Name}, true
	}
	var c *db.ChatChannel
	var err error
	if thread != "" {
		var p *db.ChatPost
		if p, c, err = resolveChatPost(r, by, thread); err == nil {
			m.RootID = p.Thread()
		}
	} else {
		c, err = resolveChatChannel(r, by, channel, false)
	}
	if err != nil {
		writeChatError(w, err)
		return m, false
	}
	auditChat(r, c)
	m.ChannelID = c.ID
	return m, true
}

var chatMuteFor = regexp.MustCompile(`^([1-9][0-9]{0,3})([mhdw])$`)

// chatMuteUntil is when a mute ends: at a time, or after a while such as 30m, 4h, 2d or 1w.
// Zero is for good.
func chatMuteUntil(until, length string) (at time.Time, wrong string) {
	now := pushClock()
	switch {
	case until != "" && length != "":
		return at, "send until or for, not both"
	case length != "":
		m := chatMuteFor.FindStringSubmatch(length)
		if m == nil {
			return at, "for is a time such as 30m, 4h, 2d or 1w"
		}
		n, _ := strconv.Atoi(m[1])
		unit := map[string]time.Duration{"m": time.Minute, "h": time.Hour, "d": 24 * time.Hour, "w": 7 * 24 * time.Hour}[m[2]]
		at = now.Add(time.Duration(n) * unit)
	case until != "":
		var err error
		if at, err = time.Parse(time.RFC3339, until); err != nil {
			return at, "until is a time such as 2026-12-27T08:00:00+01:00"
		}
		if !at.After(now) {
			return at, "that time is over"
		}
	}
	if at.Year() > 2200 {
		return at, "that is too far away: without a time it holds until it is taken off"
	}
	return at, ""
}

// handleChatMute mutes a channel, a direct message, a thread or a group for the operator, or
// changes until when.
func handleChatMute(w http.ResponseWriter, r *http.Request, by chatCaller) {
	var body struct {
		Channel string `json:"channel"`
		Thread  string `json:"thread"`
		Group   string `json:"group"`
		Machine string `json:"machine"`
		Until   string `json:"until"`
		For     string `json:"for"`
	}
	if !readChatBody(w, r, &body) {
		return
	}
	m, there, ok := chatMuteTarget(w, r, by, body.Channel, body.Thread, body.Group, body.Machine, false)
	if !ok {
		return
	}
	var wrong string
	if m.Until, wrong = chatMuteUntil(body.Until, body.For); wrong != "" {
		writeError(w, http.StatusBadRequest, "invalid_arg", wrong)
		return
	}
	if there != nil {
		there.Until = m.Until
		mutes, err := chatMutesThere{}, db.SetChatMuteThere(*there)
		if err == nil {
			mutes, err = readChatMutesThere()
		}
		if err != nil {
			writeChatError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"mute": mutes.view(*there)})
		return
	}
	if err := db.SetChatMute(m); err != nil {
		writeChatError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"mute": chatMuteView(m)})
}

func handleChatUnmute(w http.ResponseWriter, r *http.Request, by chatCaller) {
	q := r.URL.Query()
	m, there, ok := chatMuteTarget(w, r, by, q.Get("channel"), q.Get("thread"), q.Get("group"), q.Get("machine"), true)
	if !ok {
		return
	}
	var was bool
	var err error
	if there != nil {
		was, err = db.EndChatMuteThere(*there)
	} else {
		was, err = db.EndChatMute(m)
	}
	if err != nil {
		writeChatError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"changed": was})
}

// chatMutedJSON is one entry in the list of what is muted: one of Channel, Thread, Group and Machine.
type chatMutedJSON struct {
	Channel string `json:"channel,omitempty"`
	Thread  string `json:"thread,omitempty"`
	Group   string `json:"group,omitempty"`
	Machine string `json:"machine,omitempty"`
	// Name is what a command takes for the channel, of a thread the one that it is in.
	Name  string `json:"name"`
	Until string `json:"until,omitempty"`
	Since string `json:"since"`
}

func handleChatMutes(w http.ResponseWriter, _ *http.Request, by chatCaller) {
	if !by.operator() {
		writeError(w, http.StatusForbidden, "auth", "only the operator mutes")
		return
	}
	mutes, err := db.ListChatMutes()
	if err != nil {
		writeChatError(w, err)
		return
	}
	out := []chatMutedJSON{}
	for _, m := range mutes {
		row := chatMutedJSON{Thread: m.RootID, Group: m.GroupName, Name: m.GroupName, Until: rfc3339(m.Until), Since: rfc3339(m.Since)}
		if m.GroupID == 0 {
			c, err := db.GetChatChannel(m.ChannelID)
			if err != nil {
				writeChatError(w, err)
				return
			}
			row.Name = chatChannelView(c, by).Address
			if m.RootID == "" {
				row.Channel = m.ChannelID
			}
		}
		out = append(out, row)
	}
	there, err := readChatMutesThere()
	if err != nil {
		writeChatError(w, err)
		return
	}
	for _, m := range there.mutes {
		out = append(out, there.row(m))
	}
	writeJSON(w, http.StatusOK, map[string]any{"mutes": out})
}

// endChatMutes ends the mutes whose time is up. The push sender's loop calls it, before the
// pushes of posts, which a mute holds back.
func endChatMutes(now time.Time) {
	if err := db.EndChatMutes(now); err != nil {
		slog.Warn("chat: ending the mutes whose time is up", "err", err)
	}
}
