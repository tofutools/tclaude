package taskboard_test

import (
	"testing"

	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
)

func TestMain(m *testing.M) { flowtest.Main(m) }

func TestMainIsolatesTmuxServer(t *testing.T) { flowtest.MainIsolatesTmuxServer(t) }

func TestMainIsolatesHome(t *testing.T) { flowtest.MainIsolatesHome(t) }

func TestMainReplacesAmbientTmuxBase(t *testing.T) { flowtest.MainReplacesAmbientTmuxBase(t) }
