package agentd

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPassOnKeepsAnAnswerAndSaysWhatItIs(t *testing.T) {
	pass := func(header http.Header, status int, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		passOn(w, header, status, []byte(body))
		return w
	}
	w := pass(http.Header{"Content-Type": {"image/png"}, "X-One": {"a", "b"}}, http.StatusConflict, "png")
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Equal(t, "image/png", w.Header().Get("Content-Type"))
	assert.Equal(t, []string{"a", "b"}, w.Header().Values("X-One"))
	assert.Equal(t, "png", w.Body.String())

	assert.Equal(t, "text/plain; charset=utf-8", pass(nil, http.StatusOK, "<b>x</b>").Header().Get("Content-Type"))
	assert.Empty(t, pass(nil, http.StatusNoContent, "").Header(), "one without a body has nothing to say")
}
