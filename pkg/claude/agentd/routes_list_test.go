package agentd

import (
	"fmt"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// ruleFields is what a rule says, without its functions: their addresses change.
func ruleFields(v reflect.Value) string {
	var out strings.Builder
	for i := range v.NumField() {
		f := v.Field(i)
		if f.IsZero() {
			continue
		}
		switch f.Kind() {
		case reflect.Pointer:
			if f.Elem().Kind() == reflect.Struct {
				fmt.Fprintf(&out, " %s={%s }", v.Type().Field(i).Name, ruleFields(f.Elem()))
				continue
			}
			fmt.Fprintf(&out, " %s", v.Type().Field(i).Name)
		case reflect.Func, reflect.Interface:
			fmt.Fprintf(&out, " %s", v.Type().Field(i).Name)
		default:
			fmt.Fprintf(&out, " %s=%v", v.Type().Field(i).Name, f)
		}
	}
	return out.String()
}

// TestWriteRoutes writes the patterns of the daemon's routers to the file that
// TCLAUDE_WRITE_ROUTES names, for scripts/surface.py. A route registered from a
// table is in no single line of the code, so only the routers know them all.
func TestWriteRoutes(t *testing.T) {
	file := os.Getenv("TCLAUDE_WRITE_ROUTES")
	if file == "" {
		t.Skip("only for scripts/surface.py")
	}
	resetTestDB(t)
	dash := http.NewServeMux()
	registerDashboardRoutes(dash)
	var lines []string
	for name, mux := range map[string]*http.ServeMux{"agents": newV1Mux(), "dashboard": dash, "tui": newTUIMux()} {
		for _, p := range muxPatterns(t, mux) {
			lines = append(lines, name+" "+p)
		}
	}
	// What another machine and its agents reach here, and what they need for it.
	for p, rule := range peerViewRules() {
		lines = append(lines, "machine "+p+ruleFields(reflect.ValueOf(rule)))
	}
	for p, rule := range agentPeerViewRoutes {
		lines = append(lines, "machine's agent "+p+ruleFields(reflect.ValueOf(rule)))
	}
	slices.Sort(lines)
	require.Greater(t, len(lines), 1000)
	require.NoError(t, os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0o644))
}
