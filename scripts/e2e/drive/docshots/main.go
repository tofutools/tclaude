// docshots captures the dashboard images in README.md and docs/ from the
// manifest at scripts/docs/shots.json. Run it through scripts/docs/screenshots.sh,
// which builds the seeded server (TestDocShotsServe in pkg/claude/agentd) and
// isolates HOME. A shot whose page, tab or target is missing fails the whole run,
// and nothing is installed, so a renamed tab cannot produce a wrong image quietly.
package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html"
	"image"
	"image/png"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
)

// stepTimeout bounds one step. A wait that never matches is a failed shot.
const stepTimeout = 8 * time.Second

// changedShare is the share of pixels that must differ before a new image
// replaces the installed one, so font-rendering noise causes no diff.
const changedShare = 0.0005

// cleanups stops Chrome and the server on every exit path, including a signal:
// Chrome runs in its own process group, so Ctrl-C alone would orphan it.
var cleanups, serverCleanup cleanupList

type cleanupList struct {
	mu  sync.Mutex
	fns []func()
}

func (c *cleanupList) add(fn func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fns = append(c.fns, fn)
}

func (c *cleanupList) run() {
	c.mu.Lock()
	fns := c.fns
	c.fns = nil
	c.mu.Unlock()
	for _, fn := range slices.Backward(fns) {
		fn()
	}
}

// Step is one setup action. Exactly one verb field is set; Text narrows the
// verb's CSS selector to elements containing that text.
type Step struct {
	Click  string `json:"click,omitempty"`
	Wait   string `json:"wait,omitempty"`
	Fill   string `json:"fill,omitempty"`
	Check  string `json:"check,omitempty"`
	Scroll string `json:"scroll,omitempty"`
	Hide   string `json:"hide,omitempty"`
	Remove string `json:"remove,omitempty"`
	Open   string `json:"open,omitempty"`
	Eval   string `json:"eval,omitempty"`
	Text   string `json:"text,omitempty"`
	Value  string `json:"value,omitempty"`
}

// Shot is one image in the manifest.
type Shot struct {
	Name    string `json:"name"`
	Fixture string `json:"fixture"`
	Page    string `json:"page"`
	Tab     string `json:"tab"`
	Target  string `json:"target"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Steps   []Step `json:"steps"`
	// Clip is a CSS selector: the image has that element alone, not the page.
	Clip string `json:"clip"`
	// Phone shows the page as a phone does.
	Phone bool `json:"phone"`
	// Walk makes it a walk-through instead of one image: Target is then a
	// folder with a picture per frame and walk.json, which walk.js in
	// docs/theme/docs plays.
	Walk []Frame `json:"walk"`
}

// Frame is one screen of a walk. The reader does At there: writes Value into it,
// or clicks it. A frame without At only shows how it looks.
type Frame struct {
	Steps  []Step `json:"steps"` // before the picture, and not shown
	Say    string `json:"say"`
	At     string `json:"at"`
	Text   string `json:"text"` // narrows At, as in Step
	Value  string `json:"value"`
	To     string `json:"to"`     // At is dragged there
	Before bool   `json:"before"` // aim above the midpoint to insert before a row
	Copy   bool   `json:"copy"`   // hold Ctrl during a drag to clone
	Dialog bool   `json:"dialog"` // one should read the dialog around At first, so it is shown whole
	Look   string `json:"look"`   // what to show on a narrow screen when there's nothing to do; Text narrows it too
}

type manifest struct {
	// FrozenTime is the instant both the seeded server and the browser see.
	FrozenTime string `json:"frozenTime"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	// CSS applies to every shot, for chrome that only reflects the fake host.
	CSS   string `json:"css"`
	Shots []Shot `json:"shots"`
}

