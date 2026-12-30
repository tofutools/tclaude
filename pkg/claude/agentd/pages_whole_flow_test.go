package agentd_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
)

// A static page behind a proxy that demands a login (stage_whole.go): the
// page's frame carries no cookie, so its address answers with the proxy's
// login, and the dashboard asks for the page in one piece instead.

type wholeOut struct {
	Hash string
	HTML string `json:"html"`
	Path string `json:"path"`
	Left []struct {
		Path string `json:"path"`
		Why  string `json:"why"`
	} `json:"left"`
}

func (o wholeOut) left() map[string]string {
	m := map[string]string{}
	for _, l := range o.Left {
		m[l.Path] = l.Why
	}
	return m
}

// writeSite writes files (name to content) under a new directory of the agent's.
func writeSite(t *testing.T, cwd, name string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(cwd, name)
	for f, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(f))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
	}
	return dir
}

func (e *pageEnv) whole(t *testing.T, id, query string) *httptest.ResponseRecorder {
	t.Helper()
	return e.dash(t, http.MethodGet, "/api/pages/"+id+"/whole"+query)
}

func (e *pageEnv) wholeOK(t *testing.T, id, query string) wholeOut {
	t.Helper()
	rec := e.whole(t, id, query)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "application/json", strings.Split(rec.Header().Get("Content-Type"), ";")[0], "never a document at the dashboard's origin")
	assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
	var out wholeOut
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	// The daemon's policy is ahead of the page's first byte.
	assert.True(t, strings.HasPrefix(out.HTML, `<!doctype html><meta charset="utf-8"><base href="https://page.invalid/`), "%.120s", out.HTML)
	return out
}

// dataFiles decodes every base64 data: address in s, by type.
func dataFiles(t *testing.T, s string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, m := range regexp.MustCompile(`data:([a-z0-9/+-]+)(?:;charset=utf-8)?;base64,([A-Za-z0-9+/=]*)`).FindAllStringSubmatch(s, -1) {
		b, err := base64.StdEncoding.DecodeString(m[2])
		require.NoError(t, err)
		out[m[1]] = append(out[m[1]], string(b))
	}
	return out
}

func TestPageBehindALoginProxyComesInOnePiece(t *testing.T) {
	e := newPageEnv(t)
	a := e.agent(t, "whole", true)
	site := writeSite(t, a.cwd, "site", map[string]string{
		"index.html":    `<!doctype html><html lang="sv"><head><link rel="stylesheet" href="css/a.css"><script src="js/a.js" defer></script></head><body class="k"><h1>hello</h1><img src="p.png" alt="a &amp; b"><a href="two.html">two</a></body></html>`,
		"css/a.css":     `@import "b.css"; body{background:url( "../p.png" )} /* url(x.png) */`,
		"css/b.css":     `h1{color:red}`,
		"js/a.js":       `document.title = "</script><script>alert(1)</script>"`,
		"p.png":         "PNGBYTES",
		"two.html":      `<p>the second page`,
		"dir/index.htm": "", "dir/index.html": "<p>in a directory",
	})
	p, rec := e.show(t, a, site, "site", "")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	// The proxy: no cookie, no way in.
	target, err := url.Parse(e.srv.URL)
	require.NoError(t, err)
	forward := httputil.NewSingleHostReverseProxy(target)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("login"); err != nil || c.Value != "yes" {
			http.Redirect(w, r, "https://team.login.example/", http.StatusFound)
			return
		}
		forward.ServeHTTP(w, r)
	}))
	t.Cleanup(proxy.Close)
	path := e.remoteURL(t, p.ID)
	t.Cleanup(agentd.SetDashboardBindHostForTest("0.0.0.0")) // reached by a name, as through a proxy
	const mark = "X-Tclaude-Page"

	// The frame's address, as the frame asks for it and as the dashboard does.
	ask := map[string]string{"Sec-Fetch-Dest": "empty", mark: "1"}
	for method, h := range map[string]map[string]string{http.MethodGet: iframe, http.MethodHead: ask} {
		res := remoteGet(t, proxy, method, remoteHost, path, h, nil)
		assert.Equal(t, http.StatusFound, res.StatusCode)
		assert.Empty(t, res.Header.Get(mark), "an answer without the mark is not the daemon's")
	}

	// With the login the page comes through, in one piece.
	res := remoteGet(t, proxy, http.MethodGet, remoteHost, "/api/pages/"+p.ID+"/whole", map[string]string{
		"Cookie": "login=yes; " + agentd.DashboardCookieNameForTest() + "=" + agentd.DashboardSessionCookieForTest(), "Origin": "http://" + remoteHost}, nil)
	require.Equal(t, http.StatusOK, res.StatusCode)
	var out wholeOut
	require.NoError(t, json.Unmarshal([]byte(readAll(t, res)), &out))
	assert.Equal(t, "/", out.Path)
	assert.Empty(t, out.Left)
	assert.Contains(t, out.HTML, "data-tclaude-probe", "marks, patches and eval need the probe")
	assert.Contains(t, out.HTML, `<h1>hello</h1>`)
	assert.Contains(t, out.HTML, `<body class="k">`)
	files := dataFiles(t, out.HTML)
	assert.Equal(t, []string{"PNGBYTES"}, files["image/png"])
	assert.Equal(t, []string{`document.title = "</script><script>alert(1)</script>"`}, files["text/javascript"])
	assert.NotContains(t, out.HTML, "alert(1)", "a file cannot end the tag it is in")
	require.Len(t, files["text/css"], 1)
	inner := dataFiles(t, files["text/css"][0])
	assert.Equal(t, []string{"h1{color:red}"}, inner["text/css"])
	assert.Equal(t, []string{"PNGBYTES"}, inner["image/png"])
	assert.Contains(t, files["text/css"][0], "/* url(x.png) */")

	assert.Contains(t, e.wholeOK(t, p.ID, "?path=/two.html").HTML, "the second page")
	dir := e.wholeOK(t, p.ID, "?path=/dir")
	assert.Equal(t, "/dir/", dir.Path, "links of a directory's page resolve in it")
	assert.Contains(t, dir.HTML, "in a directory")

	// One file, not a folder.
	one, rec := e.show(t, a, filepath.Join(site, "two.html"), "one", "")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Contains(t, e.wholeOK(t, one.ID, "").HTML, "the second page")
}

