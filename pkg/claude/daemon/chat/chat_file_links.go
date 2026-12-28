package chat

import (
	"log/slog"
	"net/http"
	"strconv"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// offerChatFileLinks is offerFileLinks for a post, or for the posts that a message to several
// is. Only an agent's: what the operator writes has no sandbox to prove anything from.
func offerChatFileLinks(sender string, posts ...*db.ChatPost) *core.FileLinkOffer {
	var of []*db.ChatPost
	for _, p := range posts {
		if p != nil && p.DeletedAt.IsZero() {
			of = append(of, p)
		}
	}
	if sender == "" || len(of) == 0 {
		return nil
	}
	offer := need.Files.OfferLinks(of[0].ID, sender, of[0].Body, func(links []db.HumanFileLink) error {
		for _, p := range of {
			if err := db.SetChatPostFileLinks(p.ID, of[0].Body, links); err != nil {
				return err
			}
		}
		return nil
	}, func() {
		for _, p := range of {
			if err := db.ShowChatFileLinks(p.ID); err != nil {
				slog.Warn("file links: show failed", "post", p.ID, "error", err)
			}
		}
	})
	if offer != nil {
		offer.Post = of[0].ID
	}
	return offer
}

// handleChatFileLink serves the operator's click on the nth file link of a post, on this
// node's own dashboard only (human_file_links.go).
func handleChatFileLink(w http.ResponseWriter, r *http.Request) {
	if !need.Who.DashboardLogin(w, r) || !need.Files.LinksHere(w, r) {
		return
	}
	if cfg, _ := config.Load(); !cfg.ChatEnabled() {
		core.WriteError(w, http.StatusNotFound, "feature_disabled", "the chat is off")
		return
	}
	p, err := db.GetChatPost(r.PathValue("post"))
	if err != nil {
		writeChatError(w, err)
		return
	}
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 0 || n >= len(p.FileLinks) {
		core.WriteError(w, http.StatusNotFound, "not_found", "no such file link")
		return
	}
	need.Files.ServeLink(w, r, p.FileLinks[n])
}