// initScript freezes everything that would differ between two runs, before any
// dashboard module runs.
func initScript(frozenTime string) string {
	return `(() => {
  const T = Date.parse(` + strconv.Quote(frozenTime) + `), Real = Date;
  class Frozen extends Real {
    constructor(...a) { if (a.length) super(...a); else super(T); }
    static now() { return T; }
  }
  window.Date = Frozen;
  let s = 0x7c1a0de5;
  Math.random = () => {
    s = s + 0x6D2B79F5 | 0;
    let t = Math.imul(s ^ s >>> 15, 1 | s);
    t = t + Math.imul(t ^ t >>> 7, 61 | t) ^ t;
    return ((t ^ t >>> 14) >>> 0) / 4294967296;
  };
  const realFetch = window.fetch;
  window.__docshotsHold = false;
  window.fetch = (...a) => window.__docshotsHold ? new Promise(() => {}) : realFetch(...a);
  const style = () => {
    const el = document.createElement('style');
    el.textContent = ` + "`" + `
      @font-face { font-family: ui-sans-serif; src: local("Noto Sans Regular"), local("NotoSans-Regular"), local("Noto Sans"); font-weight: 400; }
      @font-face { font-family: ui-sans-serif; src: local("Noto Sans Bold"), local("NotoSans-Bold"); font-weight: 700; }
      @font-face { font-family: ui-monospace; src: local("DejaVu Sans Mono"), local("DejaVuSansMono"); font-weight: 400; }
      @font-face { font-family: ui-monospace; src: local("DejaVu Sans Mono Bold"), local("DejaVuSansMono-Bold"); font-weight: 700; }
      *, *::before, *::after { animation: none !important; transition: none !important; caret-color: transparent !important; }
    ` + "`" + `;
    document.documentElement.appendChild(el);
  };
  if (document.documentElement) style();
  else new MutationObserver((_, o) => { if (document.documentElement) { o.disconnect(); style(); } }).observe(document, {childList: true});
})();`
}

// helpers is evaluated into each page. find returns the first match by CSS
// selector and optional text.
const helpers = `window.__find = (sel, text) => Array.from(document.querySelectorAll(sel))
  .find(e => !text || e.textContent.includes(text));
window.__scrub = () => [document.body.innerText,
  ...Array.from(document.querySelectorAll('input, textarea')).map(e => e.value || e.placeholder || '')].join('\n');`

func main() {
	manifestPath := flag.String("manifest", "scripts/docs/shots.json", "shot manifest")
	root := flag.String("root", ".", "repository root; manifest targets are relative to it")
	serverBin := flag.String("server", "", "compiled pkg/claude/agentd test binary")
	serverDir := flag.String("server-dir", "pkg/claude/agentd", "directory to run the server binary in")
	out := flag.String("out", "docshots-out", "output directory")
	only := flag.String("only", "", "regexp of shot names to capture")
	install := flag.Bool("install", false, "copy changed images onto their targets")
	overlay := flag.String("write-overlay", "", "write a go build overlay freezing time.Now into this directory, then exit")
	flag.Parse()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-signals
		serverCleanup.run()
		cleanups.run()
		os.Exit(130)
	}()
	if *overlay != "" {
		if err := writeOverlay(*manifestPath, *root, *overlay); err != nil {
			fmt.Fprintln(os.Stderr, "docshots:", err)
			os.Exit(1)
		}
		return
	}
	if err := run(*manifestPath, *root, *serverBin, *serverDir, *out, *only, *install); err != nil {
		fmt.Fprintln(os.Stderr, "docshots:", err)
		os.Exit(1)
	}
}

func loadManifest(path string) (manifest, error) {
	var m manifest
	raw, err := os.ReadFile(path)
	if err != nil {
		return m, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return m, fmt.Errorf("%s: %w", path, err)
	}
	for _, s := range m.Shots {
		// A walk replaces its whole folder.
		if len(s.Walk) > 0 && (s.Name == "" || filepath.Dir(filepath.Clean(s.Target)) != "docs/assets/walks") {
			return m, fmt.Errorf("%s: the walk %q needs a name, and a target in docs/assets/walks", path, s.Name)
		}
	}
	return m, nil
}

