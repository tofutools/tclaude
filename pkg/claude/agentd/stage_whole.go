package agentd

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode/utf16"

	"golang.org/x/net/html"
)

// A static page in one piece, for a dashboard behind a login of
// its own (Cloudflare Access, oauth2-proxy, ...). The page's frame is
// credentialless and sandboxed, so its requests carry no cookie, and such a
// proxy answers them with its login page instead of /p/<remote token>/.
//
// The dashboard then asks for the page itself, with its own session: GET
// /api/pages/{id}/whole. The daemon reads the document through the page's
// static source, puts the files it names inside it as data: addresses, and
// answers JSON (never a document that a browser would render at the dashboard's
// origin). The dashboard gives the text to the same frame as srcdoc.
//
// The frame's sandbox stays what it was, so the page's origin is opaque and no
// request of its own carries a cookie. wholePageCSP adds that nothing in it
// loads from any address. The daemon writes that policy, ahead of the first
// byte of the page's.

// wholePageCSP is the policy of a page in one piece: what it needs is inside
// it, so no directive names an address. ('self' would not mean the page: a
// srcdoc frame's addresses are the dashboard's.)
const wholePageCSP = "default-src data: blob:; script-src data: blob: 'unsafe-inline' 'unsafe-eval'; " +
	"style-src data: blob: 'unsafe-inline'; connect-src data: blob:; worker-src data: blob:; frame-src 'none'; " +
	"object-src 'none'; base-uri 'none'; form-action 'none'"

// The limits of a page in one piece. A file over them is left out, and named
// in the answer; a document over them is refused.
const (
	wholeMaxDocument = 4 << 20
	wholeMaxFile     = 8 << 20
	// Everything put into the document, counted as often as it is put in and
	// as long as it is there (base64).
	wholeMaxTotal = 24 << 20
	wholeMaxFiles = 400
	wholeMaxDepth = 8 // stylesheets that import each other
	wholeMaxLeft  = 50
)

// stagePageMark is on every answer of a page's remote path, so that the
// dashboard can tell it from the answer of something in front of it.
const stagePageMark = "X-Tclaude-Page"

// wholeSlots bounds how many pages are put together at once.
var wholeSlots = make(chan struct{}, 4)

type wholeLeft struct {
	Path string `json:"path"`
	Why  string `json:"why"`
}

type wholePage struct {
	HTML string `json:"html"`
	// Path is the document's path in the page, for its links and views.
	Path string      `json:"path"`
	Left []wholeLeft `json:"left"`
}

type wholeError struct {
	status    int
	code, msg string
}

func (e *wholeError) Error() string { return e.msg }

// GET /api/pages/{id}/whole?path=/... — a static page's document with its
// files inside it, for a dashboard whose frame cannot load the page's address.
func handleDashboardPageWhole(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	livePages.mu.Lock()
	p := livePages.byID[r.PathValue("id")]
	var stage *stagePage
	start := "/"
	if p != nil {
		stage, start = p.stage, p.path
	}
	livePages.mu.Unlock()
	if stage == nil {
		writeError(w, http.StatusNotFound, "not_found", "no such page")
		return
	}
	up := stage.transport()
	if !stage.static.Load() || up == nil || stage.otherHostsAllowed() {
		writeError(w, http.StatusConflict, "not_static", "only a page of files can be sent in one piece")
		return
	}
	if q := r.URL.Query().Get("path"); q != "" {
		start = q
	}
	u, err := url.Parse(start)
	if err != nil || u.Scheme != "" || u.Host != "" || !strings.HasPrefix(u.Path, "/") || strings.ContainsRune(u.Path, 0) {
		writeError(w, http.StatusBadRequest, "bad_path", "not a path of this page")
		return
	}
	select {
	case wholeSlots <- struct{}{}:
		defer func() { <-wholeSlots }()
	case <-r.Context().Done():
		return
	}
	out, err := buildWholePage(r.Context(), up, u.Path)
	var we *wholeError
	if errors.As(err, &we) {
		writeError(w, we.status, we.code, we.msg)
		return
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, "unreadable", "the page's files could not be read")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// wholeBuilder puts one document together.
type wholeBuilder struct {
	ctx   context.Context
	up    http.RoundTripper
	files int
	total int
	left  []wholeLeft
	named map[string]bool
}

func buildWholePage(ctx context.Context, up http.RoundTripper, start string) (*wholePage, error) {
	b := &wholeBuilder{ctx: ctx, up: up, left: []wholeLeft{}, named: map[string]bool{}}
	// It is the operator's frame loading a document (see serveStagePage).
	doc, ctype, at, err := b.read(context.WithValue(ctx, stageFrameLoadKey{}, true), start, wholeMaxDocument)
	switch {
	case errors.Is(err, errWholeTooBig):
		return nil, &wholeError{http.StatusRequestEntityTooLarge, "too_big", "this page is larger than the 4 MB that can be sent in one piece"}
	case err != nil:
		return nil, err
	}
	if !strings.HasPrefix(ctype, "text/html") {
		return nil, &wholeError{http.StatusUnsupportedMediaType, "not_html", "this file is not a web page"}
	}
	body := b.document([]byte(wholeText(doc)), at)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var out bytes.Buffer
	out.Grow(len(body) + len(stageProbeTag) + 1024)
	// Ours first. A second doctype, <html> or <head> in the page is taken by
	// the parser as it takes any late one: the attributes of <html> and
	// <body> still count, and the page's head goes on in this one.
	out.WriteString(`<!doctype html><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="` + html.EscapeString(wholePageCSP) + `">`)
	out.Write(stageProbeTag)
	out.Write(body)
	return &wholePage{HTML: out.String(), Path: at, Left: b.left}, nil
}

// wholeText decodes a text file as the stage serves it: UTF-8, unless a byte
// order mark says UTF-16.
func wholeText(b []byte) string {
	big := bytes.HasPrefix(b, []byte{0xfe, 0xff})
	if big || bytes.HasPrefix(b, []byte{0xff, 0xfe}) {
		u := make([]uint16, 0, len(b)/2)
		for i := 2; i+1 < len(b); i += 2 {
			if big {
				u = append(u, uint16(b[i])<<8|uint16(b[i+1]))
			} else {
				u = append(u, uint16(b[i+1])<<8|uint16(b[i]))
			}
		}
		return string(utf16.Decode(u))
	}
	return strings.ToValidUTF8(string(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))), "\uFFFD")
}

