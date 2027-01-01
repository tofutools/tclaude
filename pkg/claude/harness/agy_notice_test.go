package harness

import "testing"

func TestAgyNoticeReady(t *testing.T) {
	const conv = "eb20f3d2-3823-4142-a457-b73a486016b2"
	const bar = "───────────────────────────────────────────"
	const model = "    Gemini 4 Neon · high"
	const idle = "? for shortcuts " + model
	const msg = "[system: hello world]"
	for _, tt := range []struct {
		name    string
		content []string
		footer  string
		x       int
		draft   string
		want    bool
	}{
		{"idle", []string{">"}, idle, 2, "", true},
		{"draft", []string{"> my text"}, idle, 2, "", false},
		{"busy", []string{">"}, "esc to cancel " + model, 2, "", false},
		{"permission", []string{"> 1. Yes, run command"}, "↑/↓ navigate · tab amend", 2, "", false},
		{"palette", []string{">"}, idle, 12, "", false},
		{"wrapped", []string{"> [system: hello", "  world]"}, model, 8, msg, true},
		{"pasted", []string{"> " + msg}, model, 23, msg, true},
		{"edited", []string{"> " + msg + "!"}, model, 24, msg, false},
		{"interrupted", []string{"> " + msg}, "esc to cancel " + model, 23, msg, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			lines := append([]string{bar}, tt.content...)
			lines = append(lines, bar, tt.footer, "")
			p := NoticePane{Lines: lines, X: tt.x, Y: len(tt.content)}
			if agyNoticeReady(conv, p, tt.draft) != tt.want {
				t.Fatal("unexpected readiness")
			}
			if agyNoticeReady("", p, tt.draft) {
				t.Fatal("missing conversation accepted")
			}
			p.Lines[len(lines)-1] = "Run this command?"
			if agyNoticeReady(conv, p, tt.draft) {
				t.Fatal("accepted stale prompt in scrollback")
			}
		})
	}
}
