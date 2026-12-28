package core

import (
	"fmt"

	"github.com/tofutools/tclaude/pkg/common"
)

// FormatAttachmentBytes renders n in the largest binary unit it reaches, and
// adds the exact count when that unit rounds it: a quota message whose use and
// limit read the same would explain nothing.
func FormatAttachmentBytes(n int64) string {
	for _, u := range []struct {
		size int64
		name string
	}{{common.TB, "TiB"}, {common.GB, "GiB"}, {common.MB, "MiB"}, {common.KB, "KiB"}} {
		if n < u.size {
			continue
		}
		if n%u.size == 0 {
			return fmt.Sprintf("%d %s", n/u.size, u.name)
		}
		return fmt.Sprintf("%.1f %s (%d bytes)", float64(n)/float64(u.size), u.name, n)
	}
	return fmt.Sprintf("%d bytes", n)
}

// AttachmentQuotaError is an upload refused by one or more limits.
type AttachmentQuotaError struct{ Msg string }

func (e *AttachmentQuotaError) Error() string { return e.Msg }
