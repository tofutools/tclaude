package core

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// fedAttachmentTypes is the receive (and send) allow-list, by extension.
// Deliberately no HTML, SVG, archives or executables.
var fedAttachmentTypes = map[string]string{
	".png":   "image/png",
	".jpg":   "image/jpeg",
	".jpeg":  "image/jpeg",
	".gif":   "image/gif",
	".webp":  "image/webp",
	".txt":   "text/plain; charset=utf-8",
	".log":   "text/plain; charset=utf-8",
	".md":    "text/markdown; charset=utf-8",
	".csv":   "text/csv; charset=utf-8",
	".json":  "application/json",
	".yaml":  "text/yaml; charset=utf-8",
	".yml":   "text/yaml; charset=utf-8",
	".diff":  "text/x-diff; charset=utf-8",
	".patch": "text/x-diff; charset=utf-8",
	".pdf":   "application/pdf",
}

// FedAttachmentName gates a file name crossing the federation boundary
// and returns it with its content type.
func FedAttachmentName(name string) (string, string, error) {
	base := filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	if ext := filepath.Ext(base); len(base) > proto.MaxNameLen && len(ext) < 10 {
		base = base[:proto.MaxNameLen-len(ext)] + ext
	}
	clean := proto.SafeName(base, false)
	if clean == "unknown" || strings.HasPrefix(clean, ".") {
		return "", "", fmt.Errorf("attachment name %q is not usable", name)
	}
	ct, ok := fedAttachmentTypes[strings.ToLower(filepath.Ext(clean))]
	if !ok {
		return "", "", fmt.Errorf("attachment %q: type not allowed (allowed: images, text, markdown, csv, json, yaml, diff/patch, pdf)", clean)
	}
	return clean, ct, nil
}