var (
	errWholeTooBig  = errors.New("too big")
	errWholeMissing = errors.New("missing")
)

// read reads a path of the page through its source, which holds the rules on
// what may be served, and answers the path it ended at.
func (b *wholeBuilder) read(ctx context.Context, p string, limit int64) (body []byte, ctype, at string, err error) {
	for range 3 {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://stage-upstream.invalid/", nil)
		if err != nil {
			return nil, "", "", err
		}
		req.URL.Path = p
		res, err := b.up.RoundTrip(req)
		if err != nil {
			return nil, "", "", err
		}
		switch res.StatusCode {
		case http.StatusOK:
			body, err = io.ReadAll(io.LimitReader(res.Body, limit+1))
			_ = res.Body.Close()
			if err != nil {
				return nil, "", "", err
			}
			if int64(len(body)) > limit {
				return nil, "", "", errWholeTooBig
			}
			return body, res.Header.Get("Content-Type"), p, nil
		case http.StatusMovedPermanently: // a directory without its slash
			_ = res.Body.Close()
			p += "/"
		case http.StatusServiceUnavailable:
			msg, _ := io.ReadAll(io.LimitReader(res.Body, 500))
			_ = res.Body.Close()
			return nil, "", "", &wholeError{http.StatusServiceUnavailable, "unreachable", strings.TrimSpace(string(msg))}
		default:
			_ = res.Body.Close()
			return nil, "", "", &wholeError{http.StatusNotFound, "no_file", "this page has no such file"}
		}
	}
	return nil, "", "", errWholeMissing
}

// leave names a file that is not in the document.
func (b *wholeBuilder) leave(p, why string) {
	if len(p) > 300 {
		p = strings.ToValidUTF8(p[:300], "") + "…"
	}
	if b.named[p] || len(b.left) >= wholeMaxLeft {
		return
	}
	b.named[p] = true
	b.left = append(b.left, wholeLeft{Path: p, Why: why})
}

// resolveIn resolves an address in the page against the path it stands in. ok
// is false for one that is not a file of the page: another host's, a data:
// address, a bare #fragment.
func resolveIn(ref, base string) (p, fragment string, ok bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" || ref[0] == '#' {
		return "", "", false
	}
	u, err := url.Parse(ref)
	if err != nil || u.Scheme != "" || u.Host != "" || u.Opaque != "" || u.Path == "" {
		return "", "", false
	}
	p = u.Path
	if !strings.HasPrefix(p, "/") {
		p = path.Dir(base+"x") + "/" + p // base's directory: "/a/" and "/a/b.html" give "/a"
	}
	if u.EscapedFragment() != "" {
		fragment = "#" + u.EscapedFragment()
	}
	return path.Clean("/" + p), fragment, true
}

