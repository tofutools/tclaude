package agentd

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/convops"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// Remote mail attachments.
//
// Files travel inline in the encrypted mail payload. The receiver accepts
// them only for a recipient in a group exported to the sender with both
// `mail` and `attachments`, re-derives every name and content type itself,
// accepts only the types of core.FedAttachmentName, and bounds what one peer may keep on disk.

// fedAttachmentPeerQuota bounds the attachment bytes one peer may have
// stored here at once.
const fedAttachmentPeerQuota = 64 << 20

// validateFedAttachments checks count, size and names.
func validateFedAttachments(atts []proto.AttachmentPayload) error {
	if len(atts) > proto.MaxAttachments {
		return fmt.Errorf("at most %d attachments per message", proto.MaxAttachments)
	}
	total := 0
	for _, a := range atts {
		if len(a.Data) == 0 {
			return fmt.Errorf("attachment %q is empty", a.Name)
		}
		total += len(a.Data)
		if _, _, err := core.FedAttachmentName(a.Name); err != nil {
			return err
		}
	}
	if total > proto.MaxAttachmentBytes {
		return fmt.Errorf("attachments total %d bytes, limit %d", total, proto.MaxAttachmentBytes)
	}
	return nil
}

// fedAttachmentsAllowed reports whether conv is in a live group exported to
// peer with both mail and attachments.
func fedAttachmentsAllowed(peer, conv string) bool {
	groups, err := db.ListGroupsForConv(conv)
	if err != nil {
		return false
	}
	for _, g := range groups {
		if fedPeerAllows(peer, g.ID, PermMessageDirect) && fedPeerAllows(peer, g.ID, PermMessageAttachments) {
			return true
		}
	}
	return false
}

func fedAttachmentPeerDir(instance string) string {
	return filepath.Join(core.OperatorMessageAttachmentsBase, "federation", instance)
}

// fedAttachmentUsage sums the bytes stored for one peer, each file on disk once.
func fedAttachmentUsage(instance string) int64 {
	var files []db.SentFile
	_ = filepath.WalkDir(fedAttachmentPeerDir(instance), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil {
				files = append(files, db.SentFile{Path: path, Size: info.Size()})
			}
		}
		return nil
	})
	used, _ := roomOf(files, nil)
	return used.all
}

// storeFedAttachments writes validated attachments into a fresh directory
// under the peer's attachment root. The caller removes dir if the message
// is not committed; the attachment reconciler sweeps it otherwise.
func storeFedAttachments(instance string, atts []proto.AttachmentPayload) (rows []db.AgentMessageAttachment, dir string, err error) {
	return storeMessageAttachments(filepath.Join(fedAttachmentPeerDir(instance), convops.GenerateUUID()), atts)
}

// storeMessageAttachments writes validated attachments into dir, which it
// creates. The caller removes dir if the message is not committed.
func storeMessageAttachments(dir string, atts []proto.AttachmentPayload) ([]db.AgentMessageAttachment, string, error) {
	var rows []db.AgentMessageAttachment
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, "", err
	}
	used := map[string]bool{}
	for i, a := range atts {
		name, ct, err := core.FedAttachmentName(a.Name)
		if err != nil {
			_ = os.RemoveAll(dir)
			return nil, "", err
		}
		// Case-folded: macOS filesystems are case-insensitive.
		if used[strings.ToLower(name)] {
			name = fmt.Sprintf("%d-%s", i+1, name)
		}
		used[strings.ToLower(name)] = true
		path := filepath.Join(dir, name)
		if err := writeNewFile(path, a.Data); err != nil {
			_ = os.RemoveAll(dir)
			return nil, "", err
		}
		core.ShareStoredFile(path, int64(len(a.Data)))
		rows = append(rows, db.AgentMessageAttachment{Filename: name, ContentType: ct, SizeBytes: int64(len(a.Data)), StoragePath: path})
	}
	return rows, dir, nil
}

func writeNewFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
