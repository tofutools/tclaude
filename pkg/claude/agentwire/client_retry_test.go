package agentwire

import (
	"context"
	"errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"io"
	"net"
	"net/http"
	"syscall"
	"testing"
)

func TestIsConnectionFailure(t *testing.T) {
	assert.True(t, isConnectionFailure(io.EOF))
	assert.True(t, isConnectionFailure(&net.OpError{Op: "dial", Net: "unix", Err: syscall.ENOENT}))
	assert.False(t, isConnectionFailure(context.DeadlineExceeded))
	assert.False(t, isConnectionFailure(context.Canceled))
	assert.False(t, isConnectionFailure(errors.New("bad protocol")))
}

func TestAttachIdempotencyKeySkipsReads(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet, "http://_/v1/peers", nil)
	require.NoError(t, err)
	require.NoError(t, attachIdempotencyKey(req))
	assert.Empty(t, req.Header.Get(IdempotencyKeyHeader))
}

func TestDaemonResponseBytesReusesBufferedResponse(t *testing.T) {
	original := []byte("download")
	resp := &http.Response{Body: newBufferedDaemonBody(original)}

	got, err := DaemonResponseBytes(resp)
	require.NoError(t, err)
	require.NotEmpty(t, got)

	got[0] = 'D'
	assert.Equal(t, byte('D'), original[0])
}
