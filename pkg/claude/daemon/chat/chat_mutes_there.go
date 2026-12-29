package chat

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// The operator's mutes on linked machines (db/chat_mutes_there.go). Those machines don't hear of
// them. What is muted stays in Waiting for you, without a push, and only a question counts.

// chatMuteThereOf finds what is to be muted on another machine, or with old to be muted no more,
// nil when it is here. machine is given for the whole of one.
func chatMuteThereOf(r *http.Request, by chatseam.Caller, channel, thread, machine string, old bool) (*db.ChatMuteThere, error) {
	if machine != "" {
		if core.ChatMachinesOn() {
			peer, err := core.ResolveFederationPeerOpt(strings.TrimPrefix(machine, "@"), false)
			if err == nil {
				return &db.ChatMuteThere{Peer: peer.InstanceID}, nil
			}
			var known *core.FedErr
			if !errors.As(err, &known) {
				return nil, err
			}
		}
		return nil, &chatRefError{status: http.StatusNotFound, code: "not_found", message: "no linked machine " + proto.StripControls(machine)}
	}
	there, err := chatIsThere(by, channel+thread)
	if there == nil || err != nil {
		return nil, err
	}
	if db.IsChatPostID(there.thing) != (thread != "") {
		return nil, there.none()
	}
	if old {
		// Without that machine, which may be silent.
		mutes, err := db.ListChatMutesThere()
		if err != nil {
			return nil, err
		}
		for _, m := range mutes {
			if m.Peer == there.peer.InstanceID && (thread != "" && m.Thread == there.thing ||
				thread == "" && m.Channel != "" && m.Thread == "" && (m.Channel == there.thing || m.Address == "ch:"+there.group+"/"+there.thing)) {
				return &m, nil
			}
		}
	}
	return there.toMute(r, by, thread != "")
}

// toMute asks the machine which channel or thread it is. When it is silent, an id is enough for a
// channel, and for a thread that it told the operator of or that was muted before.
func (t *chatThere) toMute(r *http.Request, by chatseam.Caller, thread bool) (*db.ChatMuteThere, error) {
	groups, err := t.groups(r, by, core.PermChatRead)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), chatMachineWait)
	defer cancel()
	route, q := "history", url.Values{"channel": {t.thing}, "limit": {"1"}, "max_chars": {"1"}}
	if thread {
		route, q = "thread", url.Values{"post": {t.thing}, "limit": {"1"}, "max_chars": {"1"}}
	}
	for _, g := range groups {
		var page chatPageFromThere
		if err = g.ask(ctx, by, http.MethodGet, route, q, nil, &page); err == nil {
			v := newChatMachineView(g, by)
			channel, ok := v.channel(page.Channel)
			m := &db.ChatMuteThere{Peer: t.peer.InstanceID, Channel: page.Channel.ID, Address: strings.TrimSuffix(channel.Address, "@"+v.ref)}
			if thread && ok {
				if ok = page.First != nil && db.IsChatPostID(page.First.ID); ok {
					m.Thread = page.First.ID
				}
			}
			if !ok {
				return nil, v.invalid()
			}
			return m, nil
		}
		if !chatIsNotFound(err) {
			break
		}
	}
	if chatIsNotFound(err) {
		return nil, err
	}
	if !thread && db.IsChatChannelID(t.thing) {
		return &db.ChatMuteThere{Peer: t.peer.InstanceID, Channel: t.thing, Address: t.thing}, nil
	}
	notices, noticesErr := chatNoticesForOperator()
	if noticesErr != nil {
		return nil, noticesErr
	}
	for _, n := range notices {
		if thread && n.Peer == t.peer.InstanceID && (n.Thread == t.thing || n.Post == t.thing) {
			return &db.ChatMuteThere{Peer: n.Peer, Channel: n.Channel, Thread: n.Thread, Address: n.Channel}, nil
		}
	}
	// Or one whose mute is over, to be muted again.
	over, _, overErr := db.ListChatMutesOver(-1)
	if overErr != nil {
		return nil, overErr
	}
	for _, m := range over {
		if thread && m.There.Peer == t.peer.InstanceID && m.There.Thread == t.thing {
			return &m.There, nil
		}
	}
	return nil, err
}

// chatMutesThere are the operator's mutes on linked machines, with what each machine is called.
type chatMutesThere struct {
	mutes []db.ChatMuteThere
	refs  map[string]string
}

func readChatMutesThere() (out chatMutesThere, err error) {
	if !core.ChatMachinesOn() {
		return out, nil
	}
	all, err := db.ListChatMutesThere()
	if err != nil {
		return out, err
	}
	out.refs = map[string]string{}
	for _, m := range all {
		if out.refs[m.Peer] == "" {
			peer, err := db.GetFederationPeer(m.Peer)
			if err != nil {
				return out, err
			}
			if peer == nil {
				continue // not trusted any more
			}
			out.refs[m.Peer] = core.ChatMachineRef(peer)
		}
		out.mutes = append(out.mutes, m)
	}
	return out, nil
}

// covers reports whether what the notice tells of is muted.
func (c chatMutesThere) covers(n db.ChatNoticeThere) bool {
	for _, m := range c.mutes {
		if m.Covers(n.Peer, n.Channel, n.Thread) {
			return true
		}
	}
	return false
}

// until is when what the notice tells of comes back, zero when it is not muted or for good. A
// thread's own mute decides, as here (db.ChatLater).
func (c chatMutesThere) until(n db.ChatNoticeThere) time.Time {
	var best *db.ChatMuteThere
	for _, m := range c.mutes {
		if !m.Covers(n.Peer, n.Channel, n.Thread) {
			continue
		}
		if best == nil || (m.Thread == "") == (best.Thread == "") && m.Longer(*best) || m.Thread != "" && best.Thread == "" {
			best = &m
		}
	}
	if best == nil {
		return time.Time{}
	}
	return best.Until
}

// show puts at each channel the mute that covers it whole, the one that lasts longest.
func (c chatMutesThere) show(channels []chatChannelJSON) {
	for i := range channels {
		var best *db.ChatMuteThere
		for _, m := range c.mutes {
			ref := c.refs[m.Peer]
			if ref == channels[i].Machine && m.Covers(m.Peer, strings.TrimSuffix(channels[i].ID, "@"+ref), "") && (best == nil || m.Longer(*best)) {
				best = &m
			}
		}
		if best != nil {
			channels[i].Mute = new(c.view(*best))
		}
	}
}

func (c chatMutesThere) view(m db.ChatMuteThere) chatMuteJSON {
	out := chatMuteJSON{Until: core.Rfc3339(m.Until), From: "channel"}
	if m.Channel == "" {
		out.From, out.Machine = "machine", c.refs[m.Peer]
	} else if m.Thread != "" {
		out.From = "thread"
	}
	return out
}

func (c chatMutesThere) row(m db.ChatMuteThere) chatMutedJSON {
	at := "@" + c.refs[m.Peer]
	row := chatMutedJSON{Name: m.Address + at, Until: core.Rfc3339(m.Until), Since: core.Rfc3339(m.Since)}
	switch {
	case m.Channel == "":
		row.Machine = c.refs[m.Peer]
	case m.Thread != "":
		row.Thread = m.Thread + at
	default:
		row.Channel = m.Channel + at
	}
	return row
}
