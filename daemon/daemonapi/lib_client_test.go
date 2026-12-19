package daemonapi

import (
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The error of a request to a peer that does not answer is logged with its
// method and its cause, without the URL: the query string of a relayed
// request can hold a secret, as a value of the set parameter.
func TestPeerErrCauseDropsTheURL(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())

	client := &http.Client{Timeout: 5 * time.Second}
	_, err = client.Post("http://"+addr+"/api/node/name/n2/config?set=node.password%3Ds3cr3t", "", nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "s3cr3t", "the raw error holds the query string")

	text := peerErrCause(err).Error()
	assert.NotContains(t, text, "s3cr3t")
	assert.NotContains(t, text, "?")
	assert.Contains(t, text, "Post: ")
	assert.Contains(t, text, "connection refused", "the cause is kept")
}
