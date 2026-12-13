package daemonapi

import (
	"bufio"
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"

	"github.com/opensvc/om3/v3/core/event"
)

// eventsServer serves handler over HTTP/1.1, or h2c as the ux listener, and
// returns its url and a client for it.
func eventsServer(t *testing.T, h2 bool, handler http.HandlerFunc) (string, *http.Client) {
	t.Helper()
	if !h2 {
		srv := httptest.NewServer(handler)
		t.Cleanup(srv.Close)
		return srv.URL, srv.Client()
	}
	srv := httptest.NewServer(h2c.NewHandler(handler, &http2.Server{}))
	t.Cleanup(srv.Close)
	client := &http.Client{Transport: &http2.Transport{
		AllowHTTP: true,
		DialTLSContext: func(ctx context.Context, network, addr string, _ *tls.Config) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}}
	return srv.URL, client
}

func withEventsWriteTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	saved := eventsWriteTimeout
	eventsWriteTimeout = d
	t.Cleanup(func() { eventsWriteTimeout = saved })
}

// A client that stops reading fails the write of the stream within the
// write timeout, rather than holding its handler until the TCP timeout.
func TestAnEventsStreamWriteFailsWhenItsClientStopsReading(t *testing.T) {
	withEventsWriteTimeout(t, 300*time.Millisecond)
	for _, h2 := range []bool{false, true} {
		name := "http1"
		if h2 {
			name = "h2c"
		}
		t.Run(name, func(t *testing.T) {
			ended := make(chan error, 1)
			url, client := eventsServer(t, h2, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				ew := newEventsWriter(w)
				if err := ew.Flush(); err != nil {
					ended <- err
					return
				}
				ev := &event.Event{Kind: "Test", Data: []byte(`"` + strings.Repeat("x", 64*1024) + `"`)}
				for {
					if err := ew.Write(ev); err != nil {
						ended <- err
						return
					}
				}
			})
			resp, err := client.Get(url)
			if err != nil {
				t.Fatalf("get: %s", err)
			}
			defer func() { _ = resp.Body.Close() }()
			// the client reads nothing
			select {
			case err := <-ended:
				if !h2 && !isWriteTimeout(err) {
					t.Fatalf("the write failed with %v, not its deadline", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("the write did not fail within 10s of the client not reading")
			}
		})
	}
}

// An idle stream is not cut: the deadline covers a write, not the wait for
// the next event.
func TestAnIdleEventsStreamOutlivesTheWriteTimeout(t *testing.T) {
	withEventsWriteTimeout(t, 200*time.Millisecond)
	for _, h2 := range []bool{false, true} {
		name := "http1"
		if h2 {
			name = "h2c"
		}
		t.Run(name, func(t *testing.T) {
			url, client := eventsServer(t, h2, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				ew := newEventsWriter(w)
				for i, kind := range []string{"First", "Second"} {
					if i > 0 {
						time.Sleep(4 * eventsWriteTimeout)
					}
					if err := ew.Write(&event.Event{Kind: kind, Data: []byte(`{}`)}); err != nil {
						t.Errorf("write %s: %s", kind, err)
						return
					}
				}
			})
			resp, err := client.Get(url)
			if err != nil {
				t.Fatalf("get: %s", err)
			}
			defer func() { _ = resp.Body.Close() }()
			var kinds []string
			scanner := bufio.NewScanner(resp.Body)
			for scanner.Scan() {
				if k, ok := strings.CutPrefix(scanner.Text(), "event: "); ok {
					kinds = append(kinds, k)
				}
			}
			if strings.Join(kinds, ",") != "First,Second" {
				t.Fatalf("read events %v, want First,Second (err %v)", kinds, scanner.Err())
			}
		})
	}
}
