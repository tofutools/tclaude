package agentd

import "net/http"

// passOn writes an answer that an inner handler gave, with its headers.
func passOn(w http.ResponseWriter, header http.Header, status int, body []byte) {
	for key, values := range header {
		w.Header()[key] = append([]string(nil), values...)
	}
	writePassedOn(w, header.Get("Content-Type"), status, body)
}

// writePassedOn writes the body of such an answer as what the inner handler
// said it is. One that it said nothing about is plain text: nobody has to
// guess, and it is never taken for a page.
func writePassedOn(w http.ResponseWriter, contentType string, status int, body []byte) {
	if len(body) == 0 {
		w.WriteHeader(status)
		return
	}
	if contentType == "" {
		contentType = "text/plain; charset=utf-8"
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(status)
	_, _ = w.Write(body)
}