// inline answers the data: address of a file the page names, or "" when it
// stays out. stack holds the stylesheets being read, outermost first.
func (b *wholeBuilder) inline(ref, base string, stack []string) string {
	p, fragment, ok := resolveIn(ref, base)
	if !ok || b.ctx.Err() != nil {
		return ""
	}
	if b.files >= wholeMaxFiles || b.total >= wholeMaxTotal {
		b.leave(p, "limit")
		return ""
	}
	b.files++
	body, ctype, _, err := b.read(b.ctx, p, wholeMaxFile)
	if errors.Is(err, errWholeTooBig) {
		b.leave(p, "too_big")
		return ""
	}
	if err != nil {
		b.leave(p, "missing")
		return ""
	}
	kind, _, _ := strings.Cut(ctype, ";")
	switch kind {
	case "text/css":
		for _, up := range stack {
			if up == p { // imports itself, by any way round
				return "data:text/css,"
			}
		}
		if len(stack) >= wholeMaxDepth {
			b.leave(p, "limit")
			return ""
		}
		body = []byte(b.css(wholeText(body), p, append(append([]string{}, stack...), p)))
		ctype = "text/css;charset=utf-8"
	case "text/javascript":
		text := wholeText(body)
		b.imports(text, p)
		body, ctype = []byte(text), "text/javascript;charset=utf-8"
	default:
		ctype = kind
	}
	size := base64.StdEncoding.EncodedLen(len(body))
	if b.total+size > wholeMaxTotal {
		b.leave(p, "limit")
		return ""
	}
	b.total += size
	return "data:" + ctype + ";base64," + base64.StdEncoding.EncodeToString(body) + fragment
}

// wholeImport finds a module's imports of other files, which a script in a
// data: address cannot reach. It only names them.
var wholeImport = regexp.MustCompile(`(?:\bfrom|\bimport)\s*\(?\s*["'](\.{0,2}/[^"'\n]{1,300})["']`)

func (b *wholeBuilder) imports(js, base string) {
	for _, m := range wholeImport.FindAllStringSubmatch(js, 20) {
		if p, _, ok := resolveIn(m[1], base); ok {
			b.leave(p, "module")
		}
	}
}

// document rewrites the page's own bytes: only a tag that names a file, a
// <style> and a tag the frame cannot use change.
func (b *wholeBuilder) document(doc []byte, at string) []byte {
	var out bytes.Buffer
	base := at
	baseSeen, inStyle, inScript := false, false, false
	z := html.NewTokenizer(bytes.NewReader(doc))
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			out.Write(z.Raw()) // what an unfinished tag left behind
			return out.Bytes()
		}
		raw := append([]byte(nil), z.Raw()...)
		switch tt {
		case html.TextToken:
			switch {
			case inStyle:
				out.WriteString(b.css(string(raw), base, nil))
			default:
				if inScript {
					b.imports(string(raw), base)
				}
				out.Write(raw)
			}
			continue
		case html.StartTagToken, html.SelfClosingTagToken:
		default:
			inStyle, inScript = false, false
			out.Write(raw)
			continue
		}
		tok := z.Token()
		inStyle = tok.Data == "style" && tt == html.StartTagToken
		inScript = tok.Data == "script" && tt == html.StartTagToken
		if tok.Data == "base" {
			// The policy refuses a <base>; the files are found by it here.
			if href, ok := wholeAttr(tok, "href"); ok && !baseSeen {
				baseSeen = true
				if p, _, ok := resolveIn(href, at); ok {
					if strings.HasSuffix(href, "/") && p != "/" {
						p += "/"
					}
					base = p
				}
			}
			continue
		}
		if tok.Data == "meta" {
			// A policy of the page's own names addresses ('self'), and its
			// files are not at one here. The daemon's allows none at all.
			if v, _ := wholeAttr(tok, "http-equiv"); strings.EqualFold(strings.TrimSpace(v), "content-security-policy") {
				continue
			}
		}
		if b.tag(&tok, base) {
			out.WriteString(tok.String())
		} else {
			out.Write(raw)
		}
	}
}

func wholeAttr(t html.Token, name string) (string, bool) {
	for _, a := range t.Attr {
		if a.Key == name {
			return a.Val, true
		}
	}
	return "", false
}

