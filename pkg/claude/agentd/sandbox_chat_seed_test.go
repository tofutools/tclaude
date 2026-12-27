package agentd_test

import (
	"cmp"
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/filelink"
)

// seedSandboxChat fills the webshop group's chat through the production
// routes, as the seeded agents and the operator: channels, threads in every
// state, a question to the operator, and automatic notices. The posts are then
// spread over yesterday and today, as the routes stamp them now.
func seedSandboxChat(s *sandboxSeeder) {
	s.t.Helper()
	agents := map[string]string{}
	g, err := db.GetAgentGroupByName("webshop")
	if err != nil || g == nil {
		s.t.Fatalf("chat: the webshop group: %v", err)
	}
	members, err := db.ListAgentGroupMembers(g.ID)
	if err != nil {
		s.t.Fatalf("chat: %v", err)
	}
	for _, m := range members {
		if row, _ := db.GetConvIndex(m.ConvID); row != nil {
			agents[row.CustomTitle] = m.ConvID
		}
	}
	type answer struct {
		ID string `json:"id"`
	}
	d, err := db.Open()
	if err != nil {
		s.t.Fatalf("chat: %v", err)
	}
	// call sends as an agent by its title, or as the operator.
	call := func(who, method, path string, body any) (out answer) {
		if who == "operator" {
			s.api(method, path, body, &out)
			return out
		}
		conv := agents[who]
		if conv == "" {
			s.t.Fatalf("chat: no agent %s in webshop: %v", who, agents)
		}
		s.agentAPI(conv, method, path, body, &out)
		return out
	}
	now := time.Now()
	at := now.Add(-26 * time.Hour)
	post := func(who, channel, text string, extra map[string]any) string {
		body := map[string]any{"body": text}
		if channel != "" {
			body["channel"] = channel
		}
		for k, v := range extra {
			body[k] = v
		}
		id := call(who, http.MethodPost, "/v1/chat/posts", body).ID
		if _, err := d.Exec(`UPDATE chat_posts SET created_at = ? WHERE id = ?`, at.UTC().UnixNano(), id); err != nil {
			s.t.Fatalf("chat: %v", err)
		}
		if _, err := d.Exec(`UPDATE chat_threads SET listed_at = ?1 WHERE root_id = (SELECT COALESCE(root_id, id) FROM chat_posts WHERE id = ?2)`, at.UTC().UnixNano(), id); err != nil {
			s.t.Fatalf("chat: %v", err)
		}
		at = at.Add(4 * time.Minute)
		return id
	}
	in := func(thread string) map[string]any { return map[string]any{"thread": thread} }
	react := func(id, emoji string, who ...string) {
		for _, one := range who {
			call(one, http.MethodPost, "/v1/chat/reactions", map[string]any{"post": id, "emoji": emoji})
		}
	}
	for name, descr := range map[string]string{
		"checkout-bug": "Cards declined after the retry change",
		"releases":     "What goes out, and when",
		"design":       "How the shop looks",
	} {
		call("lead", http.MethodPost, "/v1/chat/channels", map[string]any{"group": "webshop", "name": name, "description": descr})
	}

	main := "ch:webshop/main"
	plan := post("lead", main, "Plan for the sprint: checkout first, then search. The board has the order.", nil)
	react(plan, "👍", "payments-fix", "checkout-ui", "operator")
	react(plan, "👀", "search-indexer")
	done := post("onboarding-copy", main, "The welcome texts are ready to read. Main change: one step less before the first order.", nil)
	post("lead", "", "Read them. \"Create your shop\" is better than \"Get started\".", in(done))
	post("onboarding-copy", "", "Changed it in all three places.", map[string]any{"thread": done, "done": true})

	bug := "ch:webshop/checkout-bug"
	post("payments-fix", bug, "Found it: the retry runs before the bank has answered.\n\n```go\nif resp.Status == pending {\n\treturn retry(ctx, order) // too early\n}\n```\n\nI wait for the answer instead, 30 seconds at most.", nil)

	at = now.Add(-150 * time.Minute)
	slow := post("operator", main, "Search feels slow on my phone. Can someone find out why? @search-indexer", map[string]any{"ask": "search-indexer"})
	post("search-indexer", "", "On it. It loads every filter before the first result.", in(slow))
	faster := post("search-indexer", "", "The filters now load after the results. Numbers from my phone profile:\n\n| | before | after |\n|---|---|---|\n| first result | 2.9 s | 0.8 s |\n| all filters | 2.9 s | 1.6 s |", in(slow))
	react(slow, "👀", "search-indexer")
	react(faster, "🎉", "operator", "lead")
	post("operator", "", "Much better. Is it also on the category pages?", map[string]any{"thread": slow, "ask": "search-indexer"})

	post("cold-reviewer", main, "Review of the retry fix is done: two small things, both in the thread of the pull request.", nil)
	post("cold-reviewer", main, "No reason to hold it back.", nil)
	for _, notice := range []struct{ source, name, text string }{
		{"cron", "nightly check", "All 212 checks passed."}, {"cron", "CI digest", "main is green."},
	} {
		c, err := db.ChatMainChannel(g.ID)
		if err != nil {
			s.t.Fatalf("chat: %v", err)
		}
		p, _, err := db.AddChatPost(db.NewChatPost{ChannelID: c.ID, Author: "agt_" + notice.source, AuthorName: notice.name, Body: notice.text, Source: notice.source})
		if err != nil {
			s.t.Fatalf("chat: %v", err)
		}
		if _, err := d.Exec(`UPDATE chat_posts SET created_at = ? WHERE id = ?`, at.UTC().UnixNano(), p.ID); err != nil {
			s.t.Fatalf("chat: %v", err)
		}
	}
	form := post("checkout-ui", main, "One address form or two steps? Both are built, and I have to pick one before the release.", map[string]any{"ask": "operator"})
	post("lead", "", "One form is faster for returning customers. Two steps make fewer mistakes on a phone. I would take one form.", in(form))
	post("checkout-ui", "", "@operator which one do you want: **one form** or **two steps**?", map[string]any{"thread": form, "ask": "operator"})
	post("payments-fix", bug, "The fix is reviewed. When does it go out?", map[string]any{"ask": "operator", "recommend": 2, "options": []map[string]any{
		{"label": "Now", "description": "On its own, today."}, {"label": "With 2.4", "description": "On Thursday, tested together."}}})
	// A file that lies on this machine, with the proof that the command would send.
	trace := filepath.Join(cmp.Or(os.Getenv("TCLAUDE_SANDBOX_SERVE"), s.t.TempDir()), "checkout-trace.log")
	if err := os.WriteFile(trace, []byte(strings.Repeat("10:42:07 bank: pending, retry in 30 s\n", 40_000)), 0o600); err != nil {
		s.t.Fatalf("chat: %v", err)
	}
	var named struct {
		Links struct {
			Post  string   `json:"post"`
			Nonce string   `json:"nonce"`
			Paths []string `json:"paths"`
		} `json:"file_links"`
	}
	s.agentAPI(agents["payments-fix"], http.MethodPost, "/v1/chat/posts", map[string]any{"channel": bug,
		"body": "The whole trace of a declined card is in `" + trace + "`."}, &named)
	nonce, err := base64.StdEncoding.DecodeString(named.Links.Nonce)
	if err != nil {
		s.t.Fatalf("chat: %v", err)
	}
	proofs := map[string]filelink.Proof{}
	for _, path := range named.Links.Paths {
		if proofs[path], err = filelink.Answer(nonce, path); err != nil {
			s.t.Fatalf("chat: %v", err)
		}
	}
	s.agentAPI(agents["payments-fix"], http.MethodPost, "/v1/notify-human/file-proofs",
		map[string]any{"post": named.Links.Post, "nonce": named.Links.Nonce, "proofs": proofs}, nil)
	post("payments-fix", main, "I can take the category pages after lunch if nobody has them.", nil)
	// What the operator is not in.
	call("payments-fix", http.MethodPost, "/v1/chat/channels", map[string]any{"group": "webshop", "name": "release-keys", "private": true})
	post("payments-fix", "ch:webshop/release-keys", "The new key is in place. The old one stops on Friday.", nil)
	slowForm := post("lead", "dm:checkout-ui", "The address step is slow on small phones. Can you take it before the release?", nil)
	post("checkout-ui", "", "Yes. It draws the whole form on each key; I split it.", in(slowForm))
	post("checkout-ui", "dm:lead", "Heads up: I rebase on main in ten minutes.", nil)
	post("lead", "ch:webshop/releases", "2.4 goes out on Thursday with the retry fix and the new search.", nil)
}