func TestPageInOnePieceNamesNoAddress(t *testing.T) {
	e := newPageEnv(t)
	a := e.agent(t, "wholecsp", true)
	utf16 := "\xff\xfe"
	for _, r := range `<!doctype html><p>åäö` {
		utf16 += string([]byte{byte(r), byte(r >> 8)})
	}
	site := writeSite(t, a.cwd, "site", map[string]string{
		"index.html": `<p>no head`, "script.html": `<!-- c --><script>1</script><!doctype html><html><head></head>`,
		"utf16.html": utf16,
		"own.html":   `<meta http-equiv="content-security-policy" content="default-src * 'self'"><base href="https://evil.example/"><img src="p.png">`,
		"p.png":      "PNG",
	})
	p, rec := e.show(t, a, site, "site", "")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	policy := regexp.MustCompile(`(?i)http-equiv="Content-Security-Policy" content="([^"]*)"`)
	for _, f := range []string{"index.html", "script.html", "utf16.html", "own.html"} {
		out := e.wholeOK(t, p.ID, "?path=/"+f)
		m := policy.FindAllStringSubmatch(out.HTML, -1)
		require.Len(t, m, 1, "%s: the daemon's policy alone", f)
		sources := cspSources(strings.ReplaceAll(m[0][1], "&#39;", "'"))
		for _, d := range []string{"default-src", "script-src", "style-src", "connect-src", "worker-src", "frame-src", "object-src", "base-uri", "form-action"} {
			require.Contains(t, sources, d, f)
			for _, s := range sources[d] {
				assert.Contains(t, []string{"data:", "blob:", "'unsafe-inline'", "'unsafe-eval'", "'none'"}, s, "%s %s", f, d)
			}
		}
		assert.Equal(t, 1, strings.Count(out.HTML, "<base"), "%s: the daemon's alone", f)
	}
	assert.Contains(t, e.wholeOK(t, p.ID, "?path=/utf16.html").HTML, "<p>åäö")
	assert.Equal(t, []string{"PNG"}, dataFiles(t, e.wholeOK(t, p.ID, "?path=/own.html").HTML)["image/png"])
}

