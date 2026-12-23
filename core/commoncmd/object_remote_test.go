package commoncmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xerrors"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/compliance"
)

var testPath = naming.Path{Namespace: "ns1", Kind: naming.KindSvc, Name: "s1"}

// The compliance run of an object is asked of the instance endpoint of the
// node, with the options of the run.
func TestObjectComplianceRun(t *testing.T) {
	var got *http.Request
	c := apiServer(t, func(w http.ResponseWriter, r *http.Request) {
		got = r
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(apiComplianceRun())
	})
	run, err := objectComplianceRun(context.Background(), c, testPath, "node1", compliance.ActionCheck, ComplianceRunOptions{Modules: "mod1", Attach: true})
	require.NoError(t, err)
	assert.Equal(t, "/api/node/name/node1/instance/path/ns1/svc/s1/compliance/action/check", got.URL.Path)
	assert.Equal(t, "mod1", got.URL.Query().Get("module"))
	assert.Equal(t, "true", got.URL.Query().Get("attach"))
	require.Len(t, run.ModuleActions, 2)
}

func TestObjectComplianceRunProblem(t *testing.T) {
	c := apiServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(api.Problem{Title: "Missing grant", Detail: "admin:ns1", Status: 403})
	})
	_, err := objectComplianceRun(context.Background(), c, testPath, "node1", compliance.ActionFix, ComplianceRunOptions{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ns1/svc/s1")
	assert.Contains(t, err.Error(), "node node1")
	assert.Contains(t, err.Error(), "admin:ns1")
}

func TestObjectKeyInstall(t *testing.T) {
	var got *http.Request
	accepted := api.InstanceActionAccepted{SessionID: uuid.New(), ExecID: uuid.New()}
	c := apiServer(t, func(w http.ResponseWriter, r *http.Request) {
		got = r
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(accepted)
	})
	p := naming.Path{Namespace: "ns1", Kind: naming.KindSec, Name: "k1"}
	data, err := objectKeyInstall(context.Background(), c, p, "node1", "tls.crt")
	require.NoError(t, err)
	assert.Equal(t, http.MethodPost, got.Method)
	assert.Equal(t, "/api/node/name/node1/instance/path/ns1/sec/k1/action/key/install", got.URL.Path)
	assert.Equal(t, "tls.crt", got.URL.Query().Get("name"))
	assert.NotEmpty(t, got.URL.Query().Get("session_id"), "the exec joins the session of the requester")
	assert.Equal(t, accepted, data)

	_, err = objectKeyInstall(context.Background(), c, p, "node1", "")
	require.NoError(t, err)
	assert.False(t, got.URL.Query().Has("name"), "no name installs all the keys")
}

// A node with no instance of the object has nothing to list, which is no
// error of the listing.
func TestInstanceListingsOfANodeWithoutInstance(t *testing.T) {
	c := apiServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(api.Problem{Title: "No local instance", Status: 404})
	})
	devices, err := instanceDevices(context.Background(), c, testPath, "node1", "all")
	require.NoError(t, err)
	assert.Empty(t, devices)
	infos, err := instanceResourceInfo(context.Background(), c, testPath, "node1")
	require.NoError(t, err)
	assert.Empty(t, infos)
}

func TestInstanceDevices(t *testing.T) {
	var got *http.Request
	c := apiServer(t, func(w http.ResponseWriter, r *http.Request) {
		got = r
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(api.InstanceDeviceList{
			Kind: api.InstanceDeviceListKindInstanceDeviceList,
			Items: api.InstanceDeviceItems{{
				Kind: "InstanceDeviceItem",
				Meta: api.InstanceMeta{Node: "node1", Object: "ns1/svc/s1"},
				Data: api.InstanceDevice{Path: "ns1/svc/s1", Rid: "disk#1", Driver: api.InstanceDeviceDriver{Group: "disk", Name: "disk"}, Role: api.InstanceDeviceRoleBase, Device: "/dev/sda"},
			}},
		})
	})
	l, err := instanceDevices(context.Background(), c, testPath, "node1", "base")
	require.NoError(t, err)
	assert.Equal(t, "/api/node/name/node1/instance/path/ns1/svc/s1/device", got.URL.Path)
	assert.Equal(t, "base", got.URL.Query().Get("roles"))
	require.Len(t, l, 1)
	assert.Equal(t, "node1", l[0].Node)
	assert.Equal(t, "/dev/sda", l[0].Device)
}

