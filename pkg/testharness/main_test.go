package testharness_test

import (
	"os"
	"testing"

	"github.com/tofutools/tclaude/pkg/testhome"
)

func TestMain(m *testing.M) { os.Exit(testhome.Run(m.Run)) }
