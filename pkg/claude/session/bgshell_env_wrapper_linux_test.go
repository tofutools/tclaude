package session

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestEnvWrapperScriptIn(t *testing.T) {
	const script = "true && eval 'npm run dev'"
	for name, c := range map[string]struct {
		environ, script string
		ok              bool
	}{
		"as it is":                 {"A=1\x00" + envWrapperVar + "=" + script + "\x00B=2\x00", script, true},
		"while bash takes it over": {"A=1\x00" + envWrapperVar + "\x00" + script + "\x00B=2\x00", script, true},
		"another one":              {"A\x001\x00" + envWrapperVar + "=" + script + "\x00", script, true},
		"a longer name":            {envWrapperVar + "_2=x\x00", "", false},
		"not there":                {"A=1\x00B=2\x00", "", false},
		"empty, during the exec":   {"", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := envWrapperScriptIn([]byte(c.environ))
			assert.Equal(t, c.ok, ok)
			assert.Equal(t, c.script, got)
		})
	}
}