// writeOverlay patches copies of the two sources of run-to-run drift the seeded
// server cannot avoid. The wall clock of time.Now stands still at the manifest's
// frozenTime; its monotonic reading stays real, so time.Since, timeouts and timers
// behave normally. Agent ids come from a fixed sequence instead of crypto/rand.
// Only the server binary is built with it (`go test -c -overlay`), so no shipped
// code changes. A source that moved fails here rather than drifting quietly.
func writeOverlay(manifestPath, root, dir string) error {
	m, err := loadManifest(manifestPath)
	if err != nil {
		return err
	}
	at, err := time.Parse(time.RFC3339, m.FrozenTime)
	if err != nil {
		return err
	}
	goroot, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		return err
	}
	replace := map[string]string{}
	for _, patch := range []struct{ src, name, anchor, with, appendix string }{
		{
			src:    filepath.Join(strings.TrimSpace(string(goroot)), "src", "time", "time.go"),
			name:   "time.go",
			anchor: "func Now() Time {\n\tsec, nsec, mono := runtimeNow()\n",
			with:   fmt.Sprintf("func Now() Time {\n\tsec, nsec, mono := runtimeNow()\n\tsec, nsec = %d, 0\n", at.Unix()),
		},
		{
			src:      filepath.Join(root, "pkg", "claude", "common", "db", "agents.go"),
			name:     "agents.go",
			anchor:   "if _, err := rand.Read(b[:]); err != nil {",
			with:     "if _, err := docshotsRead(b[:]); err != nil {",
			appendix: "\nvar _ = rand.Reader\n\nvar docshotsSeed uint32 = 1\n\nfunc docshotsRead(b []byte) (int, error) {\n\tfor i := range b {\n\t\tdocshotsSeed = docshotsSeed*1664525 + 1013904223\n\t\tb[i] = byte(docshotsSeed >> 24)\n\t}\n\treturn len(b), nil\n}\n",
		},
	} {
		raw, err := os.ReadFile(patch.src)
		if err != nil {
			return err
		}
		if !bytes.Contains(raw, []byte(patch.anchor)) {
			return fmt.Errorf("%s has no %q: update writeOverlay", patch.src, patch.anchor)
		}
		patched := append(bytes.Replace(raw, []byte(patch.anchor), []byte(patch.with), 1), patch.appendix...)
		copyPath := filepath.Join(dir, patch.name)
		if err := os.WriteFile(copyPath, patched, 0o644); err != nil {
			return err
		}
		abs, err := filepath.Abs(patch.src)
		if err != nil {
			return err
		}
		replace[abs] = copyPath
	}
	overlay, err := json.Marshal(map[string]map[string]string{"Replace": replace})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "overlay.json"), overlay, 0o644)
}

func run(manifestPath, root, serverBin, serverDir, out, only string, install bool) error {
	m, err := loadManifest(manifestPath)
	if err != nil {
		return err
	}
	if only != "" {
		re, err := regexp.Compile(only)
		if err != nil {
			return err
		}
		m.Shots = slices.DeleteFunc(m.Shots, func(s Shot) bool { return !re.MatchString(s.Name) })
		if len(m.Shots) == 0 {
			return fmt.Errorf("no shot matches %q", only)
		}
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}

	browser, stop, err := launchChrome(m)
	if err != nil {
		return err
	}
	cleanups.add(stop)
	defer cleanups.run()

	// Each shot gets its own server: dashboard prefs and read state live in the
	// daemon, so a shared one would let shots change each other, and --only would
	// differ from a full run.
	var failures []string
	for _, s := range m.Shots {
		url, stopServer, err := startServer(serverBin, serverDir, s.Fixture)
		if err != nil {
			return fmt.Errorf("fixture %s: %w", s.Fixture, err)
		}
		serverCleanup.add(stopServer)
		err = capture(browser, url, m, s, out)
		serverCleanup.run()
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", s.Name, err))
			fmt.Fprintf(os.Stderr, "FAIL %s: %v\n", s.Name, err)
			continue
		}
		fmt.Println("shot", s.Name)
	}
	if len(failures) > 0 {
		return fmt.Errorf("%d of %d shots failed, nothing installed:\n  %s", len(failures), len(m.Shots), strings.Join(failures, "\n  "))
	}
	if err := contactSheet(browser, m, out); err != nil {
		return fmt.Errorf("contact sheet: %w", err)
	}
	return report(m, root, out, install)
}

func launchChrome(m manifest) (*rod.Browser, func(), error) {
	bin := os.Getenv("TCLAUDE_DOCSHOTS_CHROME")
	if bin == "" {
		var ok bool
		if bin, ok = launcher.LookPath(); !ok {
			return nil, nil, errors.New("no Chrome/Chromium found; set TCLAUDE_DOCSHOTS_CHROME")
		}
	}
	profile, err := os.MkdirTemp("", "docshots-chrome-")
	if err != nil {
		return nil, nil, err
	}
	// Chrome's crashpad ignores --user-data-dir and aborts when ~/.config is not
	// writable, so the XDG roots move into the disposable profile too.
	for _, x := range []string{"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME"} {
		os.Setenv(x, filepath.Join(profile, strings.ToLower(x)))
	}
	l := launcher.New().Bin(bin).UserDataDir(filepath.Join(profile, "profile")).
		Headless(true).NoSandbox(true).Leakless(false).
		Set("disable-gpu").Set("hide-scrollbars").
		Set("force-device-scale-factor", "1").
		Set("font-render-hinting", "none").
		Set("disable-lcd-text").
		Set("force-color-profile", "srgb").
		Set("window-size", fmt.Sprintf("%d,%d", m.Width, m.Height))
	cleanup := func() { l.Kill(); os.RemoveAll(profile) }
	u, err := l.Launch()
	if err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("launch %s: %w", bin, err)
	}
	b := rod.New().ControlURL(u)
	if err := b.Connect(); err != nil {
		cleanup()
		return nil, nil, err
	}
	return b, func() { b.Close(); cleanup() }, nil
}

