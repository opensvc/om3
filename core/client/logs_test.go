package client

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
)

// A log read the daemon refuses, as a --grep the journalctl of the node can
// not apply, returns the reason of the problem it answered. The client
// panicked on any answer but 200, closing the body of the response it had
// set to nil (card 304).
func TestALogReadRefusedReturnsTheProblem(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusNotImplemented)
		_, _ = w.Write([]byte(`{"title":"Grep unsupported","status":501,"detail":"n1: --grep: unsupported by this journalctl (systemd < 237 or built without PCRE2)"}`))
	}))
	defer srv.Close()
	c, err := New(WithURL(srv.URL), WithInsecureSkipVerify(true))
	require.NoError(t, err)
	grep := "x"
	_, err = c.NewGetLogs("n1").SetGrep(&grep).GetReader()
	require.ErrorContains(t, err, "--grep: unsupported by this journalctl")

	srv2 := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv2.Close()
	c, err = New(WithURL(srv2.URL), WithInsecureSkipVerify(true))
	require.NoError(t, err)
	_, err = c.NewGetLogs("n1").GetReader()
	require.ErrorContains(t, err, "500")
}

// A log read sends since and until as the user gave them, the node judging
// a duration on its clock, and omits them and lines when unset: a bounded read with no lines is
// the whole window. A time the node refuses returns its reason.
func TestALogReadSendsSinceAndUntil(t *testing.T) {
	var got url.Values
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query()
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"title":"Invalid parameter","status":400,"detail":"n1: since: invalid time: garbage: neither a negative duration, as -1h, nor a RFC3339 time, as 2026-12-02T10:00:00Z"}`))
	}))
	defer srv.Close()
	c, err := New(WithURL(srv.URL), WithInsecureSkipVerify(true))
	require.NoError(t, err)

	since, until := "-10m", "2026-12-03T09:55:00Z"
	_, err = c.NewGetLogs("n1").SetSince(&since).SetUntil(&until).GetReader()
	require.ErrorContains(t, err, "neither a negative duration")
	require.Equal(t, "-10m", got.Get("since"))
	require.Equal(t, "2026-12-03T09:55:00Z", got.Get("until"))
	require.False(t, got.Has("lines"), "no lines: the whole window")

	_, _ = c.NewGetLogs("n1").GetReader()
	require.False(t, got.Has("since"))
	require.False(t, got.Has("until"))
}
