package testutil

import (
	"os"
	"path/filepath"
	"testing"
)

func TestModuleRootIsTheNearestGoModAbove(t *testing.T) {
	outer := CanonicalTempDir(t)
	inner := filepath.Join(outer, "a", "module")
	pkg := filepath.Join(inner, "pkg", "x")
	if err := os.MkdirAll(pkg, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{outer, inner} {
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{pkg, inner} {
		t.Chdir(dir)
		if got := ModuleRoot(t); got != inner {
			t.Errorf("from %s: ModuleRoot = %s, want %s", dir, got, inner)
		}
	}
}