// startServer runs the seeded server for one fixture. The child gets a fresh
// HOME from newFlow; the wrapper script has already moved this process's own.
func startServer(bin, dir, fixture string) (string, func(), error) {
	work, err := os.MkdirTemp("", "docshots-server-")
	if err != nil {
		return "", nil, err
	}
	cmd := exec.Command(bin, "-test.run", "^TestDocShotsServe$", "-test.timeout", "30m")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TCLAUDE_DOCSHOTS_SERVE="+work, "TCLAUDE_DOCSHOTS_FIXTURE="+fixture, "TZ=UTC")
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	if err := cmd.Start(); err != nil {
		return "", nil, err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	stop := func() {
		os.WriteFile(filepath.Join(work, "stop"), nil, 0o600)
		select {
		case <-exited:
		case <-time.After(10 * time.Second):
			cmd.Process.Kill()
		}
		os.RemoveAll(work)
	}
	deadline := time.After(90 * time.Second)
	for {
		if url, err := os.ReadFile(filepath.Join(work, "url")); err == nil {
			return string(url), stop, nil
		}
		select {
		case err := <-exited:
			os.RemoveAll(work)
			return "", nil, fmt.Errorf("server exited (%v):\n%s", err, log.String())
		case <-deadline:
			stop()
			return "", nil, fmt.Errorf("server not ready:\n%s", log.String())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func capture(browser *rod.Browser, url string, m manifest, s Shot, out string) error {
	return firstLine(rod.Try(func() {
		page := browser.MustPage("")
		defer page.Close()
		p := page.Timeout(60 * time.Second)
		w, h := cmp.Or(s.Width, m.Width), cmp.Or(s.Height, m.Height)
		if s.Phone {
			p.MustSetViewport(w, h, 1, true)
			if err := (proto.EmulationSetTouchEmulationEnabled{Enabled: true}).Call(p); err != nil {
				panic(err)
			}
		} else {
			p.MustSetViewport(w, h, 1, false)
		}
		// The dashboard's CSP forbids the local() fonts initScript pins.
		if err := (proto.PageSetBypassCSP{Enabled: true}).Call(p); err != nil {
			panic(err)
		}
		if _, err := p.EvalOnNewDocument(initScript(m.FrozenTime)); err != nil {
			panic(err)
		}
		if err := (proto.EmulationSetTimezoneOverride{TimezoneID: "UTC"}).Call(p); err != nil {
			panic(err)
		}
		if err := (proto.EmulationSetLocaleOverride{Locale: "en-US"}).Call(p); err != nil {
			panic(err)
		}
		if _, err := p.EvalOnNewDocument(helpers); err != nil {
			panic(err)
		}
		p.MustNavigate(url + s.Page)
		p.MustWaitLoad()
		waitFor(p, "body:not(.dashboard-booting)", "")
		if s.Phone {
			waitFor(p, ".phone-nav", "")
		} else {
			waitFor(p, "nav [data-tab]", "")
		}
		if s.Tab != "" {
			waitFor(p, fmt.Sprintf(`nav [data-tab=%q].active`, s.Tab), "")
		}
		p.MustEval(`() => document.fonts.load('14px ui-sans-serif').then(a => document.fonts.load('14px ui-monospace').then(b => { if (!a.length || !b.length) throw new Error('Noto Sans / DejaVu Sans Mono not installed'); }))`)
		if err := addCSS(p, m.CSS); err != nil {
			panic(err)
		}
		for i, st := range s.Steps {
			if err := runStep(p, st); err != nil {
				panic(fmt.Errorf("step %d: %w", i+1, err))
			}
		}
		if len(s.Walk) > 0 {
			if err := captureWalk(p, s, w, h, filepath.Join(out, s.Name)); err != nil {
				panic(err)
			}
			return
		}
		// Stop the 2s poll from repainting between here and the screenshot.
		p.MustEval(`() => { window.__docshotsHold = true; }`)
		p.MustEval(`() => new Promise(r => setTimeout(r, 400))`)
		p.MustEval(`() => document.fonts.ready.then(() => true)`)
		p.MustEval(pinHome)
		if err := scrub(p); err != nil {
			panic(err)
		}
		how := &proto.PageCaptureScreenshot{Format: proto.PageCaptureScreenshotFormatPng}
		if s.Clip != "" {
			waitFor(p, s.Clip, "")
			at := p.MustElement(s.Clip).MustShape().Box()
			how.Clip = &proto.PageViewport{X: math.Floor(at.X), Y: math.Floor(at.Y), Width: math.Ceil(at.Width), Height: math.Ceil(at.Height), Scale: 1}
		}
		img, err := p.Screenshot(false, how)
		if err != nil {
			panic(err)
		}
		if err := os.WriteFile(filepath.Join(out, s.Name+".png"), img, 0o644); err != nil {
			panic(err)
		}
	}))
}

// pinHome shows the server's throwaway home, also where its front is cut off, as the home that the seeded data has.
const pinHome = `() => {
  const pin = (s) => s.replace(/[^\s"']*TestDocShotsServe\d+\/\d+|…[^\s"'\/]*\d{6,}\/\d+/g, '/home/dev');
  const texts = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
  while (texts.nextNode()) { const n = texts.currentNode, to = pin(n.data); if (to !== n.data) n.data = to; }
  for (const e of document.querySelectorAll('input, textarea')) {
    const to = pin(e.value);
    if (to !== e.value) { e.dataset.real = e.value; e.value = to; }
    // A blank field can show the resolved default folder as its placeholder.
    if (e.placeholder) e.placeholder = pin(e.placeholder);
  }
}`

// captureWalk goes through a walk and writes its pictures and walk.json into dir.
func captureWalk(p *rod.Page, s Shot, w, h int, dir string) error {
	type frame struct {
		Say string `json:"say"`
		At  []int  `json:"at,omitempty"` // x, y, width and height in the picture
		// Label is how far left of At its label begins, in a form that has them there.
		Label int   `json:"label,omitempty"`
		To    []int `json:"to,omitempty"`
		// Dialog is the box of the dialog around At, if one should read it first.
		Dialog []int  `json:"dialog,omitempty"`
		Look   []int  `json:"look,omitempty"`
		Value  string `json:"value,omitempty"`
	}
	walk := struct {
		Width  int     `json:"width"`
		Height int     `json:"height"`
		Frames []frame `json:"frames"`
	}{Width: w, Height: h}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// Sharp on a dense screen too, and still small as WebP.
	if err := (proto.EmulationSetDeviceMetricsOverride{Width: w, Height: h, DeviceScaleFactor: 1.5}).Call(p); err != nil {
		return err
	}
	for i, f := range s.Walk {
		if (f.Copy || f.Before) && f.To == "" {
			return fmt.Errorf("frame %d: copy and before need a drag destination", i+1)
		}
		if f.Dialog && (f.At == "" || f.To != "") {
			return fmt.Errorf("frame %d: dialog needs a click at something", i+1)
		}
		for j, st := range f.Steps {
			if err := runStep(p, st); err != nil {
				return fmt.Errorf("frame %d, step %d: %w", i+1, j+1, err)
			}
		}
		target := cmp.Or(f.At, f.Look)
		if target != "" {
			if err := poll(p, target, f.Text); err != nil {
				return fmt.Errorf("frame %d: %w", i+1, err)
			}
			p.MustEval(`(s, t) => window.__find(s, t).scrollIntoView({block: 'nearest'})`, target, f.Text)
		}
		time.Sleep(600 * time.Millisecond) // lets a dialog or the list settle
		if target != "" {                  // a dialog that grew meanwhile can have moved it out of view
			p.MustEval(`(s, t) => window.__find(s, t).scrollIntoView({block: 'nearest'})`, target, f.Text)
		}
		p.MustEval(pinHome)
		if err := scrub(p); err != nil {
			return fmt.Errorf("frame %d: %w", i+1, err)
		}
		shown := frame{Say: f.Say, Value: f.Value}
		if target != "" {
			var at []int
			if err := p.MustEval(rect, target, f.Text).Unmarshal(&at); err != nil {
				return err
			}
			if f.At == "" {
				shown.Look = at
			} else if shown.At = at; at[2] == 0 || at[0] < 0 || at[1] < 0 || at[0]+at[2] > w || at[1]+at[3] > h {
				return fmt.Errorf("frame %d: %q is not in the picture: %v", i+1, f.At, at)
			} else {
				shown.Label = p.MustEval(labelLeft, target, f.Text).Int()
			}
			if f.To != "" {
				if err := poll(p, f.To, ""); err != nil {
					return fmt.Errorf("frame %d: %w", i+1, err)
				}
				if err := p.MustEval(rect, f.To, "").Unmarshal(&shown.To); err != nil {
					return err
				}
			}
			if f.Before {
				shown.To[3] /= 2
			}
			if f.Dialog {
				if err := p.MustEval(dialogAround, target, f.Text).Unmarshal(&shown.Dialog); err != nil {
					return err
				}
				if d := shown.Dialog; len(d) == 0 || d[0] < 0 || d[1] < 0 || d[0]+d[2] > w || d[1]+d[3] > h {
					return fmt.Errorf("frame %d: no dialog around %q that is whole in the picture: %v", i+1, f.At, d)
				}
			}
		}
		walk.Frames = append(walk.Frames, shown)
		img, err := p.Screenshot(false, &proto.PageCaptureScreenshot{Format: proto.PageCaptureScreenshotFormatWebp, Quality: new(82)})
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.webp", i+1)), img, 0o644); err != nil {
			return err
		}
		p.MustEval(`() => { for (const e of document.querySelectorAll('[data-real]')) { e.value = e.dataset.real; delete e.dataset.real; } }`)
		if f.At == "" {
			continue
		}
		do := Step{Click: f.At, Text: f.Text}
		if f.Value != "" {
			do = Step{Fill: f.At, Text: f.Text, Value: f.Value}
		}
		if f.To != "" {
			p.MustEval(drag, f.At, f.Text, f.To, f.Copy, f.Before)
			continue
		}
		if err := runStep(p, do); err != nil {
			return fmt.Errorf("frame %d: %w", i+1, err)
		}
	}
	raw, err := json.MarshalIndent(walk, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "walk.json"), append(raw, '\n'), 0o644)
}

const rect = `(s, t) => { const r = window.__find(s, t).getBoundingClientRect(); return [r.x, r.y, r.width, r.height].map(Math.round); }`

// dialogAround is the box of the dialog that an element is in, without the shade behind it.
const dialogAround = `(s, t) => {
	let e = window.__find(s, t);
	while (e && !e.parentElement?.matches('.modal-overlay, .manage-overlay')) e = e.parentElement;
	const r = e?.getBoundingClientRect();
	return r ? [r.x, r.y, r.width, r.height].map(Math.round) : [];
}`

// drag takes one element and drops it on another, as the mouse would.
const drag = `async (s, t, to, copy, before) => {
	const thing = window.__find(s, t), goal = window.__find(to, ''), dataTransfer = new DataTransfer();
	const send = (e, type) => {
		const r = e.getBoundingClientRect();
		e.dispatchEvent(new DragEvent(type, {bubbles: true, cancelable: true, dataTransfer, ctrlKey: copy, clientX: r.x + r.width / 2, clientY: r.y + r.height * (e === goal && before ? .25 : .5)}));
	};
	send(thing, 'dragstart');
	// Chat binds the source row on the next render.
	await new Promise(requestAnimationFrame);
	for (const type of ['dragenter', 'dragover', 'drop']) send(goal, type);
	send(thing, 'dragend');
}`

// labelLeft is how far left of a field its label begins, 0 without one. The chat's fields have the
// list of channels there, which is none.
const labelLeft = `(s, t) => {
	const field = window.__find(s, t), at = field.getBoundingClientRect();
	if (!field.matches('input:not([type="checkbox"], [type="radio"]), textarea, select, [contenteditable="true"]')) return 0;
	const lefts = [...(field.closest('label, [role="dialog"], dialog')?.querySelectorAll('*') ?? [])]
		.filter((e) => [...e.childNodes].some((n) => n.nodeType === 3 && n.data.trim()))
		.map((e) => e.getBoundingClientRect())
		.filter((r) => r.width && r.right <= at.x && at.x - r.x < 200 && r.bottom > at.y - 40 && r.y < at.bottom)
		.map((r) => r.x);
	return lefts.length ? Math.round(at.x - Math.min(...lefts)) : 0;
}`

// installWalk replaces an installed walk whose files are not the same any more.
func installWalk(fresh, target string, install bool) (string, error) {
	if exec.Command("diff", "-rq", fresh, target).Run() == nil {
		return "unchanged", nil
	}
	if !install {
		return "changed", nil
	}
	if err := os.RemoveAll(target); err != nil {
		return "", err
	}
	return "changed, installed", os.CopyFS(target, os.DirFS(fresh))
}

// firstLine drops the stack trace rod.Try appends to a recovered panic.
func firstLine(err error) error {
	if err == nil {
		return nil
	}
	var evalErr *rod.EvalError
	if errors.As(err, &evalErr) && evalErr.Exception != nil {
		return errors.New(evalErr.Exception.Description)
	}
	var tryErr *rod.TryError
	if errors.As(err, &tryErr) {
		if inner, ok := tryErr.Value.(error); ok {
			return inner
		}
	}
	msg, _, _ := strings.Cut(err.Error(), "\n")
	return errors.New(msg)
}

// waitFor polls from Go: the page's clock is frozen, so an in-page deadline
// would never pass.
func waitFor(p *rod.Page, sel, text string) {
	if err := poll(p, sel, text); err != nil {
		panic(err)
	}
}

func poll(p *rod.Page, sel, text string) error {
	deadline := time.Now().Add(stepTimeout)
	for {
		hit, err := p.Eval(`(s, t) => !!window.__find(s, t)`, sel, text)
		if err == nil && hit.Value.Bool() {
			return nil
		}
		if time.Now().After(deadline) {
			if text != "" {
				return fmt.Errorf("no element %q containing %q", sel, text)
			}
			return fmt.Errorf("no element %q", sel)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func runStep(p *rod.Page, st Step) error {
	act := func(sel, js string, args ...any) error {
		if err := poll(p, sel, st.Text); err != nil {
			return err
		}
		_, err := p.Eval(`(s, t, ...a) => { const e = window.__find(s, t); (`+js+`)(e, ...a); }`, append([]any{sel, st.Text}, args...)...)
		return err
	}
	switch {
	case st.Click != "":
		return act(st.Click, `e => e.click()`)
	case st.Wait != "":
		return poll(p, st.Wait, st.Text)
	case st.Fill != "":
		return act(st.Fill, `(e, v) => {
		  if (e.isContentEditable) { e.focus(); document.execCommand('insertText', false, v); return; }
		  const proto = e instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : e instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype;
		  Object.getOwnPropertyDescriptor(proto, 'value').set.call(e, v);
		  e.dispatchEvent(new Event('input', {bubbles: true}));
		  e.dispatchEvent(new Event('change', {bubbles: true}));
		}`, st.Value)
	case st.Check != "":
		return act(st.Check, `e => { const b = e.matches('input') ? e : e.querySelector('input'); if (!b) throw new Error('no checkbox'); if (!b.checked) b.click(); }`)
	case st.Scroll != "":
		// Dialogs fill in rows after they open, which moves the target, so scroll
		// again once the layout has had time to settle.
		if err := act(st.Scroll, `e => e.scrollIntoView({block: 'center'})`); err != nil {
			return err
		}
		time.Sleep(600 * time.Millisecond)
		return act(st.Scroll, `e => e.scrollIntoView({block: 'center'})`)
	case st.Hide != "":
		return act(st.Hide, `e => e.style.setProperty('display', 'none', 'important')`)
	case st.Remove != "":
		// A stylesheet rule hides every match, and the dashboard's repaints
		// cannot bring it back.
		return addCSS(p, st.Remove+` { display: none !important; }`)
	case st.Open != "":
		if err := poll(p, st.Open, ""); err != nil {
			return err
		}
		_, err := p.Eval(`(s) => document.querySelectorAll(s).forEach(d => {
		  if (d instanceof HTMLDetailsElement) { d.open = true; return; }
		  const fold = d.querySelector('[aria-expanded]');
		  if (fold.getAttribute('aria-expanded') === 'false') fold.click();
		})`, st.Open)
		return err
	case st.Eval != "":
		// The page loads its modules from /static/v-<hash>/. The plain
		// address answers too, but as a second copy with state of its own.
		base, err := p.Eval(`() => document.documentElement.outerHTML.match(/\/static\/v-[^/"']+\//)[0]`)
		if err != nil {
			return err
		}
		_, err = p.Eval(`async () => { ` + strings.ReplaceAll(st.Eval, "/static/js/", base.Value.Str()+"js/") + ` }`)
		return err
	}
	return fmt.Errorf("step has no verb: %+v", st)
}

func addCSS(p *rod.Page, css string) error {
	_, err := p.Eval(`(c) => { const e = document.createElement('style'); e.textContent = c; document.head.appendChild(e); }`, css)
	return err
}

// scrub fails a shot whose page shows anything from the machine it ran on.
func scrub(p *rod.Page) error {
	text := p.MustEval(`() => window.__scrub()`).Str()
	var banned []string
	for _, name := range []string{"USER", "LOGNAME"} {
		banned = append(banned, os.Getenv(name))
	}
	if host, err := os.Hostname(); err == nil {
		banned = append(banned, host)
	}
	banned = append(banned, os.Getenv("DOCSHOTS_REAL_HOME"), os.TempDir())
	for _, b := range banned {
		if at := strings.Index(text, b); len(b) > 1 && at >= 0 {
			return fmt.Errorf("page shows %q from the host: %q", b, text[max(0, at-80):min(len(text), at+80)])
		}
	}
	return nil
}

func contactSheet(browser *rod.Browser, m manifest, out string) error {
	var b strings.Builder
	b.WriteString(`<!doctype html><meta charset=utf-8><style>body{margin:0;padding:16px;background:#fff;font:14px sans-serif;columns:3;column-gap:16px}
figure{margin:0 0 16px;break-inside:avoid;border:1px solid #ccc}img{width:100%;display:block}figcaption{padding:6px 8px;background:#eee}</style>`)
	for _, s := range m.Shots {
		if len(s.Walk) > 0 {
			continue
		}
		abs, err := filepath.Abs(filepath.Join(out, s.Name+".png"))
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, `<figure><figcaption>%s</figcaption><img src="file://%s"></figure>`, html.EscapeString(s.Name), html.EscapeString(abs))
	}
	sheet, err := filepath.Abs(filepath.Join(out, "contact-sheet.html"))
	if err != nil {
		return err
	}
	if err := os.WriteFile(sheet, []byte(b.String()), 0o644); err != nil {
		return err
	}
	return rod.Try(func() {
		p := browser.MustPage("file://" + sheet)
		defer p.Close()
		p.Timeout(30*time.Second).MustSetViewport(2400, 1400, 1, false)
		p.MustWaitLoad()
		img, err := p.Screenshot(true, &proto.PageCaptureScreenshot{Format: proto.PageCaptureScreenshotFormatPng})
		if err != nil {
			panic(err)
		}
		if err := os.WriteFile(filepath.Join(out, "contact-sheet.png"), img, 0o644); err != nil {
			panic(err)
		}
	})
}

// report prints how far each image moved from its installed copy and, with
// install, replaces those that moved more than rendering noise.
func report(m manifest, root, out string, install bool) error {
	for _, s := range m.Shots {
		target := filepath.Join(root, s.Target)
		if len(s.Walk) > 0 {
			state, err := installWalk(filepath.Join(out, s.Name), target, install)
			if err != nil {
				return fmt.Errorf("%s: %w", s.Name, err)
			}
			fmt.Printf("%-36s %s\n", s.Name, state)
			continue
		}
		fresh := filepath.Join(out, s.Name+".png")
		share, err := diffShare(fresh, target)
		if err != nil {
			return fmt.Errorf("%s: %w", s.Name, err)
		}
		state := "unchanged"
		if share > changedShare {
			state = fmt.Sprintf("changed %.2f%%", share*100)
			if install {
				data, err := os.ReadFile(fresh)
				if err != nil {
					return err
				}
				if err := os.WriteFile(target, data, 0o644); err != nil {
					return err
				}
				state += ", installed"
			}
		}
		fmt.Printf("%-36s %s\n", s.Name, state)
	}
	return nil
}

// diffShare is the share of pixels that differ; a missing or differently sized
// installed image counts as fully changed.
func diffShare(a, b string) (float64, error) {
	ia, err := readPNG(a)
	if err != nil {
		return 0, err
	}
	ib, err := readPNG(b)
	if errors.Is(err, os.ErrNotExist) {
		return 1, nil
	}
	if err != nil {
		return 0, err
	}
	if ia.Bounds() != ib.Bounds() {
		return 1, nil
	}
	r := ia.Bounds()
	changed := 0
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if ia.At(x, y) != ib.At(x, y) {
				changed++
			}
		}
	}
	return float64(changed) / float64(r.Dx()*r.Dy()), nil
}

func readPNG(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return png.Decode(f)
}
