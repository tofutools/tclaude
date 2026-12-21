package agentd

import (
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The start time read from /proc places real processes correctly on the
// wall clock: this test process started before now, and a child started
// after a timestamp taken before it was forked.
func TestReadBrokerProcessStart_PlacesRealProcesses(t *testing.T) {
	id, started, err := readBrokerProcessStart(os.Getpid())
	require.NoError(t, err)
	assert.NotEmpty(t, id)
	assert.True(t, started.Before(time.Now()), "the test process started in the past")

	before := time.Now()
	cmd := exec.Command("sleep", "5")
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	_, childStarted, err := readBrokerProcessStart(cmd.Process.Pid)
	require.NoError(t, err)
	assert.False(t, childStarted.Before(before.Add(-brokerListStartMargin)),
		"a child forked after the timestamp is not stamped as older than it")
}
