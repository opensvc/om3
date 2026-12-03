package daemonapi

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/clusternode"
	"github.com/opensvc/om3/v3/core/event"
	"github.com/opensvc/om3/v3/core/event/sseevent"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/streamlog"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/rbac"
)

// GetNodeLogs feeds publications in rss format.
//
// Root reads every entry. A caller granted a role on some namespaces reads the
// entries of the objects of these namespaces only, as the entries of an
// action it asked with --follow, the node entries being root's.
func (a *DaemonAPI) GetNodeLogs(ctx echo.Context, nodename string, params api.GetNodeLogsParams) error {
	if grants := grantsFromContext(ctx); !grants.HasRole(rbac.RoleRoot) && !hasObjectAccess(grants) {
		_, err := assertRoot(ctx)
		return err
	}
	if nodename == a.localhost || nodename == "localhost" {
		return a.getLocalNodeLogs(ctx, params)
	} else if !clusternode.Has(nodename) {
		return JSONProblemf(ctx, http.StatusBadRequest, "Invalid nodename", "field 'nodename' with value '%s' is not a cluster node", nodename)
	} else {
		return a.getPeerNodeLogs(ctx, nodename, params)
	}
}

func (a *DaemonAPI) getPeerNodeLogs(ctx echo.Context, nodename string, params api.GetNodeLogsParams) error {
	log := LogHandler(ctx, "GetNodeLogs")
	evCtx := ctx.Request().Context()
	request := ctx.Request()

	c, err := a.newProxyClient(ctx, nodename, client.WithTimeout(0))
	if err != nil {
		return JSONProblemf(ctx, http.StatusInternalServerError, "New client", "%s: %s", nodename, err)
	}

	w := ctx.Response()
	resp, err := c.GetNodeLogs(evCtx, nodename, &params)
	if err != nil {
		return JSONProblemf(ctx, http.StatusInternalServerError, "Request peer", "%s: %s", nodename, err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			log.Errorf("response from %s body close: %s", nodename, err)
		}
	}()
	if resp.StatusCode != http.StatusOK {
		w.WriteHeader(resp.StatusCode)
		_, err := io.Copy(w, resp.Body)
		return err
	}
	if request.Header.Get("accept") == "text/event-stream" {
		setStreamHeaders(w)
	}

	w.WriteHeader(http.StatusOK)

	// don't wait first event to flush response
	w.Flush()

	// Each entry is sent as the peer sends it: a followed stream does not
	// end, and its entries would otherwise wait in the response buffer.
	return streamCopyFlush(evCtx, w, resp.Body)
}

func (a *DaemonAPI) getLocalNodeLogs(ctx echo.Context, params api.GetNodeLogsParams) error {
	readable := readableLogEntries(grantsFromContext(ctx))
	var (
		handlerName = "GetNodeLogs"
	)
	log := LogHandler(ctx, handlerName)
	log.Tracef("starting")
	defer log.Tracef("done")

	matches, err := parseLogFilters(params.Filter)
	if err != nil {
		log.Infof("invalid parameter: field 'filter' with value '%s' validation error: %s", *params.Filter, err)
		return JSONProblemf(ctx, http.StatusBadRequest, "Invalid parameter", "field 'filter' with value '%s' validation error: %s", *params.Filter, err)
	}
	if params.Paths != nil {
		paths, err := naming.ParsePaths(*params.Paths...)
		if err != nil {
			return JSONProblemf(ctx, http.StatusBadRequest, "Invalid parameter", "error parsing paths: %s error: %s", *params.Paths, err)
		}
		matches = append(matches, filtersFromPaths(paths)...)
	}

	r := ctx.Request()
	w := ctx.Response()
	if r.Header.Get("accept") == "text/event-stream" {
		setStreamHeaders(w)
	}

	name := fmt.Sprintf("lsnr-handler-log %s from %s %s", handlerName, ctx.Request().RemoteAddr, ctx.Get("uuid"))
	if params.Filter != nil && len(*params.Filter) > 0 {
		name += " filters: [" + strings.Join(*params.Filter, " ") + "]"
	}

	stream := streamlog.NewStream()
	streamConfig, err := logStreamConfig(params, matches, time.Now())
	if err == nil {
		err = stream.Start(streamConfig)
	}
	if err != nil {
		// Refused before anything is sent: the client is told why,
		// rather than answered no line. The node is named, as the
		// journalctl of one node can lack a filter another has.
		status, title := logStartErrorStatus(err)
		return JSONProblemf(ctx, status, title, "%s: %s", a.localhost, err)
	}
	defer func() {
		if err := stream.Stop(); err != nil {
			log.Tracef("stream.Stop: %s", err)
		}
	}()
	w.WriteHeader(http.StatusOK)

	// don't wait first event to flush response
	w.Flush()

	sseWriter := sseevent.NewWriter(w)
	// id numbers the entries sent, as the events of a daemon events
	// stream are: a client tells them apart, and sees one missing.
	var id uint64
	for {
		select {
		case <-ctx.Request().Context().Done():
			return nil
		case ev := <-stream.Events():
			if readable != nil && !readable(ev.M) {
				continue
			}
			if _, err := sseWriter.Write(&event.Event{Kind: "log", ID: id, Data: ev.B}); err != nil {
				log.Tracef("sseWriter.Write: %s", err)
				break
			}
			id++
			w.Flush()
		case err := <-stream.Errors():
			if err == nil {
				return nil
			}
			// Not a trace: a log read that fails answers the client with an
			// empty stream, so the daemon log is the only place saying why.
			log.Errorf("stream.Error: %s", err)
		}
	}
}

