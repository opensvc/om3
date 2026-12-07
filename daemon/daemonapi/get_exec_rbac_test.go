package daemonapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/rbac"
	"github.com/opensvc/om3/v3/daemon/session"
	"github.com/opensvc/om3/v3/util/plog"
)

// sessionReadContext returns the context of a GET asked with grants.
func sessionReadContext(grants rbac.Grants) (echo.Context, *httptest.ResponseRecorder) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(req, rec)
	c.Set("logger", plog.NewDefaultLogger())
	c.Set("grants", grants)
	return c, rec
}

// Whoever has a role on the namespace of an object reads how the execs and
// the orchestrations of that object went, as it reads their events and
// their logs: an operator follows the action it asked. The ones of the
// objects of another namespace, and the ones of the node, stay root's: asked
// by id, they are answered as ids not known, gone, which does not tell they
// exist.
func TestTheExecsAndOrchestrationsAreReadByTheNamespaceGrants(t *testing.T) {
	a := &DaemonAPI{localhost: "n1"}
	ended := time.Now()
	zero := 0
	execOf := map[string]uuid.UUID{"test/svc/s1": uuid.New(), "prod/svc/s1": uuid.New(), "": uuid.New()}
	orchestrationOf := map[string]string{"test/svc/s1": uuid.NewString(), "prod/svc/s1": uuid.NewString(), "": uuid.NewString()}
	for path, id := range execOf {
		session.AddExec(session.Exec{ExecID: id.String(), SessionID: uuid.NewString(), Node: "n1", Path: path, Origin: "api", Command: "om " + path, StartedAt: ended})
		session.EndExec(id.String(), "", session.StateSucceeded, "", zero, time.Millisecond)
	}
	for path, id := range orchestrationOf {
		session.AddOrchestration(session.Orchestration{OrchestrationID: id, Node: "n1", Path: path, StartedAt: ended})
		session.EndOrchestration(id, session.StateSucceeded, "")
	}
	wait := "10ms"

	getExec := func(grants rbac.Grants, path string) int {
		c, rec := sessionReadContext(grants)
		require.NoError(t, a.GetDaemonExec(c, "n1", execOf[path], api.GetDaemonExecParams{Wait: &wait}))
		return rec.Code
	}
	getOrchestration := func(grants rbac.Grants, path string) int {
		c, rec := sessionReadContext(grants)
		require.NoError(t, a.GetDaemonOrchestration(c, "n1", orchestrationOf[path], api.GetDaemonOrchestrationParams{Wait: &wait}))
		return rec.Code
	}
	listExecs := func(grants rbac.Grants) (int, []string) {
		c, rec := sessionReadContext(grants)
		require.NoError(t, a.GetDaemonExecs(c, "n1", api.GetDaemonExecsParams{Wait: &wait}))
		var l api.ExecList
		_ = json.Unmarshal(rec.Body.Bytes(), &l)
		paths := make([]string, 0)
		for _, item := range l.Items {
			for _, id := range execOf {
				if item.ExecID == id.String() && item.Path != nil {
					paths = append(paths, *item.Path)
				}
			}
		}
		return rec.Code, paths
	}
	listOrchestrations := func(grants rbac.Grants) (int, int) {
		c, rec := sessionReadContext(grants)
		require.NoError(t, a.GetDaemonOrchestrations(c, "n1", api.GetDaemonOrchestrationsParams{}))
		var l api.OrchestrationList
		_ = json.Unmarshal(rec.Body.Bytes(), &l)
		n := 0
		for _, item := range l.Items {
			for _, id := range orchestrationOf {
				if item.OrchestrationID == id {
					n++
				}
			}
		}
		return rec.Code, n
	}

	for _, role := range []string{"guest:test", "operator:test", "admin:test", "operator:te*"} {
		t.Run(role, func(t *testing.T) {
			grants := rbac.NewGrants(role)
			assert.Equal(t, http.StatusOK, getExec(grants, "test/svc/s1"), "the exec of an object of its namespace")
			assert.Equal(t, http.StatusGone, getExec(grants, "prod/svc/s1"), "the exec of an object of another namespace is answered as one not known")
			assert.Equal(t, http.StatusGone, getExec(grants, ""), "an exec of the node is answered as one not known")
			assert.Equal(t, http.StatusOK, getOrchestration(grants, "test/svc/s1"), "the orchestration of an object of its namespace")
			assert.Equal(t, http.StatusGone, getOrchestration(grants, "prod/svc/s1"), "the orchestration of an object of another namespace is answered as one not known")
			assert.Equal(t, http.StatusGone, getOrchestration(grants, ""), "an orchestration of the node is answered as one not known")
			code, paths := listExecs(grants)
			assert.Equal(t, http.StatusOK, code)
			assert.Equal(t, []string{"test/svc/s1"}, paths, "the execs listed are the ones of its namespace")
			code, n := listOrchestrations(grants)
			assert.Equal(t, http.StatusOK, code)
			assert.Equal(t, 1, n, "the orchestrations listed are the ones of its namespace")
		})
	}

	t.Run("root", func(t *testing.T) {
		grants := rbac.NewGrants("root")
		for path := range execOf {
			assert.Equal(t, http.StatusOK, getExec(grants, path), "exec of %q", path)
			assert.Equal(t, http.StatusOK, getOrchestration(grants, path), "orchestration of %q", path)
		}
		_, paths := listExecs(grants)
		assert.Len(t, paths, 2, "the execs of every object, the one of the node having no path")
		_, n := listOrchestrations(grants)
		assert.Equal(t, 3, n)
	})

	// A role with no object to read, as the one of a metrics scraper, reads
	// none, nor does a caller with no grant.
	for _, role := range []string{"scraper", "squatter", "join", ""} {
		t.Run("no object access "+role, func(t *testing.T) {
			grants := rbac.NewGrants()
			if role != "" {
				grants = rbac.NewGrants(role)
			}
			assert.Equal(t, http.StatusForbidden, getExec(grants, "test/svc/s1"))
			assert.Equal(t, http.StatusForbidden, getOrchestration(grants, "test/svc/s1"))
			code, _ := listExecs(grants)
			assert.Equal(t, http.StatusForbidden, code)
			code, _ = listOrchestrations(grants)
			assert.Equal(t, http.StatusForbidden, code)
		})
	}

	// An id not known is answered gone to whoever may read some, as before.
	c, rec := sessionReadContext(rbac.NewGrants("operator:test"))
	require.NoError(t, a.GetDaemonExec(c, "n1", uuid.New(), api.GetDaemonExecParams{}))
	assert.Equal(t, http.StatusGone, rec.Code)
}

// A wait on the execs a caller may not read is not held: the ones still
// running of another namespace are none of what it waits for.
func TestAWaitOnExecsIsNotHeldByTheOnesOfAnotherNamespace(t *testing.T) {
	a := &DaemonAPI{localhost: "n1"}
	id := uuid.New()
	session.AddExec(session.Exec{ExecID: id.String(), SessionID: uuid.NewString(), Node: "n1", Path: "prod/svc/running", Origin: "api", StartedAt: time.Now()})
	t.Cleanup(func() { session.EndExec(id.String(), "", session.StateSucceeded, "", 0, time.Millisecond) })
	wait := "50ms"
	c, rec := sessionReadContext(rbac.NewGrants("operator:test"))
	require.NoError(t, a.GetDaemonExecs(c, "n1", api.GetDaemonExecsParams{Wait: &wait}))
	assert.Equal(t, http.StatusOK, rec.Code, "not the 408 of an exec still running")
	c, rec = sessionReadContext(rbac.NewGrants("root"))
	require.NoError(t, a.GetDaemonExecs(c, "n1", api.GetDaemonExecsParams{Wait: &wait}))
	assert.Equal(t, http.StatusRequestTimeout, rec.Code)
}
