package harness

import "testing"

func TestOpenCode2Composer(t *testing.T) {
	const message = "[system: hello world]"
	for _, tt := range []struct {
		name    string
		content []string
		x       int
		draft   string
		want    bool
	}{
		{"empty", []string{"  ┃"}, 5, "", true},
		{"draft", []string{"  ┃  my text"}, 5, "", false},
		{"empty last line", []string{"  ┃  my text", "  ┃"}, 5, "", false},
		{"submitted", []string{"  ┃  " + message}, 26, message, true},
		{"wrapped", []string{"  ┃  [system: hello", "  ┃  world]"}, 11, message, true},
		{"truncated", []string{"  ┃  [system:"}, 13, message, false},
		{"changed", []string{"  ┃  " + message + "extra"}, 31, message, false},
		{"collapsed", []string{"  ┃  [Pasted ~1 lines]"}, 23, message, false},
		{"awaiting input", []string{"  ┃  △ Permission required"}, 7, message, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			lines := append([]string{"", "  ┃"}, tt.content...)
			lines = append(lines, "  ┃", "  ┃  Build · Mock lab", "  ╹▀▀▀", "  ctrl+p commands", "")
			p := NoticePane{Lines: lines, X: tt.x, Y: len(lines) - 6}
			if openCode2Composer(p, tt.draft) != tt.want {
				t.Fatal("unexpected readiness")
			}
			p.Y = 0
			if openCode2Composer(p, tt.draft) {
				t.Fatal("cursor in palette")
			}
		})
	}
}
