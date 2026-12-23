package tui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/daemon/api"
)

// newAnswersApp returns an application whose requests handler answers.
func newAnswersApp(t *testing.T, handler http.HandlerFunc) *App {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	c, err := client.New(client.WithURL(srv.URL), client.WithInsecureSkipVerify(true))
	if err != nil {
		t.Fatal(err)
	}
	app := NewApp(nil)
	app.client = c
	return app
}

// shownErrors returns the messages queued for the errors bar.
func shownErrors(app *App) []string {
	var l []string
	for {
		select {
		case m := <-app.errsC:
			l = append(l, m.text)
		default:
			return l
		}
	}
}

func refuse(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusConflict)
	_, _ = fmt.Fprint(w, `{"title": "Refused", "detail": "not now", "status": 409}`)
}

// checkActions runs each action of a table on a selection of one entry, the
// daemon refusing all: each says it, whatever it requests.
func checkActions[S any](t *testing.T, scope string, actions doActions[S], sel S, want string) {
	for name, a := range actions {
		t.Run(scope+" "+name, func(t *testing.T) {
			app := newAnswersApp(t, refuse)
			var (
				req   any
				words []string
			)
			if a.request != nil {
				req = a.request()
			}
			for word := range a.words {
				words = append(words, word)
			}
			a.run(app, sel, req, words)
			l := shownErrors(app)
			if len(l) != 1 || !strings.HasPrefix(l[0], want) || !strings.HasSuffix(l[0], ": not now") {
				t.Errorf("got %q, want one error %q ... not now", l, want)
			}
		})
	}
}

func TestEveryActionSaysItIsRefused(t *testing.T) {
	checkActions(t, "cluster", doCluster, selCluster{}, "cluster: ")
	checkActions(t, "node", doNode, selNodes{"n1": nil}, "n1: ")
	checkActions(t, "object", doObject, selObjects{"svc1": nil}, "svc1: ")
	checkActions(t, "instance", doInstance, selInstances{{"svc1", "n1"}: nil}, "svc1: ")
	checkActions(t, "resource", doResource, selResources{{"svc1", "n1", "fs#1"}: nil}, "svc1: ")
}

// The bar has one line: the requests of an action are reported together,
// the ones accepted counted too, and an action all accepted says nothing.
func TestAnswersAreReportedTogether(t *testing.T) {
	sel := selInstances{{"svc1", "n1"}: nil, {"svc1", "n2"}: nil, {"svc2", "n1"}: nil}
	params := &api.PostInstanceActionStopParams{}

	app := newAnswersApp(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/svc2/") {
			refuse(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{}`)
	})
	app.actionInstanceStop(sel, params)
	if l := shownErrors(app); len(l) != 1 || l[0] != "1 of 3 failed, first: svc2: node n1: not now" {
		t.Errorf("got %q", l)
	}

	delete(sel, [2]string{"svc2", "n1"})
	app.actionInstanceStop(sel, params)
	if l := shownErrors(app); len(l) != 0 {
		t.Errorf("all accepted, got %q", l)
	}
}

// The unstop of resources names them: with no rid, it would lower the flag of
// the instance too.
func TestResourceUnstopNamesTheResources(t *testing.T) {
	var got []string
	app := newAnswersApp(t, func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.Path+" rid="+r.URL.Query().Get("rid"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{}`)
	})
	app.actionResourceUnstop(selResources{{"svc1", "n1", "fs#1"}: nil})
	want := "POST /api/node/name/n1/instance/path/root/svc/svc1/action/unstop rid=fs#1"
	if len(got) != 1 || got[0] != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if l := shownErrors(app); len(l) != 0 {
		t.Errorf("got %q", l)
	}
}

// A daemon that does not answer, or answers no problem, is said too.
func TestAnswersWithNoProblem(t *testing.T) {
	sel := selInstances{{"svc1", "n1"}: nil}

	app := newAnswersApp(t, func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	app.actionInstanceUnstop(sel)
	if l := shownErrors(app); len(l) != 1 || !strings.HasPrefix(l[0], "svc1: node n1: ") {
		t.Errorf("no answer: got %q", l)
	}

	app = newAnswersApp(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	app.actionInstanceUnstop(sel)
	if l := shownErrors(app); len(l) != 1 || l[0] != "svc1: node n1: Bad Gateway" {
		t.Errorf("no problem: got %q", l)
	}
}
