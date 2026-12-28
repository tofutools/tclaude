package confine

import (
	"os"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A variable, as it's set before the package's init takes on the bounds.
var _ = func() bool {
	pretendVersion, _ = strconv.Atoi(os.Getenv("TCLAUDE_TEST_LANDLOCK"))
	return true
}()

func TestCommand_anOlderKernelIsPretended(t *testing.T) {
	open := folder(t, t.TempDir())
	t.Setenv("TCLAUDE_TEST_LANDLOCK", "1")
	said, err := shell(t, "true", open)
	require.Error(t, err)
	assert.Contains(t, said, ErrUnavailable.Error())
}