// tag puts the files a tag names inside it, and says whether it changed.
func (b *wholeBuilder) tag(t *html.Token, base string) bool {
	changed := false
	rel, _ := wholeAttr(*t, "rel")
	sheet := false
	for _, r := range strings.Fields(strings.ToLower(rel)) {
		sheet = sheet || r == "stylesheet"
	}
	for i := range t.Attr {
		a := &t.Attr[i]
		file := false
		switch a.Key {
		case "style":
			if v := b.css(a.Val, base, nil); v != a.Val {
				a.Val, changed = v, true
			}
			continue
		case "srcset":
			if t.Data == "img" || t.Data == "source" {
				if v := b.srcset(a.Val, base); v != a.Val {
					a.Val, changed = v, true
				}
			}
			continue
		case "src":
			switch t.Data {
			case "img", "script", "source", "video", "audio", "track", "input":
				file = true
			case "iframe":
				if p, _, ok := resolveIn(a.Val, base); ok {
					b.leave(p, "frame")
				}
			}
		case "poster":
			file = t.Data == "video"
		case "href", "xlink:href":
			file = (t.Data == "link" && sheet) || t.Data == "image"
		}
		if !file {
			continue
		}
		if v := b.inline(a.Val, base, nil); v != "" {
			a.Val, changed = v, true
		}
	}
	if changed {
		// The file as it is here is not the one a hash was made of.
		kept := t.Attr[:0]
		for _, a := range t.Attr {
			if a.Key != "integrity" {
				kept = append(kept, a)
			}
		}
		t.Attr = kept
	}
	return changed
}

// srcset rewrites a list of "address width, address width". An entry whose
// file stays out is dropped, so the browser picks another.
func (b *wholeBuilder) srcset(v, base string) string {
	if strings.Contains(v, "data:") {
		return v
	}
	var out []string
	for part := range strings.SplitSeq(v, ",") {
		f := strings.Fields(part)
		if len(f) == 0 {
			continue
		}
		if d := b.inline(f[0], base, nil); d != "" {
			f[0] = d
			out = append(out, strings.Join(f, " "))
		}
	}
	return strings.Join(out, ", ")
}

// css rewrites the url()s and @imports of a stylesheet that stands at base.
func (b *wholeBuilder) css(s, base string, stack []string) string {
	var out strings.Builder
	importing := false
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '/' && strings.HasPrefix(s[i:], "/*"):
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				out.WriteString(s[i:])
				return out.String()
			}
			out.WriteString(s[i : i+2+end+2])
			i += 2 + end + 2
		case c == '"' || c == '\'':
			end := cssStringEnd(s, i)
			lit := s[i:end]
			if importing {
				importing = false
				if d := b.inline(cssUnquote(lit), base, cssStack(stack, base)); d != "" {
					lit = `"` + d + `"`
				}
			}
			out.WriteString(lit)
			i = end
		case c == '@' && len(s) >= i+7 && strings.EqualFold(s[i:i+7], "@import"):
			importing = true
			out.WriteString(s[i : i+7])
			i += 7
		case (c == 'u' || c == 'U') && len(s) >= i+4 && strings.EqualFold(s[i:i+4], "url(") && (i == 0 || !cssNameByte(s[i-1])):
			j := i + 4
			for j < len(s) && strings.IndexByte(" \t\r\n\f", s[j]) >= 0 {
				j++
			}
			var ref string
			end := j
			if j < len(s) && (s[j] == '"' || s[j] == '\'') {
				end = cssStringEnd(s, j)
				ref = cssUnquote(s[j:end])
			}
			closing := strings.IndexByte(s[end:], ')')
			if closing < 0 {
				out.WriteString(s[i:])
				return out.String()
			}
			if end == j {
				ref = strings.TrimSpace(s[j : j+closing])
			}
			end += closing + 1
			var st []string
			if importing {
				st = cssStack(stack, base)
			}
			importing = false
			if d := b.inline(ref, base, st); d != "" {
				out.WriteString(`url("` + d + `")`)
			} else {
				out.WriteString(s[i:end])
			}
			i = end
		default:
			if c == ';' || c == '{' {
				importing = false
			}
			out.WriteByte(c)
			i++
		}
	}
	return out.String()
}

// cssStack is the stylesheets being read: base itself, for one in the page.
func cssStack(stack []string, base string) []string {
	if len(stack) == 0 {
		return []string{base}
	}
	return stack
}

func cssNameByte(c byte) bool {
	return c == '-' || c == '_' || c >= 0x80 || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// cssStringEnd is the index after the string that starts at i (at a newline,
// which ends a broken one).
func cssStringEnd(s string, i int) int {
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case s[i]:
			return j + 1
		case '\n':
			return j
		}
	}
	return len(s)
}

func cssUnquote(lit string) string {
	if len(lit) < 2 || lit[len(lit)-1] != lit[0] {
		return ""
	}
	return lit[1 : len(lit)-1]
}
