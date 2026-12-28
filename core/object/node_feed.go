package object

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/opensvc/om3/v3/util/httphelper"
)

type (
	// feedRequest is a post of the node to the oc3 feeder.
	feedRequest struct {
		path string
		body []byte

		// contentType replaces the default json content type.
		contentType string

		// timeout replaces collector.timeout, as a limit of each request.
		timeout time.Duration

		// once has the request not sent again, whatever the collector asks.
		once bool
	}
)

const (
	// feedRetryDefault is the delay before sending again a request the
	// collector refuses with a Retry-After header not telling seconds, as
	// a date, which would be read on another clock.
	feedRetryDefault = 5 * time.Second
)

var (
	// errFeedNotYet is the error of a request the collector still asked to
	// send later at feedRetryMax.
	errFeedNotYet = errors.New("the collector does not accept it yet")

	// feedRetryMax limits the time a request is sent again for.
	feedRetryMax = time.Minute
)

// postFeed posts r to the oc3 feeder, and expects its 202.
//
// A collector refusing the request for a time answers with a Retry-After
// header: the request is sent again, for feedRetryMax at most. oc3 does so for
// the disks of a node registering in a cluster whose other members did not
// report it yet, which their next daemon status does.
func (t Node) postFeed(oc3 *httphelper.T, r feedRequest) error {
	deadline := time.Now().Add(feedRetryMax)
	for waited := false; ; waited = true {
		delay, err := t.postFeedOnce(oc3, r)
		if delay == 0 || r.once {
			return err
		}
		if time.Now().Add(delay).After(deadline) {
			return fmt.Errorf("%w: %w", errFeedNotYet, err)
		}
		if !waited {
			t.Log().Infof("the collector asks to send it again later, retry for %s: %s", feedRetryMax, err)
		}
		time.Sleep(delay)
	}
}

// postFeedOnce posts r once. The delay is not zero when the collector refuses
// the request and asks to send it again after this delay.
func (t Node) postFeedOnce(oc3 *httphelper.T, r feedRequest) (time.Duration, error) {
	method := http.MethodPost
	ctx, cancel, timeout := t.collectorRequestContext(context.Background())
	if r.timeout > 0 {
		cancel()
		ctx, cancel = context.WithTimeout(context.Background(), r.timeout)
	}
	defer cancel()

	req, err := oc3.NewRequestWithContext(ctx, method, r.path, bytes.NewReader(r.body))
	if err != nil {
		return 0, fmt.Errorf("create collector request %s %s: %w", method, r.path, err)
	}
	if r.contentType != "" {
		req.Header.Set("Content-Type", r.contentType)
	}
	resp, err := oc3.Do(req)
	if err != nil && r.timeout > 0 {
		// collectorRequestError names collector.timeout as the limit.
		return 0, fmt.Errorf("collector %s %s: %w", method, r.path, err)
	} else if err != nil {
		return 0, collectorRequestError(err, method, r.path, timeout)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusAccepted {
		return 0, nil
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	return retryAfter(resp), fmt.Errorf("unexpected collector response status code for %s %s: wanted %d got %d: %s",
		method, r.path, http.StatusAccepted, resp.StatusCode, bytes.TrimSpace(b))
}

// retryAfter returns the delay an error response asks to wait for before
// sending the request again, zero when it does not ask to.
func retryAfter(resp *http.Response) time.Duration {
	s := resp.Header.Get("Retry-After")
	if s == "" || resp.StatusCode < http.StatusBadRequest {
		return 0
	}
	if n, err := strconv.ParseUint(s, 10, 31); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	return feedRetryDefault
}