func TestFilterResourceInfoItems(t *testing.T) {
	items := api.ResourceInfoItems{{Rid: "fs#1", Key: "a"}, {Rid: "fs#2", Key: "b"}, {Rid: "ip#1", Key: "c"}}
	assert.Equal(t, items, filterResourceInfoItems(items, ""))
	assert.Equal(t, api.ResourceInfoItems{{Rid: "fs#1", Key: "a"}, {Rid: "ip#1", Key: "c"}}, filterResourceInfoItems(items, "fs#1,ip#1"))
}

// fakeResponse is the status of an answer of the daemon.
type fakeResponse int

func (t fakeResponse) StatusCode() int { return int(t) }
func (t fakeResponse) Status() string  { return fmt.Sprintf("%d %s", int(t), http.StatusText(int(t))) }

// The error of a problem the daemon answers reads "<path>: <detail>": no
// status, no title of the operation unless the detail is empty, the node
// when the request was for one, and no path before a detail naming it.
func TestObjectProblemError(t *testing.T) {
	p := naming.Path{Namespace: "ns1", Kind: naming.KindSec, Name: "k1"}
	cases := map[string]struct {
		status int
		node   string
		body   string
		want   string
	}{
		"detail": {
			status: 404,
			body:   `{"title":"DecodeKey","detail":"key nokey does not exist","status":404}`,
			want:   "ns1/sec/k1: key nokey does not exist",
		},
		"title only": {
			status: 500,
			body:   `{"title":"Commit","status":500}`,
			want:   "ns1/sec/k1: Commit",
		},
		"node": {
			status: 400,
			node:   "node1",
			body:   `{"title":"Invalid parameters","detail":"ns1/svc/s1 is not a datastore, which holds keys","status":400}`,
			want:   "ns1/sec/k1: node node1: ns1/svc/s1 is not a datastore, which holds keys",
		},
		"detail naming the path": {
			status: 409,
			body:   `{"title":"Commit","detail":"the configuration of ns1/sec/k1 changed","status":409}`,
			want:   "the configuration of ns1/sec/k1 changed",
		},
		"no problem": {
			status: 502,
			body:   `<html>`,
			want:   "ns1/sec/k1: Bad Gateway",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := ObjectProblemError(p, tc.node, fakeResponse(tc.status), []byte(tc.body))
			assert.EqualError(t, err, tc.want)
			assert.NotErrorIs(t, err, xerrors.ObjectNotFound)
		})
	}

	// An object no node holds is not found, as one a selection does not
	// find, whatever the wording of the daemon.
	for _, detail := range []string{"object ns1/sec/k1 not found", "object not found: ns1/sec/k1"} {
		body := fmt.Sprintf(`{"title":"Not found","detail":%q,"status":404}`, detail)
		err := ObjectProblemError(p, "", fakeResponse(404), []byte(body))
		require.ErrorIs(t, err, xerrors.ObjectNotFound)
		assert.EqualError(t, err, "ns1/sec/k1: object not found")
	}
}

// The shared calls of the key commands say the problems of the daemon that
// way.
func TestTheKeyCallsSayTheProblemsOfTheDaemon(t *testing.T) {
	c := apiServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/data/key"):
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(api.Problem{Title: "DecodeKey", Detail: "key nokey does not exist", Status: 404})
		case strings.HasSuffix(r.URL.Path, "/action/key/install"):
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(api.Problem{Title: "No local instance", Status: 404})
		default:
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(api.Problem{Title: "Not found", Detail: "object not found: ns1/sec/k1", Status: 404})
		}
	})
	p := naming.Path{Namespace: "ns1", Kind: naming.KindSec, Name: "k1"}
	ctx := context.Background()

	_, err := ObjectDataKey(ctx, c, p, "nokey")
	assert.EqualError(t, err, "ns1/sec/k1: key nokey does not exist")

	_, err = ObjectDataKeys(ctx, c, p, "")
	require.ErrorIs(t, err, xerrors.ObjectNotFound)
	assert.EqualError(t, err, "ns1/sec/k1: object not found")

	err = PatchObjectData(ctx, c, p, api.PatchDataKeys{{Action: api.Remove, Name: "k"}}, false, 0)
	require.ErrorIs(t, err, xerrors.ObjectNotFound)
	assert.EqualError(t, err, "ns1/sec/k1: object not found")

	_, err = objectKeyInstall(ctx, c, p, "node1", "")
	assert.EqualError(t, err, "ns1/sec/k1: node node1: No local instance")
}
