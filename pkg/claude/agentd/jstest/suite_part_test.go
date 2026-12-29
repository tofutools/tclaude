package jstest

import (
	"fmt"
	"slices"
	"testing"
)

// suitePart returns the files of one part of the suite, given as "1/2"; all of
// them for "". Each file is in exactly one part, a new one too. Taking turns
// through the names spreads the files of one area, which are often the slow
// ones together.
func suitePart(files []string, part string) ([]string, error) {
	if part == "" {
		return files, nil
	}
	var n, of int
	if _, err := fmt.Sscanf(part, "%d/%d", &n, &of); err != nil || part != fmt.Sprintf("%d/%d", n, of) || n < 1 || n > of || of > len(files) {
		return nil, fmt.Errorf("invalid TCLAUDE_JS_TEST_PART %q (want for instance 1/2)", part)
	}
	files = slices.Sorted(slices.Values(files))
	var out []string
	for i := n - 1; i < len(files); i += of {
		out = append(out, files[i])
	}
	return out, nil
}

func TestSuitePartsHoldEachFileOnce(t *testing.T) {
	files := []string{"e", "a", "d", "b", "c"}
	for of := 1; of <= len(files); of++ {
		var all []string
		for n := 1; n <= of; n++ {
			part, err := suitePart(files, fmt.Sprintf("%d/%d", n, of))
			if err != nil || len(part) == 0 {
				t.Fatalf("part %d of %d: %v, %v", n, of, part, err)
			}
			all = append(all, part...)
		}
		if slices.Sort(all); !slices.Equal(all, []string{"a", "b", "c", "d", "e"}) {
			t.Errorf("%d parts together hold %v", of, all)
		}
	}
	for _, bad := range []string{"0/2", "3/2", "1", "2/", "1/2x", "1/6", "x"} {
		if part, err := suitePart(files, bad); err == nil {
			t.Errorf("part %q gives %v, want an error", bad, part)
		}
	}
}
