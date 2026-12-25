package transcript

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestClassifyUserText_ChatPosts(t *testing.T) {
	for text, want := range map[string]struct {
		origin Origin
		author string
	}{
		"[system: new chat post #9 from ann (agt_x) in ch:a/main; thread: po_1] hi":        {OriginPeer, "ann"},
		"[system: 2 new chat posts #9 from agt_x in ch:a/main; thread: po_1] hi":           {OriginPeer, "agt_x"},
		"[system: new chat post #9 from the human operator in ch:a/main; thread: po_1] hi": {OriginHuman, ""},
	} {
		origin, author := ClassifyUserText(text)
		assert.Equal(t, want.origin, origin, text)
		assert.Equal(t, want.author, author, text)
	}
}
