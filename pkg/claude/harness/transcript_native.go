package harness

import (
	"fmt"
	"io"

	"github.com/tofutools/tclaude/pkg/claude/harness/transcript"
	"github.com/tofutools/tclaude/pkg/paf"
)

// DecodeNative reads a native history through its harness's transcript codec, so a
// history with no neutral context survives the drop of the native blob. The codec
// is plain Go; the harness need not be installed.
func DecodeNative(n paf.Native, r io.Reader) (*transcript.Transcript, error) {
	if n.Harness == "" {
		return nil, fmt.Errorf("native %s history names no harness", n.Format)
	}
	h, err := Resolve(n.Harness)
	if err != nil {
		return nil, err
	}
	if h.Transcript == nil {
		return nil, fmt.Errorf("tclaude cannot read %s native history", h.Name)
	}
	return h.Transcript.Decode(r, n.SourceConvID)
}
