package core

import (
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// FileLinkOffer is the challenge in a send's answer. It depends on the text
// alone.
type FileLinkOffer struct {
	// Post is the post in the chat that the proof is for, "" for a notification.
	Post  string   `json:"post,omitempty"`
	Nonce string   `json:"nonce"`
	Paths []string `json:"paths"`
	// Over are the paths past the limit, which stay plain text.
	Over []string `json:"over,omitempty"`
}

// DashboardFileLink is one file link as the dashboard draws it. Start and End
// count UTF-16 units, as a JavaScript string does.
type DashboardFileLink struct {
	Start       int    `json:"start"`
	End         int    `json:"end"`
	Label       string `json:"label,omitempty"`
	Path        string `json:"path"`
	Filename    string `json:"filename"`
	SizeBytes   int64  `json:"size_bytes"`
	URL         string `json:"url"`
	ContentType string `json:"content_type,omitempty"`
	Video       bool   `json:"video,omitempty"`
	Audio       bool   `json:"audio,omitempty"`
}

// FileLinkViews are the links of the text body; url is each one's, without its number.
func FileLinkViews(body string, links []db.HumanFileLink, url string) []DashboardFileLink {
	var out []DashboardFileLink
	units, at := 0, 0
	advance := func(to int) int {
		for _, r := range body[at:to] {
			units += utf16.RuneLen(r)
		}
		at = to
		return units
	}
	for i, l := range links {
		if l.Start < at || l.End < l.Start || l.End > len(body) {
			break
		}
		out = append(out, DashboardFileLink{
			Start: advance(l.Start), End: advance(l.End), Label: l.Label,
			Path: l.Path, Filename: filepath.Base(l.Path), SizeBytes: l.Size,
			URL:         url + strconv.Itoa(i),
			ContentType: l.MediaType,
			Video:       strings.HasPrefix(l.MediaType, "video/"),
			Audio:       strings.HasPrefix(l.MediaType, "audio/"),
		})
	}
	return out
}