func TestPageInOnePieceFollowsARefresh(t *testing.T) {
	e := newPageEnv(t)
	a := e.agent(t, "wholeon", true)
	require.NoError(t, os.WriteFile(filepath.Join(a.cwd, "secret.html"), []byte("SECRET"), 0o644))
	refresh := func(content string) string {
		return `<meta http-equiv="Refresh" content="` + content + `"><p>` + "START"
	}
	site := writeSite(t, a.cwd, "site", map[string]string{
		"index.html":             refresh("0; url=learn/start#team"),
		"learn/start/index.html": `<p>THERE<img src="p.png">`, "learn/start/p.png": "PNG",
		"quoted.html":   refresh("1, URL='learn/start/index.html'"),
		"bare.html":     refresh("0 learn/start/"),
		"later.html":    refresh("30; url=learn/start/"),
		"away.html":     refresh("0; url=https://example.com/x"),
		"again.html":    refresh("60"),
		"itself.html":   refresh("0; url="),
		"noscript.html": "<noscript>" + refresh("0; url=learn/start/") + "</noscript>",
		"round.html":    refresh("0; url=trip.html"), "trip.html": refresh("0; url=round.html"),
		"out.html":      refresh("0; url=../secret.html"),
		"none.html":     refresh("0; url=nowhere.html"),
		"download.html": refresh("0; url=report.pdf"), "report.pdf": "%PDF-1.4",
	})
	p, rec := e.show(t, a, site, "site", "")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	// At once, to a file of the page: that file comes, with its own.
	for _, f := range []string{"index.html", "quoted.html", "bare.html"} {
		out := e.wholeOK(t, p.ID, "?path=/"+f)
		assert.Contains(t, out.HTML, "THERE", f)
		assert.True(t, strings.HasPrefix(out.Path, "/learn/start/"), "%s: %s", f, out.Path)
		assert.Equal(t, []string{"PNG"}, dataFiles(t, out.HTML)["image/png"], f)
		assert.Equal(t, map[string]string{"index.html": "#team"}[f], out.Hash, f)
		assert.Empty(t, out.Left, f)
	}
	// Anything else that leads away stays out, and is named.
	for f, on := range map[string]string{"later.html": "/learn/start", "away.html": "https://example.com/x", "round.html": "/round.html",
		"out.html": "/secret.html", "none.html": "/nowhere.html", "download.html": "/report.pdf"} { // the last three can't be shown
		out := e.wholeOK(t, p.ID, "?path=/"+f)
		assert.Contains(t, out.HTML, "START", f)
		assert.NotContains(t, strings.ToLower(out.HTML), "refresh", f)
		assert.NotContains(t, out.HTML, "SECRET", f)
		require.Len(t, out.Left, 1, f)
		assert.Equal(t, on, out.Left[0].Path, f)
		assert.Equal(t, "onward", out.Left[0].Why, f)
	}
	for _, f := range []string{"again.html", "itself.html", "noscript.html"} { // leads nowhere, or is not in force
		out := e.wholeOK(t, p.ID, "?path=/"+f)
		assert.Contains(t, out.HTML, "Refresh", f)
		assert.Empty(t, out.Left, f)
	}
}

