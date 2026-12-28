package core

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"unicode"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/testhome"
)

// OperatorMessageAttachmentsBase holds every stored message attachment. It sits
// under the data root, which no sandboxed agent can reach, so a file goes only
// to whoever may read its message, through GET
// /v1/messages/{id}/attachments/{attachment}.
var OperatorMessageAttachmentsBase = filepath.Join(testhome.AtLoad(config.DataDir), "message-files")

func ValidAttachmentToken(token string) bool {
	if token == "" || len(token) > 80 || filepath.Base(token) != token {
		return false
	}
	for _, r := range token {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_' {
			return false
		}
	}
	return true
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