// hasObjectAccess says grants give a role on the objects of a namespace at
// least.
func hasObjectAccess(grants rbac.Grants) bool {
	return grants.HasRoleOn("", rbac.RoleGuest, rbac.RoleOperator, rbac.RoleAdmin) ||
		len(grants.Namespaces(rbac.RoleGuest, rbac.RoleOperator, rbac.RoleAdmin)) > 0
}

// readableLogEntries returns what says a log entry is one the grants may
// read, nil when they read all of them.
//
// An entry is read by root, or by a role on the namespace of the object it
// is of. An entry of no object, of the daemon or the node, is root's. The
// entries are sorted out as journalctl sends them, rather than by matches
// added to the ones of the caller: a match of the caller on the same field
// would widen them.
func readableLogEntries(grants rbac.Grants) func(map[string]any) bool {
	if grants.HasRole(rbac.RoleRoot) {
		return nil
	}
	return func(m map[string]any) bool {
		s, _ := m["OBJ_PATH"].(string)
		if s == "" {
			return false
		}
		p, err := naming.ParsePath(s)
		if err != nil {
			return false
		}
		return grants.AssertRoleOn(p.Namespace, rbac.RoleGuest, rbac.RoleOperator, rbac.RoleAdmin)
	}
}

// parseLogFilters return filters from b.Filter
func parseLogFilters(l *[]string) ([]string, error) {
	filters := make([]string, 0)
	if l == nil {
		return filters, nil
	}
	for _, s := range *l {
		if s == "" {
			continue
		}
		_, _, err := parseLogFilter(s)
		if err != nil {
			return nil, err
		}
		filters = append(filters, s)
	}
	return filters, nil
}

// parseLogFilter return filter from s
//
// filter syntax is: label=value[,label=value]*
func parseLogFilter(s string) (string, string, error) {
	split := strings.SplitN(s, "=", 2)
	if len(split) == 2 {
		return split[0], split[1], nil
	} else {
		return "", "", fmt.Errorf("invalid filter expression: %s", s)
	}
}

// filtersFromPaths returns the journalctl matches selecting the logs of the
// objects.
//
// No disjunction is written between them: journalctl already reads several
// matches on one field as alternatives, and a "+" there would start a new
// group, letting the paths after it escape the matches that came before,
// _COMM included.
func filtersFromPaths(paths naming.Paths) (filters []string) {
	for _, path := range paths {
		filters = append(filters, "OBJ_PATH="+path.String())
	}
	return
}

// logStreamConfig returns the journal read of the log request params, since
// and until read as streamlog.ParseTime does, on the clock of the node at
// now.
//
// The last 50 entries are read by default. With since or until, every entry
// of their window, or the last lines of it when lines is given.
func logStreamConfig(params api.GetNodeLogsParams, matches []string, now time.Time) (streamlog.StreamConfig, error) {
	c := streamlog.StreamConfig{
		Matches: matches,
		Grep:    params.Grep,
	}
	if params.Follow != nil {
		c.Follow = *params.Follow
	}
	var since, until string
	if params.Since != nil {
		since = *params.Since
	}
	if params.Until != nil {
		until = *params.Until
	}
	var err error
	if c.Since, c.Until, err = streamlog.ParseWindow(since, until, now); err != nil {
		return c, err
	}
	switch {
	case params.Lines != nil:
		c.Lines = *params.Lines
	case since == "" && until == "":
		c.Lines = 50
	}
	return c, nil
}

// logStartErrorStatus returns the http status and title of the error of a
// journal read refused as it starts.
func logStartErrorStatus(err error) (int, string) {
	switch {
	case errors.Is(err, streamlog.ErrGrepUnsupported):
		// The read asks journalctl for a filter it can not apply.
		return http.StatusNotImplemented, "Grep unsupported"
	case errors.Is(err, streamlog.ErrTimeSpec), errors.Is(err, streamlog.ErrFollowUntil):
		return http.StatusBadRequest, "Invalid parameter"
	default:
		return http.StatusInternalServerError, http.StatusText(http.StatusInternalServerError)
	}
}