func TestPageInOnePieceStaysInItsFolder(t *testing.T) {
	e := newPageEnv(t)
	a := e.agent(t, "wholeout", true)
	require.NoError(t, os.WriteFile(filepath.Join(a.cwd, "secret.css"), []byte("SECRET"), 0o644))
	other, rec := e.show(t, a, writeSite(t, a.cwd, "other", map[string]string{"index.html": "OTHERPAGE", "o.css": "OTHERCSS"}), "other", "")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	otherPath := e.remoteURL(t, other.ID)
	site := writeSite(t, a.cwd, "site", map[string]string{
		"index.html": `<link rel=stylesheet href="../secret.css"><link rel=stylesheet href="/../secret.css"><link rel=stylesheet href="%2e%2e/secret.css">
			<link rel=stylesheet href="file:///etc/hosts"><link rel=stylesheet href="` + otherPath + `o.css"><img src=".hidden.png"><img src="link.png">
			<link rel=stylesheet href="round-a.css"><img src="big.png"><script type=module src="m.js"></script><script src="n.js"></script><iframe src="sub.html"></iframe>
			<img src="https://evil.example/x.png" srcset="p.png 1x, none.png 2x">`,
		"round-a.css": `@import url(round-b.css); .a{}`, "round-b.css": `@import 'round-a.css'; .b{} </style><script>x</script>`,
		".hidden.png": "HIDDEN", "p.png": "PNG", "sub.html": "SUB",
		"100% #1?.html": "ODDNAME", "m.js": `import { x } from './n.js'; import('/deep/o.js')`, "n.js": "NAMED",
		"big.png": strings.Repeat("x", 8<<20+1),
	})
	require.NoError(t, os.Symlink(filepath.Join(a.cwd, "secret.css"), filepath.Join(site, "link.png")))
	p, rec := e.show(t, a, site, "site", "")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	out := e.wholeOK(t, p.ID, "")
	all := out.HTML
	for range 4 { // through stylesheets in stylesheets
		for _, bodies := range dataFiles(t, all) {
			for _, b := range bodies {
				if len(b) < 1<<20 {
					all += b
				}
			}
		}
		if len(all) > 4<<20 {
			break
		}
	}
	for _, s := range []string{"SECRET", "OTHERCSS", "HIDDEN", "SUB"} {
		assert.NotContains(t, all, s)
	}
	assert.Contains(t, all, "NAMED", "a file that a module imports still comes when the page names it")
	assert.Contains(t, e.wholeOK(t, p.ID, "?path="+url.QueryEscape("/100% #1?.html")).HTML, "ODDNAME")
	assert.Contains(t, all, ".a{}")
	assert.Contains(t, all, ".b{}")
	assert.NotContains(t, out.HTML, "<script>x</script>")
	left := out.left()
	assert.Equal(t, "missing", left["/secret.css"])
	assert.Equal(t, "missing", left["/link.png"])
	assert.Equal(t, "missing", left["/none.png"])
	assert.Equal(t, "too_big", left["/big.png"])
	assert.Equal(t, "module", left["/n.js"])
	assert.Equal(t, "module", left["/deep/o.js"])
	assert.Equal(t, "frame", left["/sub.html"])

	for _, q := range []string{"?path=/../secret.css", "?path=/.hidden.png", "?path=/none.html"} {
		assert.Equal(t, http.StatusNotFound, e.whole(t, p.ID, q).Code, q)
	}
	for _, q := range []string{"?path=https://evil.example/", "?path=//evil.example/x", "?path=index.html", "?path=/" + strings.Repeat("a", 3000)} {
		assert.Equal(t, http.StatusBadRequest, e.whole(t, p.ID, q).Code, q)
	}
	assert.Equal(t, http.StatusUnsupportedMediaType, e.whole(t, p.ID, "?path=/p.png").Code)
}

func TestPageInOnePieceHasLimits(t *testing.T) {
	e := newPageEnv(t)
	a := e.agent(t, "wholelimit", true)
	files := map[string]string{
		"index.html": strings.Repeat(`<img src="seven.png">`, 10),
		"many.html":  strings.Repeat(`<img src="p.png">`, 401) + `<img src="last.png">`,
		"long.html":  strings.Repeat("x", 4<<20+1),
		"chain.html": `<link rel=stylesheet href="c0.css">`,
		"seven.png":  strings.Repeat("x", 7<<20), "p.png": "P", "last.png": "L",
	}
	for i := range 12 { // each imports the next twice: 2^12 copies without a limit
		n := strconv.Itoa(i + 1)
		files["c"+strconv.Itoa(i)+".css"] = `@import "c` + n + `.css"; @import "c` + n + `.css";`
	}
	p, rec := e.show(t, a, writeSite(t, a.cwd, "site", files), "site", "")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	out := e.wholeOK(t, p.ID, "")
	assert.Equal(t, 2, strings.Count(out.HTML, "data:image/png"), "24 MB holds two of seven, as base64")
	assert.Equal(t, "limit", out.left()["/seven.png"])
	out = e.wholeOK(t, p.ID, "?path=/many.html")
	assert.Equal(t, 400, strings.Count(out.HTML, "data:image/png"))
	assert.Equal(t, "limit", out.left()["/last.png"])
	assert.Less(t, len(e.wholeOK(t, p.ID, "?path=/chain.html").HTML), 24<<20)
	rec = e.whole(t, p.ID, "?path=/long.html")
	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
	assert.Contains(t, rec.Body.String(), "4 MB")
}

