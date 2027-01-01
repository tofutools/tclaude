package agentd

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// An extension keeps unsent acknowledgements across a daemon restart. Even
// if an id is reused, the poll taking a request cannot acknowledge it yet.
func TestPiDriveNoEarlyAck(t *testing.T) {
	r := &piDriveRegistry{convs: map[string]*piDriveChannel{}}
	c := r.channel("conv")
	c.lastPoll = time.Now()
	wake := c.wake
	result := make(chan error, 1)
	go func() { result <- r.call("conv", piDriveRequest{Op: "message", Text: "new"}) }()
	select {
	case <-wake:
	case <-time.After(5 * time.Second):
		t.Fatal("request never queued")
	}
	r.mu.Lock()
	id := c.queue[0].ID
	r.mu.Unlock()
	stop := make(chan struct{})
	close(stop)
	got := r.poll(stop, "conv", []piDriveAck{{ID: id, OK: true}}, nil)
	require.Len(t, got, 1)
	require.Equal(t, "new", got[0].Text)
	require.Empty(t, r.poll(stop, "conv", []piDriveAck{{ID: id, Error: "actual refusal"}, {ID: id, OK: true}}, nil))
	select {
	case err := <-result:
		require.ErrorContains(t, err, "actual refusal")
	case <-time.After(5 * time.Second):
		t.Fatal("missing acknowledgement")
	}
}
