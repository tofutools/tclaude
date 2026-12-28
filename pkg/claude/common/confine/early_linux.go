package confine

import (
	"fmt"
	"os"
)

// This happens before the packages that need this one are loaded, which takes a
// big program such as tclaude ten times as long as all that is done here. And so
// every program that can confine another answers, also the tests of a package.
func init() {
	if len(os.Args) < 2 {
		return
	}
	var err error
	switch os.Args[1] {
	case HelperMode:
		err = runHelper(os.Args[2:])
	case ReadMode:
		err = runReader(os.Args[2:])
	default:
		return
	}
	// It only comes back when it couldn't become the program.
	_, _ = fmt.Fprintln(os.Stderr, err)
	os.Exit(74)
}
