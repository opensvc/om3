package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/opensvc/om3/v3/core/event"
	"github.com/opensvc/om3/v3/core/event/sseevent"
	"github.com/opensvc/om3/v3/daemon/api"
)

// GetLogs describes the events request options.
type GetLogs struct {
	client   api.ClientInterface
	nodename string

	// ctx is the context of the request: nil, it is not bounded.
	ctx     context.Context
	Filters *[]string
	Grep    *string
	Paths   *[]string
	Lines   *int
	Follow  *bool

	// Since and Until bound the entries read to a window: a negative
	// duration before now, as "-1h", or a RFC3339 time, sent as typed,
	// the node parsing them as streamlog.ParseTime does.
	Since *string
	Until *string
}

// SetContext makes the request with ctx: a cancel interrupts a stream not
// answering yet, and closes the connection of one answering, as the context
// of GetEvents.GetReader does.
func (t *GetLogs) SetContext(ctx context.Context) *GetLogs {
	t.ctx = ctx
	return t
}

func (t *GetLogs) SetPaths(l *[]string) *GetLogs {
	t.Paths = l
	return t
}

func (t *GetLogs) SetFilters(filters *[]string) *GetLogs {
	t.Filters = filters
	return t
}

func (t *GetLogs) SetGrep(grep *string) *GetLogs {
	t.Grep = grep
	return t
}

func (t *GetLogs) SetLines(n *int) *GetLogs {
	t.Lines = n
	return t
}

func (t *GetLogs) SetFollow(n *bool) *GetLogs {
	t.Follow = n
	return t
}

func (t *GetLogs) SetSince(s *string) *GetLogs {
	t.Since = s
	return t
}

func (t *GetLogs) SetUntil(s *string) *GetLogs {
	t.Until = s
	return t
}

// NewGetLogs allocates a EventsCmdConfig struct and sets
// default values to its keys.
func NewGetLogs(t api.ClientInterface, nodename string) *GetLogs {
	options := &GetLogs{
		client:   t,
		nodename: nodename,
	}
	return options
}

// GetRaw fetches an event json RawMessage stream from the agent api
func (t GetLogs) GetRaw() (chan []byte, error) {
	resp, err := t.eventsBase()
	if err != nil {
		return nil, err
	}

	// TODO add a stopper to allow GetStream clients to stop sse retries
	q := make(chan []byte, 1000)
	delayRestart := 500 * time.Millisecond
	go func() {
		defer close(q)
		_ = getServerSideEvents(q, resp)
		time.Sleep(delayRestart)
	}()
	return q, nil

}

// Do fetches an Event stream from the agent api
func (t GetLogs) Do() (chan event.Event, error) {
	q, err := t.GetRaw()
	if err != nil {
		return nil, err
	}

	// TODO add a stopper to allow GetReader clients to stop fetching event streams retries
	out := make(chan event.Event, 1000)

	go func() {
		defer close(out)
		for {
			marshalMessages(q, out)
		}
	}()
	return out, nil
}

// GetReader returns event.ReadCloser for GetLogReader
func (t *GetLogs) GetReader() (event.ReadCloser, error) {
	resp, err := t.eventsBase()
	if err != nil {
		return nil, err
	}
	return sseevent.NewReadCloser(resp.Body), nil
}

func (t GetLogs) eventsBase() (*http.Response, error) {
	params := api.GetNodeLogsParams{
		Filter: t.Filters,
		Grep:   t.Grep,
		Follow: t.Follow,
		Lines:  t.Lines,
		Paths:  t.Paths,
		Since:  t.Since,
		Until:  t.Until,
	}
	ctx := t.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	resp, err := t.client.GetNodeLogs(ctx, t.nodename, &params)
	if err != nil {
		return resp, err
	}
	if resp.StatusCode != http.StatusOK {
		// The problem the daemon answered says why, as a filter the
		// journalctl of the node can not apply. The body is closed
		// through its own variable: the response is not returned.
		body := resp.Body
		defer func() { _ = body.Close() }()
		var problem api.Problem
		if err := json.NewDecoder(resp.Body).Decode(&problem); err == nil && problem.Detail != "" {
			return nil, fmt.Errorf("%s", problem.Detail)
		}
		return nil, fmt.Errorf("unexpected get events status code %s", resp.Status)
	}
	return resp, nil
}
