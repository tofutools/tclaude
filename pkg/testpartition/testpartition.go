// Package testpartition lets a test binary run only its share of the package's tests, for
// scripts/ci/agentd-tests.py, which runs several processes of one binary side by side.
// It imports nothing of tclaude, so that every package's tests can use it.
package testpartition

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"os"
	"regexp"
	"strings"
)

// Env names a file listing the top-level tests (one name per line) this process runs. A list
// file rather than a -test.run argument, because the alternation of a few thousand names
// exceeds the per-argument length limit (128 KiB on Linux).
const Env = "TCLAUDE_AGENTD_TEST_PARTITION"

// Apply narrows -test.run to the names in the partition file, for TestMain to call before
// m.Run; without the variable it does nothing. It unsets the variable before returning so that
// a test re-executing this binary for a helper child (exec os.Args[0] -test.run=^TestX$) does
// not have its own selection replaced by the whole partition.
func Apply() error {
	path, ok := os.LookupEnv(Env)
	if !ok {
		return nil
	}
	if err := os.Unsetenv(Env); err != nil {
		return err
	}
	flag.Parse()
	explicit := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "test.run" {
			explicit = true
		}
	})
	if explicit {
		return errors.New("-test.run and " + Env + " both select tests; pass one")
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	var names []string
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		if name := strings.TrimSpace(scanner.Text()); name != "" {
			names = append(names, regexp.QuoteMeta(name))
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if len(names) == 0 {
		return fmt.Errorf("%s: empty partition %s", Env, path)
	}
	return flag.Set("test.run", "^("+strings.Join(names, "|")+")$")
}
