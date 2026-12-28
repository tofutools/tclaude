package core

import (
	"mime"
	"net/http"
)

func IsMultipart(r *http.Request) bool {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && mt == "multipart/form-data"
}

type TaskboardAttachmentView struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	ContentType string `json:"content_type"`
	SHA256      string `json:"sha256"`
	Image       bool   `json:"image,omitempty"`
	// Previewable, Markdown, Video and Audio are the verdicts a notification's
	// files carry (dashboardHumanMessageAttachment), decided the same way
	// from the stored bytes, so the dashboard opens a task's file in the
	// same viewer the Messages tab does.
	Previewable bool   `json:"previewable,omitempty"`
	Markdown    bool   `json:"markdown,omitempty"`
	Video       bool   `json:"video,omitempty"`
	Audio       bool   `json:"audio,omitempty"`
	AddedBy     string `json:"added_by"`
	AddedAt     string `json:"added_at"`
	// Drawing is a drawing-board export's reference back to its board.
	Drawing *TaskboardDrawingRef `json:"drawing,omitempty"`
}
