package objectaction

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/testhelper"
)

// The monitor of a watch starts after an action an object took, and not
// after one nobody took: every object, or instance, refused it, or the
// selector matched none, ignored or not. It started all the same, cleared the screen the
// refusals were said on, and the error of the command waited for its end,
// which an interrupt does not reach.
func TestAnActionNobodyTookIsNotWatched(t *testing.T) {
	type tc struct {
		selector string
		remote   bool
		local    bool
		ignore   bool
		follow   bool
		refuse   []string
		watched  bool
		says     string
	}
	for name, c := range map[string]tc{
		"orchestration, refused by all":             {selector: "test/svc/*", refuse: []string{"a", "b"}, says: "actions rejected: 2"},
		"orchestration, refused by all, followed":   {selector: "test/svc/*", refuse: []string{"a", "b"}, follow: true, says: "test/svc/a: "},
		"orchestration, refused by one":             {selector: "test/svc/*", refuse: []string{"a"}, watched: true, says: "actions rejected: 1"},
		"orchestration, taken by all":               {selector: "test/svc/*", watched: true},
		"orchestration, no object":                  {selector: "test/svc/none*", says: "object not found"},
		"orchestration, no object, ignored":         {selector: "test/svc/none*", ignore: true},
		"local action, no object":                   {selector: "test/svc/none*", local: true, says: "object not found"},
		"local action, no object, ignored":          {selector: "test/svc/none*", local: true, ignore: true},
		"instance action, no object":                {selector: "test/svc/none*", remote: true},
		"instance action, no object, ignored":       {selector: "test/svc/none*", remote: true, ignore: true},
		"instance action, no instance on the node":  {selector: "test/svc/away*", remote: true},
		"instance action, refused by all":           {selector: "test/svc/*", remote: true, refuse: []string{"a", "b"}, says: "remote action error"},
		"instance action, refused by one":           {selector: "test/svc/*", remote: true, refuse: []string{"a"}, watched: true, says: "remote action error"},
		"instance action, taken by all":             {selector: "test/svc/*", remote: true, watched: true},
		"instance action, refused by all, --follow": {selector: "test/svc/*", remote: true, follow: true, refuse: []string{"a", "b"}, says: "remote action error"},
	} {
		t.Run(name, func(t *testing.T) {
			testhelper.Setup(t)
			var watches atomic.Int32
			refused := func(name string) bool {
				for _, s := range c.refuse {
					if s == name {
						return true
					}
				}
				return false
			}
			answer := func(w http.ResponseWriter, status int, body string) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_, _ = w.Write([]byte(body))
			}
			testhelper.ServeDaemonSocket(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/daemon/event") && r.URL.Query().Has("replay") && r.URL.Query().Get("replay") != "false":
					// The stream of the monitor: it ends at once.
					watches.Add(1)
					answer(w, http.StatusInternalServerError, `{"title":"GetDaemonEvents","detail":"the watch ends here","status":500}`)
				case r.URL.Path == "/api/object/path":
					if strings.Contains(r.URL.Query().Get("path"), "none") {
						answer(w, http.StatusOK, `{"kind":"ObjectPathList","items":[]}`)
						return
					}
					answer(w, http.StatusOK, `{"kind":"ObjectPathList","items":["test/svc/a","test/svc/b"]}`)
				case r.URL.Path == "/api/object" && strings.Contains(r.URL.RawQuery, "none"):
					answer(w, http.StatusOK, `{"kind":"ObjectList","items":[]}`)
				case r.URL.Path == "/api/object" && strings.Contains(r.URL.RawQuery, "away"):
					answer(w, http.StatusOK, `{"kind":"ObjectList","items":[{"kind":"ObjectItem","meta":{"object":"test/svc/away"},"data":{"instances":{"n2":{}},"scope":["n2"]}}]}`)
				case r.URL.Path == "/api/object":
					item := `{"kind":"ObjectItem","meta":{"object":"test/svc/%s"},"data":{"instances":{"n1":{}},"scope":["n1"]}}`
					answer(w, http.StatusOK, fmt.Sprintf(`{"kind":"ObjectList","items":[`+item+`,`+item+`]}`, "a", "b"))
				case r.URL.Path == "/api/node/info":
					answer(w, http.StatusOK, `{"n1":{"env":"TST","labels":{}}}`)
				case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/object/path/test/svc/"):
					if refused(strings.Split(strings.TrimPrefix(r.URL.Path, "/api/object/path/test/svc/"), "/")[0]) {
						answer(w, http.StatusConflict, `{"title":"Conflict","detail":"refused","status":409}`)
						return
					}
					answer(w, http.StatusOK, `{"orchestration_id":"33333333-3333-3333-3333-000000000001","node":"n1"}`)
				default:
					http.Error(w, `{"title":"not found","status":404}`, http.StatusNotFound)
				}
			}))
			errC := make(chan error, 1)
			go func() {
				a := New(
					WithObjectSelector(c.selector),
					WithOutput("json"),
					WithAsyncTarget("stopped"),
					WithIgnoreNotFound(c.ignore),
					WithAsyncWatch(true),
					WithAsyncFollow(c.follow),
					WithAsyncTime(5*time.Second),
				)
				if c.remote {
					a = New(
						WithObjectSelector(c.selector),
						WithRemoteNodes("n1"),
						WithIgnoreNotFound(c.ignore),
						WithOutput("json"),
						WithAsyncWatch(true),
						WithAsyncFollow(c.follow),
						WithAsyncTime(5*time.Second),
						WithRemoteFunc(func(_ context.Context, p naming.Path, _ string) (any, error) {
							if refused(p.Name) {
								return nil, fmt.Errorf("%s: refused", p)
							}
							return nil, nil
						}),
					)
				}
				if c.local {
					a = New(
						WithObjectSelector(c.selector),
						WithOutput("json"),
						WithLocal(true),
						WithIgnoreNotFound(c.ignore),
						WithAsyncWatch(true),
						WithLocalFunc(func(context.Context, naming.Path) (any, error) { return nil, nil }),
					)
				}
				errC <- a.Do()
			}()
			select {
			case err := <-errC:
				if c.watched {
					assert.Equal(t, int32(1), watches.Load(), "the monitor is started")
				} else {
					assert.Zero(t, watches.Load(), "a monitor was started")
				}
				if c.says != "" {
					require.Error(t, err)
					assert.Contains(t, err.Error(), c.says)
				} else if !c.watched {
					assert.NoError(t, err)
				}
			case <-time.After(15 * time.Second):
				t.Fatal("the command does not end")
			}
		})
	}
}