func TestPageInOnePieceIsForTheOperatorAlone(t *testing.T) {
	e := newPageEnv(t)
	a := e.agent(t, "wholeauth", true)
	p, rec := e.show(t, a, staticSite(t, a.cwd), "site", "")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	path := "/api/pages/" + p.ID + "/whole"

	// The page's own frame, with and without the dashboard's cookie.
	strict := httptest.NewServer(agentd.BuildStrictPopupHandlerForTest())
	t.Cleanup(strict.Close)
	session := agentd.DashboardCookieNameForTest() + "=" + agentd.DashboardSessionCookieForTest()
	for _, h := range []map[string]string{
		{"Origin": "null", "Sec-Fetch-Dest": "empty"}, {"Origin": "null", "Cookie": session}, {"Sec-Fetch-Dest": "iframe"}, {},
	} {
		res := remoteGet(t, strict, http.MethodGet, remoteHost, path, h, nil)
		assert.Equal(t, http.StatusForbidden, res.StatusCode, "%v", h)
	}
	// An agent, on its own socket.
	assert.GreaterOrEqual(t, e.call(t, a, http.MethodGet, path, nil).Code, 400)

	// A dev server's page, and one that is not there.
	dev, rec := e.show(t, a, ":"+strconv.Itoa(devServer(t, "x")), "dev", "")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, http.StatusConflict, e.whole(t, dev.ID, "").Code)
	assert.Equal(t, http.StatusNotFound, e.whole(t, "pg_0000000000000000", "").Code)
}

// A page cannot make the daemon work without end, whatever it names: a very
// long base with many addresses, or one large script named again and again.
func TestPageInOnePieceCostsLittle(t *testing.T) {
	e := newPageEnv(t)
	a := e.agent(t, "wholecost", true)
	site := writeSite(t, a.cwd, "site", map[string]string{
		"index.html": `<base href="/` + strings.Repeat("a", 1<<20) + `/">` + strings.Repeat("<img src=a>", 200_000),
		"many.html":  strings.Repeat(`<img src="n?x">`, 200_000),
		"big.html":   strings.Repeat(`<script src="a.js"></script><link rel=stylesheet href="a.css">`, 400),
		"a.js":       strings.Repeat("import x ", 7<<20/9), "a.css": strings.Repeat("a{b:url(x)}", 7<<20/11),
	})
	p, rec := e.show(t, a, site, "site", "")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	for _, f := range []string{"index.html", "many.html", "big.html"} {
		reads := agentd.CountStaticReadsForTest(t, p.ID)
		e.wholeOK(t, p.ID, "?path=/"+f)
		assert.LessOrEqual(t, reads(), int64(60<<20), "%s: bytes read", f)
	}
}

// A file that is too big is left out unread: small files after it still come.
func TestPageInOnePieceKeepsSmallFilesAfterLargeOnes(t *testing.T) {
	e := newPageEnv(t)
	a := e.agent(t, "wholelarge", true)
	files := map[string]string{"app.js": "SMALL"}
	for i := range 7 {
		files["v"+strconv.Itoa(i)+".mp4"] = strings.Repeat("x", 9<<20)
		files["index.html"] += `<video src="v` + strconv.Itoa(i) + `.mp4"></video>`
	}
	files["index.html"] += `<script src="app.js"></script>`
	p, rec := e.show(t, a, writeSite(t, a.cwd, "site", files), "site", "")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	out := e.wholeOK(t, p.ID, "")
	assert.Equal(t, []string{"SMALL"}, dataFiles(t, out.HTML)["text/javascript"])
	assert.Equal(t, "too_big", out.left()["/v6.mp4"])
	assert.NotContains(t, out.left(), "/app.js")
}

// The question whether the page's address reaches the daemon is the daemon's
// to answer: a dev server that redirects its start is not taken for a login.
func TestPageAddressQuestionIsAnsweredByTheDaemon(t *testing.T) {
	e := newPageEnv(t)
	a := e.agent(t, "wholeask", true)
	asked := 0
	dev := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			asked++
		}
		http.Redirect(w, r, "/app", http.StatusFound)
	}))
	t.Cleanup(dev.Close)
	u, err := url.Parse(dev.URL)
	require.NoError(t, err)
	p, rec := e.show(t, a, ":"+u.Port(), "app", "")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	asked = 0
	const mark = "X-Tclaude-Page"
	res := remoteGet(t, e.srv, http.MethodHead, remoteHost, e.remoteURL(t, p.ID), map[string]string{"Sec-Fetch-Dest": "empty", mark: "1"}, nil)
	assert.Equal(t, http.StatusNoContent, res.StatusCode)
	assert.Equal(t, "1", res.Header.Get(mark))
	assert.Zero(t, asked, "the page's source is not asked")
	res = remoteGet(t, e.srv, http.MethodGet, remoteHost, e.remoteURL(t, p.ID), iframe, nil)
	assert.Empty(t, res.Header.Get(mark), "a page's own answers are as before")
}
