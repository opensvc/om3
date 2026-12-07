package daemonapi

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/opensvc/om3/v3/core/streamlog"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/rbac"
)

func TestReadableLogEntriesKeepTheNamespacesOfTheGrants(t *testing.T) {
	entries := []map[string]any{
		{"OBJ_PATH": "prod/svc/web"},
		{"OBJ_PATH": "dev/svc/web"},
		{"OBJ_PATH": "svc/dns"},
		// The configuration of the root namespace.
		{"OBJ_PATH": "/"},
		{"MESSAGE": "daemon: an entry of no object"},
	}
	cases := []struct {
		name   string
		grants rbac.Grants
		kept   []bool
	}{
		{"guest of prod", rbac.NewGrants("guest:prod"), []bool{true, false, false, false, false}},
		{"operator of root", rbac.NewGrants("operator:root"), []bool{false, false, true, true, false}},
		{"guest of all namespaces", rbac.NewGrants("guest"), []bool{true, true, true, true, false}},
		{"no grant", rbac.NewGrants(), []bool{false, false, false, false, false}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			readable := readableLogEntries(tc.grants)
			if readable == nil {
				t.Fatalf("expected the entries sorted out")
			}
			for i, m := range entries {
				if got := readable(m); got != tc.kept[i] {
					t.Errorf("%v: expected kept %v, got %v", m, tc.kept[i], got)
				}
			}
		})
	}
	if readableLogEntries(rbac.NewGrants("root")) != nil {
		t.Errorf("expected root to read every entry")
	}
}

func TestHasObjectAccess(t *testing.T) {
	if hasObjectAccess(rbac.NewGrants()) {
		t.Errorf("expected no access with no grant")
	}
	if !hasObjectAccess(rbac.NewGrants("guest:prod")) {
		t.Errorf("expected access with a namespace grant")
	}
	if !hasObjectAccess(rbac.NewGrants("operator")) {
		t.Errorf("expected access with a cluster-wide grant")
	}
}

// A log request reads the last 50 entries by default. With since or until,
// every entry of their window, or the last lines of it when given.
func TestLogStreamConfigLines(t *testing.T) {
	str := func(s string) *string { return &s }
	n := func(i int) *int { return &i }
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		params api.GetNodeLogsParams
		lines  int
	}{
		{"default", api.GetNodeLogsParams{}, 50},
		{"lines", api.GetNodeLogsParams{Lines: n(10)}, 10},
		{"since, the whole window", api.GetNodeLogsParams{Since: str("-1h")}, 0},
		{"until, the whole window", api.GetNodeLogsParams{Until: str("-1h")}, 0},
		{"since and lines", api.GetNodeLogsParams{Since: str("-1h"), Lines: n(5)}, 5},
	}
	for _, c := range cases {
		got, err := logStreamConfig(c.params, nil, now)
		if err != nil {
			t.Fatalf("%s: %s", c.name, err)
		}
		if got.Lines != c.lines {
			t.Errorf("%s: lines %d, want %d", c.name, got.Lines, c.lines)
		}
	}
	got, err := logStreamConfig(api.GetNodeLogsParams{Since: str("2026-12-02T10:00:00+01:00"), Until: str("-1h")}, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Since.Equal(time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)) || !got.Until.Equal(now.Add(-time.Hour)) {
		t.Errorf("since and until not read: %+v", got)
	}
}

// A since or an until that is not a negative duration or a RFC3339 time is
// answered 400, as a since after the until.
func TestLogStreamConfigRefusesATime(t *testing.T) {
	str := func(s string) *string { return &s }
	now := time.Now()
	for _, p := range []api.GetNodeLogsParams{
		{Since: str("1h")},
		{Since: str("yesterday")},
		{Until: str("garbage")},
		{Since: str("-1h"), Until: str("-2h")},
	} {
		_, err := logStreamConfig(p, nil, now)
		if err == nil {
			t.Errorf("%+v: not refused", p)
			continue
		}
		if status, _ := logStartErrorStatus(err); status != http.StatusBadRequest {
			t.Errorf("%+v: status %d, want 400", p, status)
		}
	}
}

// A read refused as it starts answers its reason: 400 for a time journalctl
// refuses or an until with follow, 501 for a grep journalctl lacks.
func TestLogStartErrorStatus(t *testing.T) {
	cases := []struct {
		err    error
		status int
	}{
		{fmt.Errorf("since: %w: garbage", streamlog.ErrTimeSpec), http.StatusBadRequest},
		{streamlog.ErrFollowUntil, http.StatusBadRequest},
		{streamlog.ErrGrepUnsupported, http.StatusNotImplemented},
		{errors.New("exec: journalctl: not found"), http.StatusInternalServerError},
	}
	for _, c := range cases {
		if status, _ := logStartErrorStatus(c.err); status != c.status {
			t.Errorf("%s: status %d, want %d", c.err, status, c.status)
		}
	}
}

// The filter example of the spec is a journal match the logs carry: the
// "sid=<uuid>" it gave matched no entry, the commands logging their session
// id as the SESSION_ID field, journald upper-casing the fields (card 349).
func TestTheLogFilterExampleOfTheSpecIsAJournalMatch(t *testing.T) {
	spec, err := api.GetSwagger()
	if err != nil {
		t.Fatal(err)
	}
	example, _ := spec.Components.Parameters["LogFilter"].Value.Schema.Value.Items.Value.Example.(string)
	field, _, err := parseLogFilter(example)
	if err != nil {
		t.Fatal(err)
	}
	if field != "SESSION_ID" {
		t.Errorf("expected the SESSION_ID field the commands log with, got %s", field)
	}
}
