package core

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/testhome"
)

// OperatorMessageAttachmentsBase holds every stored message attachment. It sits
// under the data root, which no sandboxed agent can reach, so a file goes only
// to whoever may read its message, through GET
// /v1/messages/{id}/attachments/{attachment}.
var OperatorMessageAttachmentsBase = filepath.Join(testhome.AtLoad(config.DataDir), "message-files")

var attachmentToken = regexp.MustCompile(`\A[\p{L}\p{Nd}_-]+\z`)

func ValidAttachmentToken(token string) bool {
	return len(token) <= 80 && attachmentToken.MatchString(token)
}

func CopyOperatorAttachment(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open attachment: %w", err)
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create attachment: %w", err)
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return fmt.Errorf("copy attachment: %w", copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close attachment: %w", closeErr)
	}
	return nil
}
